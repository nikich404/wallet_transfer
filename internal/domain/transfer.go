package domain

// Status is the state of a transfer.
type Status string

const (
	StatusPending   Status = "PENDING"
	StatusProcessed Status = "PROCESSED"
	StatusFailed    Status = "FAILED"
)

// ReasonInsufficientFunds explains why a transfer is FAILED.
const ReasonInsufficientFunds = "INSUFFICIENT_FUNDS"

// Transfer moves Amount (in minor units) between two wallets.
type Transfer struct {
	ID            string
	FromWalletID  string
	ToWalletID    string
	Amount        int64
	Status        Status
	FailureReason string
}

// NewTransfer validates the input and returns a PENDING transfer.
func NewTransfer(id, from, to string, amount int64) (Transfer, error) {
	switch {
	case from == "" || to == "":
		return Transfer{}, ErrInvalidWallet
	case from == to:
		return Transfer{}, ErrSameWallet
	case amount <= 0:
		return Transfer{}, ErrInvalidAmount
	}
	return Transfer{ID: id, FromWalletID: from, ToWalletID: to, Amount: amount, Status: StatusPending}, nil
}

// MarkProcessed performs PENDING -> PROCESSED.
func (t *Transfer) MarkProcessed() error {
	if t.Status != StatusPending {
		return ErrInvalidTransition
	}
	t.Status = StatusProcessed
	return nil
}

// MarkFailed performs PENDING -> FAILED.
func (t *Transfer) MarkFailed(reason string) error {
	if t.Status != StatusPending {
		return ErrInvalidTransition
	}
	t.Status = StatusFailed
	t.FailureReason = reason
	return nil
}
