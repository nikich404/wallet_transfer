package domain

import (
	"errors"
	"math"
	"testing"
)

func TestNewTransferValidation(t *testing.T) {
	tests := []struct {
		name     string
		from, to string
		amount   int64
		want     error
	}{
		{"valid", "a", "b", 1, nil},
		{"empty source", "", "b", 1, ErrInvalidWallet},
		{"empty destination", "a", "", 1, ErrInvalidWallet},
		{"same wallet", "a", "a", 1, ErrSameWallet},
		{"zero amount", "a", "b", 0, ErrInvalidAmount},
		{"negative amount", "a", "b", -5, ErrInvalidAmount},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, err := NewTransfer("tr_1", tc.from, tc.to, tc.amount)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if err == nil && tr.Status != StatusPending {
				t.Fatalf("status = %s, want PENDING", tr.Status)
			}
		})
	}
}

func TestFinalStatesCannotChange(t *testing.T) {
	processed, _ := NewTransfer("tr_1", "a", "b", 10)
	if err := processed.MarkProcessed(); err != nil {
		t.Fatal(err)
	}
	failed, _ := NewTransfer("tr_2", "a", "b", 10)
	if err := failed.MarkFailed(ReasonInsufficientFunds); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []*Transfer{&processed, &failed} {
		before := *tr
		if err := tr.MarkProcessed(); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("MarkProcessed from %s: %v", before.Status, err)
		}
		if err := tr.MarkFailed("x"); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("MarkFailed from %s: %v", before.Status, err)
		}
		if *tr != before {
			t.Errorf("rejected transition changed the transfer: %+v", *tr)
		}
	}
}

func TestLedgerEntries(t *testing.T) {
	tr, _ := NewTransfer("tr_1", "a", "b", 100)
	if _, err := tr.LedgerEntries(); !errors.Is(err, ErrNotProcessed) {
		t.Fatalf("pending transfer: err = %v", err)
	}
	_ = tr.MarkProcessed()
	got, err := tr.LedgerEntries()
	if err != nil {
		t.Fatal(err)
	}
	want := [2]LedgerEntry{
		{WalletID: "a", TransferID: "tr_1", Type: Debit, Amount: 100},
		{WalletID: "b", TransferID: "tr_1", Type: Credit, Amount: 100},
	}
	if got != want {
		t.Fatalf("entries = %+v", got)
	}
}

func TestWalletMove(t *testing.T) {
	tests := []struct {
		name             string
		from, to, amount int64
		wantFrom, wantTo int64
		want             error
	}{
		{"ok", 100, 5, 40, 60, 45, nil},
		{"whole balance", 100, 0, 100, 0, 100, nil},
		{"insufficient", 10, 0, 11, 10, 0, ErrInsufficientFunds},
		{"overflow", 10, math.MaxInt64, 1, 10, math.MaxInt64, ErrBalanceOverflow},
		{"bad amount", 10, 0, 0, 10, 0, ErrInvalidAmount},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			from := Wallet{ID: "a", Balance: tc.from}
			to := Wallet{ID: "b", Balance: tc.to}
			err := Move(&from, &to, tc.amount)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if from.Balance != tc.wantFrom || to.Balance != tc.wantTo {
				t.Fatalf("balances = %d, %d", from.Balance, to.Balance)
			}
		})
	}
}
