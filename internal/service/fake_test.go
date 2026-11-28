package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/nikich404/wallet-transfer/internal/domain"
)

var errInjected = errors.New("injected failure")

type state struct {
	wallets   map[string]domain.Wallet
	transfers map[string]domain.Transfer
	records   map[string]IdempotencyRecord
	entries   []domain.LedgerEntry
}

// fakeStore is an in-memory Store. One mutex stands in for database locks and
// a state copy stands in for rollback. Real locking is proven only by the
// PostgreSQL integration tests.
type fakeStore struct {
	mu         sync.Mutex
	state      state
	failInsert bool // make InsertEntries fail, after balances were updated
}

func newFakeStore() *fakeStore {
	return &fakeStore{state: state{
		wallets: map[string]domain.Wallet{
			"wallet_1": {ID: "wallet_1", Balance: 1000},
			"wallet_2": {ID: "wallet_2", Balance: 500},
		},
		transfers: map[string]domain.Transfer{},
		records:   map[string]IdempotencyRecord{},
	}}
}

func (f *fakeStore) WithinTx(_ context.Context, fn func(Tx) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	draft := state{
		wallets:   maps.Clone(f.state.wallets),
		transfers: maps.Clone(f.state.transfers),
		records:   maps.Clone(f.state.records),
		entries:   slices.Clone(f.state.entries),
	}
	if err := fn(&fakeTx{s: &draft, failInsert: f.failInsert}); err != nil {
		return err
	}
	f.state = draft
	return nil
}

type fakeTx struct {
	s          *state
	failInsert bool
}

func (t *fakeTx) ReserveKey(_ context.Context, key, hash string) (bool, error) {
	if _, ok := t.s.records[key]; ok {
		return false, nil
	}
	t.s.records[key] = IdempotencyRecord{Key: key, RequestHash: hash}
	return true, nil
}

func (t *fakeTx) GetRecord(_ context.Context, key string) (IdempotencyRecord, error) {
	r, ok := t.s.records[key]
	if !ok {
		return r, errors.New("record not found")
	}
	return r, nil
}

func (t *fakeTx) SaveResult(_ context.Context, r IdempotencyRecord) error {
	old, ok := t.s.records[r.Key]
	if !ok {
		return errors.New("key was not reserved")
	}
	old.TransferID, old.ResponseStatus, old.ResponseBody = r.TransferID, r.ResponseStatus, r.ResponseBody
	t.s.records[r.Key] = old
	return nil
}

func (t *fakeTx) LockWallets(_ context.Context, a, b string) (map[string]domain.Wallet, error) {
	out := map[string]domain.Wallet{}
	for _, id := range []string{a, b} {
		w, ok := t.s.wallets[id]
		if !ok {
			return nil, domain.ErrWalletNotFound
		}
		out[id] = w
	}
	return out, nil
}

func (t *fakeTx) UpdateBalance(_ context.Context, w domain.Wallet) error {
	t.s.wallets[w.ID] = w
	return nil
}

func (t *fakeTx) InsertTransfer(_ context.Context, tr domain.Transfer) error {
	if _, ok := t.s.transfers[tr.ID]; ok {
		return errors.New("duplicate transfer id")
	}
	t.s.transfers[tr.ID] = tr
	return nil
}

func (t *fakeTx) FinishTransfer(_ context.Context, tr domain.Transfer) error {
	if t.s.transfers[tr.ID].Status != domain.StatusPending {
		return domain.ErrInvalidTransition
	}
	t.s.transfers[tr.ID] = tr
	return nil
}

func (t *fakeTx) InsertEntries(_ context.Context, e [2]domain.LedgerEntry) error {
	if t.failInsert {
		return errInjected
	}
	t.s.entries = append(t.s.entries, e[0], e[1])
	return nil
}
