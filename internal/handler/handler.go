// Package handler is the HTTP transport layer. It validates the request shape,
// calls the service and maps results and errors to HTTP responses. It holds no
// business rules and knows nothing about the database.
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/nikich404/wallet-transfer/internal/domain"
	"github.com/nikich404/wallet-transfer/internal/service"
)

const maxBodyBytes = 1 << 20 // 1 MiB

// TransferService is declared here, by its consumer, so tests can use a fake.
type TransferService interface {
	CreateTransfer(ctx context.Context, req service.Request) (service.Result, error)
}

// Handler serves the HTTP API.
type Handler struct {
	svc TransferService
	log *slog.Logger
}

// New returns a Handler.
func New(svc TransferService, log *slog.Logger) *Handler {
	return &Handler{svc: svc, log: log}
}

// Routes returns the HTTP router.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /transfers", h.createTransfer)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

type createTransferRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	FromWalletID   string `json:"fromWalletId"`
	ToWalletID     string `json:"toWalletId"`
	Amount         int64  `json:"amount"`
}

func (h *Handler) createTransfer(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var in createTransferRequest
	if err := dec.Decode(&in); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	// Exactly one JSON value is allowed.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "body must contain a single JSON object")
		return
	}

	res, err := h.svc.CreateTransfer(r.Context(), service.Request{
		IdempotencyKey: in.IdempotencyKey,
		FromWalletID:   in.FromWalletID,
		ToWalletID:     in.ToWalletID,
		Amount:         in.Amount,
	})
	if err != nil {
		status, msg := mapError(err)
		attrs := []any{
			"idempotencyKey", in.IdempotencyKey,
			"httpStatus", status,
			"error", err.Error(),
			"duration", time.Since(start),
		}
		if status == http.StatusInternalServerError {
			h.log.Error("create transfer failed", attrs...)
		} else {
			h.log.Info("create transfer rejected", attrs...)
		}
		writeError(w, status, msg)
		return
	}

	var body service.ResponseBody
	_ = json.Unmarshal(res.Body, &body) // only for logging
	h.log.Info("transfer handled",
		"idempotencyKey", in.IdempotencyKey,
		"transferId", body.TransferID,
		"status", body.Status,
		"httpStatus", res.Status,
		"replayed", res.Replayed,
		"duration", time.Since(start),
	)

	if res.Replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}

// mapError turns a service error into an HTTP status and a client-safe message.
// Unknown errors are internal: their details are logged, never returned.
func mapError(err error) (int, string) {
	switch {
	case errors.Is(err, service.ErrMissingKey),
		errors.Is(err, domain.ErrInvalidWallet),
		errors.Is(err, domain.ErrSameWallet),
		errors.Is(err, domain.ErrInvalidAmount):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, domain.ErrWalletNotFound):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, service.ErrKeyReused):
		return http.StatusConflict, err.Error()
	default:
		return http.StatusInternalServerError, "internal error"
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	body, _ := json.Marshal(map[string]string{"error": msg})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
