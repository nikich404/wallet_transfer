// Package service contains the transfer workflow and idempotency behavior.
package service

import (
	"context"

	"github.com/nikich404/wallet-transfer/internal/domain"
)

// IdempotencyRecord is the stored outcome of a request.
type IdempotencyRecord struct {
	Key            string
	RequestHash    string
	TransferID     string
	ResponseStatus int
	ResponseBody   []byte
}

// Store runs a unit of work atomically. The interface is declared here,
// by its consumer, so the service does not depend on PostgreSQL.
type Store interface {
	// WithinTx commits if fn returns nil and rolls back otherwise.
	WithinTx(ctx context.Context, fn func(Tx) error) error
}

// Tx is the set of persistence operations available inside a transaction.
type Tx interface {
	// ReserveKey returns false if the key already exists.
	ReserveKey(ctx context.Context, key, requestHash string) (bool, error)
	GetRecord(ctx context.Context, key string) (IdempotencyRecord, error)
	SaveResult(ctx context.Context, rec IdempotencyRecord) error

	// LockWallets locks the rows until the transaction ends. It returns
	// domain.ErrWalletNotFound if either wallet is missing.
	LockWallets(ctx context.Context, firstID, secondID string) (map[string]domain.Wallet, error)
	UpdateBalance(ctx context.Context, w domain.Wallet) error

	InsertTransfer(ctx context.Context, t domain.Transfer) error
	// FinishTransfer stores a final status; the row must still be PENDING.
	FinishTransfer(ctx context.Context, t domain.Transfer) error
	InsertEntries(ctx context.Context, entries [2]domain.LedgerEntry) error
}
