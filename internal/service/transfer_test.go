package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nikich404/wallet-transfer/internal/domain"
)

func setup() (*TransferService, *fakeStore) {
	store := newFakeStore()
	var n atomic.Int64
	return NewTransferService(store, func() string { return fmt.Sprintf("tr_%d", n.Add(1)) }), store
}

func request(key string, amount int64) Request {
	return Request{IdempotencyKey: key, FromWalletID: "wallet_1", ToWalletID: "wallet_2", Amount: amount}
}

func assertState(t *testing.T, s *fakeStore, from, to int64, transfers, entries int) {
	t.Helper()
	got := s.state
	if got.wallets["wallet_1"].Balance != from || got.wallets["wallet_2"].Balance != to {
		t.Errorf("balances = %d, %d; want %d, %d",
			got.wallets["wallet_1"].Balance, got.wallets["wallet_2"].Balance, from, to)
	}
	if len(got.transfers) != transfers || len(got.entries) != entries {
		t.Errorf("transfers = %d, entries = %d; want %d, %d",
			len(got.transfers), len(got.entries), transfers, entries)
	}
}

func decode(t *testing.T, r Result) ResponseBody {
	t.Helper()
	var b ResponseBody
	if err := json.Unmarshal(r.Body, &b); err != nil {
		t.Fatalf("invalid body %q: %v", r.Body, err)
	}
	return b
}

func TestTransferMovesMoneyAndWritesLedger(t *testing.T) {
	svc, store := setup()
	res, err := svc.CreateTransfer(context.Background(), request("k1", 100))
	if err != nil {
		t.Fatal(err)
	}
	body := decode(t, res)
	if res.Status != http.StatusCreated || body.Status != "PROCESSED" || res.Replayed {
		t.Fatalf("result = %d %+v replayed=%v", res.Status, body, res.Replayed)
	}
	assertState(t, store, 900, 600, 1, 2)
	if e := store.state.entries; len(e) == 2 && (e[0].Type != domain.Debit || e[1].Type != domain.Credit) {
		t.Errorf("entries = %+v", e)
	}
}

func TestDuplicateReturnsOriginalResult(t *testing.T) {
	for _, amount := range []int64{100, 5000} { // success and business failure
		t.Run(fmt.Sprint(amount), func(t *testing.T) {
			svc, store := setup()
			first, err := svc.CreateTransfer(context.Background(), request("k1", amount))
			if err != nil {
				t.Fatal(err)
			}
			transfers, entries := len(store.state.transfers), len(store.state.entries)
			second, err := svc.CreateTransfer(context.Background(), request("k1", amount))
			if err != nil {
				t.Fatal(err)
			}
			if !second.Replayed || second.Status != first.Status || !bytes.Equal(second.Body, first.Body) {
				t.Errorf("replay differs: %+v vs %+v", second, first)
			}
			if len(store.state.transfers) != transfers || len(store.state.entries) != entries {
				t.Error("duplicate created side effects")
			}
		})
	}
}

func TestKeyReusedWithDifferentRequest(t *testing.T) {
	svc, store := setup()
	if _, err := svc.CreateTransfer(context.Background(), request("k1", 100)); err != nil {
		t.Fatal(err)
	}
	_, err := svc.CreateTransfer(context.Background(), request("k1", 200))
	if !errors.Is(err, ErrKeyReused) {
		t.Fatalf("error = %v, want ErrKeyReused", err)
	}
	assertState(t, store, 900, 600, 1, 2)
}

func TestInsufficientFundsFailsWithoutMovingMoney(t *testing.T) {
	svc, store := setup()
	res, err := svc.CreateTransfer(context.Background(), request("k1", 1001))
	if err != nil {
		t.Fatal(err)
	}
	body := decode(t, res)
	if res.Status != http.StatusUnprocessableEntity || body.Status != "FAILED" ||
		body.FailureReason != domain.ReasonInsufficientFunds {
		t.Fatalf("result = %d %+v", res.Status, body)
	}
	assertState(t, store, 1000, 500, 1, 0)
}

func TestRejectedRequestsStoreNothing(t *testing.T) {
	tests := []struct {
		name string
		req  Request
		want error
	}{
		{"missing key", request("", 1), ErrMissingKey},
		{"bad amount", request("k", 0), domain.ErrInvalidAmount},
		{"unknown wallet", Request{"k", "wallet_1", "nope", 1}, domain.ErrWalletNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, store := setup()
			if _, err := svc.CreateTransfer(context.Background(), tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			assertState(t, store, 1000, 500, 0, 0)
			if len(store.state.records) != 0 {
				t.Error("idempotency key was stored")
			}
		})
	}
}

func TestPartialFailureRollsBackAndRetrySucceeds(t *testing.T) {
	svc, store := setup()
	store.failInsert = true
	if _, err := svc.CreateTransfer(context.Background(), request("k1", 100)); !errors.Is(err, errInjected) {
		t.Fatalf("error = %v, want injected failure", err)
	}
	assertState(t, store, 1000, 500, 0, 0)

	store.failInsert = false
	res, err := svc.CreateTransfer(context.Background(), request("k1", 100))
	if err != nil || res.Replayed {
		t.Fatalf("retry: replayed=%v err=%v", res.Replayed, err)
	}
	assertState(t, store, 900, 600, 1, 2)
}

func TestConcurrentDuplicatesExecuteOnce(t *testing.T) {
	svc, store := setup()
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.CreateTransfer(context.Background(), request("same", 100)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	assertState(t, store, 900, 600, 1, 2)
}
