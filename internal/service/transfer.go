package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/nikich404/wallet-transfer/internal/domain"
)

var (
	ErrMissingKey = errors.New("idempotencyKey is required")
	ErrKeyReused  = errors.New("idempotencyKey was already used with a different request")
)

// Request is the input of CreateTransfer.
type Request struct {
	IdempotencyKey string
	FromWalletID   string
	ToWalletID     string
	Amount         int64
}

// Result is what the handler writes to the client, first time or replayed.
type Result struct {
	Status   int
	Body     []byte
	Replayed bool
}

// ResponseBody is the JSON contract of a created or failed transfer.
type ResponseBody struct {
	TransferID    string `json:"transferId"`
	Status        string `json:"status"`
	FromWalletID  string `json:"fromWalletId"`
	ToWalletID    string `json:"toWalletId"`
	Amount        int64  `json:"amount"`
	FailureReason string `json:"failureReason,omitempty"`
}

// TransferService executes transfers.
type TransferService struct {
	store Store
	newID func() string
}

// NewTransferService wires the service. newID is injected for testability.
func NewTransferService(store Store, newID func() string) *TransferService {
	return &TransferService{store: store, newID: newID}
}

func (s *TransferService) CreateTransfer(ctx context.Context, req Request) (Result, error) {
	if req.IdempotencyKey == "" {
		return Result{}, ErrMissingKey
	}
	// Validate before opening a transaction: bad input must not touch the database.
	tr, err := domain.NewTransfer(s.newID(), req.FromWalletID, req.ToWalletID, req.Amount)
	if err != nil {
		return Result{}, err
	}
	hash, err := hashRequest(req)
	if err != nil {
		return Result{}, err
	}

	var res Result
	err = s.store.WithinTx(ctx, func(tx Tx) error {
		reserved, err := tx.ReserveKey(ctx, req.IdempotencyKey, hash)
		if err != nil {
			return err
		}
		if !reserved {
			replayed, err := replay(ctx, tx, req.IdempotencyKey, hash)
			if err != nil {
				return err
			}
			res = replayed
			return nil
		}

		final, status, err := execute(ctx, tx, tr)
		if err != nil {
			return err
		}
		body, err := json.Marshal(ResponseBody{
			TransferID:    final.ID,
			Status:        string(final.Status),
			FromWalletID:  final.FromWalletID,
			ToWalletID:    final.ToWalletID,
			Amount:        final.Amount,
			FailureReason: final.FailureReason,
		})
		if err != nil {
			return err
		}
		err = tx.SaveResult(ctx, IdempotencyRecord{
			Key:            req.IdempotencyKey,
			RequestHash:    hash,
			TransferID:     final.ID,
			ResponseStatus: status,
			ResponseBody:   body,
		})
		if err != nil {
			return err
		}
		res = Result{Status: status, Body: body}
		return nil
	})
	if err != nil {
		// After a failed COMMIT there is no success to report.
		return Result{}, err
	}
	return res, nil
}

// replay returns the stored response of a key that already exists. A different
// payload under the same key is a client bug and is rejected.
func replay(ctx context.Context, tx Tx, key, hash string) (Result, error) {
	rec, err := tx.GetRecord(ctx, key)
	if err != nil {
		return Result{}, err
	}
	if rec.RequestHash != hash {
		return Result{}, ErrKeyReused
	}
	return Result{Status: rec.ResponseStatus, Body: rec.ResponseBody, Replayed: true}, nil
}

// execute moves the money (or records the business failure) inside tx.
// It returns the final transfer and the HTTP status to store with it.
func execute(ctx context.Context, tx Tx, tr domain.Transfer) (domain.Transfer, int, error) {
	wallets, err := tx.LockWallets(ctx, tr.FromWalletID, tr.ToWalletID)
	if err != nil {
		return tr, 0, err
	}
	if err := tx.InsertTransfer(ctx, tr); err != nil {
		return tr, 0, err
	}

	from, to := wallets[tr.FromWalletID], wallets[tr.ToWalletID]
	err = domain.Move(&from, &to, tr.Amount)
	switch {
	case errors.Is(err, domain.ErrInsufficientFunds):
		if err := tr.MarkFailed(domain.ReasonInsufficientFunds); err != nil {
			return tr, 0, err
		}
		if err := tx.FinishTransfer(ctx, tr); err != nil {
			return tr, 0, err
		}
		return tr, http.StatusUnprocessableEntity, nil
	case err != nil:
		return tr, 0, err
	}

	if err := tr.MarkProcessed(); err != nil {
		return tr, 0, err
	}
	entries, err := tr.LedgerEntries()
	if err != nil {
		return tr, 0, err
	}
	if err := tx.UpdateBalance(ctx, from); err != nil {
		return tr, 0, err
	}
	if err := tx.UpdateBalance(ctx, to); err != nil {
		return tr, 0, err
	}
	if err := tx.InsertEntries(ctx, entries); err != nil {
		return tr, 0, err
	}
	if err := tx.FinishTransfer(ctx, tr); err != nil {
		return tr, 0, err
	}
	return tr, http.StatusCreated, nil
}

// hashRequest fingerprints the business payload. JSON encoding escapes and
// delimits every field, so different payloads cannot collide by concatenation.
func hashRequest(req Request) (string, error) {
	payload, err := json.Marshal(struct {
		From   string `json:"from"`
		To     string `json:"to"`
		Amount int64  `json:"amount"`
	}{req.FromWalletID, req.ToWalletID, req.Amount})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}
