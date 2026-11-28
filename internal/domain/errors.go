// Package domain holds entities and business rules. It depends on nothing else.
package domain

import "errors"

var (
	ErrInvalidWallet     = errors.New("wallet id is required")
	ErrSameWallet        = errors.New("source and destination wallets must differ")
	ErrInvalidAmount     = errors.New("amount must be positive")
	ErrInsufficientFunds = errors.New("insufficient funds")
	ErrBalanceOverflow   = errors.New("destination balance overflow")
	ErrInvalidTransition = errors.New("invalid transfer state transition")
	ErrNotProcessed      = errors.New("transfer is not processed")
	ErrWalletNotFound    = errors.New("wallet not found")
)
