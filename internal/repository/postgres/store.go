package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nikich404/wallet-transfer/internal/domain"
	"github.com/nikich404/wallet-transfer/internal/service"
)

var (
	_ service.Store = (*Store)(nil)
	_ service.Tx    = (*tx)(nil)
)

// Store is a PostgreSQL-backed service.Store.
type Store struct{ db *sql.DB }

// New returns a Store using db.
func New(db *sql.DB) *Store { return &Store{db: db} }

// WithinTx runs fn in a READ COMMITTED transaction.
func (s *Store) WithinTx(ctx context.Context, fn func(service.Tx) error) error {
	t, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = t.Rollback() }() // no-op after a successful commit

	if err := fn(&tx{t}); err != nil {
		return err
	}
	if err := t.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

type tx struct{ q *sql.Tx }

// execOne runs a statement that must affect exactly one row.
func (t *tx) execOne(ctx context.Context, op, query string, args ...any) error {
	res, err := t.q.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return fmt.Errorf("%s: affected %d rows, want 1", op, n)
	}
	return nil
}

func (t *tx) ReserveKey(ctx context.Context, key, hash string) (bool, error) {
	// A concurrent insert of the same key waits here until the other
	// transaction commits or rolls back.
	res, err := t.q.ExecContext(ctx,
		`INSERT INTO idempotency_records (key, request_hash) VALUES ($1, $2)
		 ON CONFLICT (key) DO NOTHING`, key, hash)
	if err != nil {
		return false, fmt.Errorf("reserve key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("reserve key: %w", err)
	}
	return n == 1, nil
}

func (t *tx) GetRecord(ctx context.Context, key string) (service.IdempotencyRecord, error) {
	r := service.IdempotencyRecord{Key: key}
	// transfer_id and response_status are NULL until SaveResult runs.
	var transferID sql.NullString
	var status sql.NullInt64
	err := t.q.QueryRowContext(ctx,
		`SELECT request_hash, transfer_id, response_status, response_body
		   FROM idempotency_records WHERE key = $1`, key).
		Scan(&r.RequestHash, &transferID, &status, &r.ResponseBody)
	if err != nil {
		return r, fmt.Errorf("get idempotency record: %w", err)
	}
	r.TransferID, r.ResponseStatus = transferID.String, int(status.Int64)
	return r, nil
}

func (t *tx) SaveResult(ctx context.Context, r service.IdempotencyRecord) error {
	return t.execOne(ctx, "save result",
		`UPDATE idempotency_records
		    SET transfer_id = $2, response_status = $3, response_body = $4
		  WHERE key = $1`,
		r.Key, r.TransferID, r.ResponseStatus, r.ResponseBody)
}

func (t *tx) LockWallets(ctx context.Context, a, b string) (map[string]domain.Wallet, error) {
	// Lock one row at a time in ascending order, so that every transaction
	// acquires locks in the same order and A->B cannot deadlock with B->A.
	if b < a {
		a, b = b, a
	}
	wallets := make(map[string]domain.Wallet, 2)
	for _, id := range []string{a, b} {
		w := domain.Wallet{ID: id}
		err := t.q.QueryRowContext(ctx,
			`SELECT balance FROM wallets WHERE id = $1 FOR UPDATE`, id).Scan(&w.Balance)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrWalletNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("lock wallet %s: %w", id, err)
		}
		wallets[id] = w
	}
	return wallets, nil
}

func (t *tx) UpdateBalance(ctx context.Context, w domain.Wallet) error {
	return t.execOne(ctx, "update balance",
		`UPDATE wallets SET balance = $2 WHERE id = $1`, w.ID, w.Balance)
}

func (t *tx) InsertTransfer(ctx context.Context, tr domain.Transfer) error {
	return t.execOne(ctx, "insert transfer",
		`INSERT INTO transfers (id, from_wallet_id, to_wallet_id, amount, status)
		 VALUES ($1, $2, $3, $4, $5)`,
		tr.ID, tr.FromWalletID, tr.ToWalletID, tr.Amount, string(tr.Status))
}

func (t *tx) FinishTransfer(ctx context.Context, tr domain.Transfer) error {
	return t.execOne(ctx, "finish transfer",
		`UPDATE transfers SET status = $2, failure_reason = $3, updated_at = now()
		  WHERE id = $1 AND status = 'PENDING'`,
		tr.ID, string(tr.Status), tr.FailureReason)
}

func (t *tx) InsertEntries(ctx context.Context, e [2]domain.LedgerEntry) error {
	for _, x := range e {
		err := t.execOne(ctx, "insert ledger entry",
			`INSERT INTO ledger_entries (wallet_id, transfer_id, type, amount)
			 VALUES ($1, $2, $3, $4)`,
			x.WalletID, x.TransferID, string(x.Type), x.Amount)
		if err != nil {
			return err
		}
	}
	return nil
}
