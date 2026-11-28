package domain

import "math"

// Wallet holds a balance in minor units.
type Wallet struct {
	ID      string
	Balance int64
}

// Move transfers amount between wallets. On error neither wallet changes.
func Move(from, to *Wallet, amount int64) error {
	switch {
	case amount <= 0:
		return ErrInvalidAmount
	case from.Balance < amount:
		return ErrInsufficientFunds
	case to.Balance > math.MaxInt64-amount:
		return ErrBalanceOverflow
	}
	from.Balance -= amount
	to.Balance += amount
	return nil
}
