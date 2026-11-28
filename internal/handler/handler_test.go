package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nikich404/wallet-transfer/internal/domain"
	"github.com/nikich404/wallet-transfer/internal/service"
)

type stubService struct {
	res   service.Result
	err   error
	got   service.Request
	calls int
}

func (s *stubService) CreateTransfer(_ context.Context, req service.Request) (service.Result, error) {
	s.calls++
	s.got = req
	return s.res, s.err
}

func routes(svc TransferService) http.Handler {
	return New(svc, slog.New(slog.NewTextHandler(io.Discard, nil))).Routes()
}

func post(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/transfers", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorMessage(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("invalid error body %q: %v", rec.Body.String(), err)
	}
	return b.Error
}

const validBody = `{"idempotencyKey":"abc123","fromWalletId":"wallet_1","toWalletId":"wallet_2","amount":100}`

func TestCreateTransferWritesStoredResult(t *testing.T) {
	stored := `{"transferId":"tr_1","status":"PROCESSED","fromWalletId":"wallet_1","toWalletId":"wallet_2","amount":100}`
	svc := &stubService{res: service.Result{Status: http.StatusCreated, Body: []byte(stored)}}

	rec := post(routes(svc), validBody)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Body.String() != stored {
		t.Errorf("body = %q, want %q", rec.Body.String(), stored)
	}
	if rec.Header().Get("Idempotent-Replayed") != "" {
		t.Error("first response must not be marked as replayed")
	}
	want := service.Request{IdempotencyKey: "abc123", FromWalletID: "wallet_1", ToWalletID: "wallet_2", Amount: 100}
	if svc.got != want {
		t.Errorf("service got %+v, want %+v", svc.got, want)
	}
}

func TestReplayedResultKeepsStatusAndIsMarked(t *testing.T) {
	stored := `{"transferId":"tr_1","status":"FAILED","failureReason":"INSUFFICIENT_FUNDS"}`
	svc := &stubService{res: service.Result{Status: http.StatusUnprocessableEntity, Body: []byte(stored), Replayed: true}}

	rec := post(routes(svc), validBody)

	if rec.Code != http.StatusUnprocessableEntity || rec.Body.String() != stored {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Error("replayed response must carry Idempotent-Replayed: true")
	}
}

func TestMalformedBodyIsRejectedBeforeService(t *testing.T) {
	tests := map[string]string{
		"empty body":     ``,
		"not json":       `nope`,
		"unknown field":  `{"idempotencyKey":"k","fromWalletId":"a","toWalletId":"b","amount":1,"extra":true}`,
		"float amount":   `{"idempotencyKey":"k","fromWalletId":"a","toWalletId":"b","amount":100.5}`,
		"string amount":  `{"idempotencyKey":"k","fromWalletId":"a","toWalletId":"b","amount":"100"}`,
		"two objects":    validBody + validBody,
		"trailing junk":  validBody + ` x`,
		"array not body": `[` + validBody + `]`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			svc := &stubService{}
			rec := post(routes(svc), body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if svc.calls != 0 {
				t.Error("service must not be called for a malformed body")
			}
			if errorMessage(t, rec) == "" {
				t.Error("error message is empty")
			}
		})
	}
}

func TestOversizedBodyIsRejected(t *testing.T) {
	svc := &stubService{}
	body := `{"idempotencyKey":"` + strings.Repeat("a", maxBodyBytes+1) + `"}`

	rec := post(routes(svc), body)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
	if svc.calls != 0 {
		t.Error("service must not be called")
	}
}

func TestServiceErrorsMapToStatuses(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"missing key", service.ErrMissingKey, http.StatusBadRequest},
		{"invalid wallet", domain.ErrInvalidWallet, http.StatusBadRequest},
		{"same wallet", domain.ErrSameWallet, http.StatusBadRequest},
		{"invalid amount", domain.ErrInvalidAmount, http.StatusBadRequest},
		{"wallet not found", domain.ErrWalletNotFound, http.StatusNotFound},
		{"wrapped not found", fmt.Errorf("lock: %w", domain.ErrWalletNotFound), http.StatusNotFound},
		{"key reused", service.ErrKeyReused, http.StatusConflict},
		{"overflow", domain.ErrBalanceOverflow, http.StatusInternalServerError},
		{"unknown", errors.New("pq: connection refused"), http.StatusInternalServerError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(routes(&stubService{err: tc.err}), validBody)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			if errorMessage(t, rec) == "" {
				t.Error("error message is empty")
			}
		})
	}
}

func TestInternalErrorDetailsAreNotLeaked(t *testing.T) {
	rec := post(routes(&stubService{err: errors.New("pq: password authentication failed")}), validBody)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Errorf("internal details leaked: %s", rec.Body.String())
	}
}

func TestWrongMethodIsRejected(t *testing.T) {
	rec := httptest.NewRecorder()
	routes(&stubService{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/transfers", nil))

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	routes(&stubService{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}
