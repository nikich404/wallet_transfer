package domain

// EntryType is the side of a ledger entry.
type EntryType string

const (
	Debit  EntryType = "DEBIT"
	Credit EntryType = "CREDIT"
)

// LedgerEntry is one immutable line of the double-entry ledger.
type LedgerEntry struct {
	WalletID   string
	TransferID string
	Type       EntryType
	Amount     int64
}

// LedgerEntries returns the debit and credit of a processed transfer.
// The fixed-size array guarantees there are exactly two.
func (t Transfer) LedgerEntries() ([2]LedgerEntry, error) {
	if t.Status != StatusProcessed {
		return [2]LedgerEntry{}, ErrNotProcessed
	}
	return [2]LedgerEntry{
		{WalletID: t.FromWalletID, TransferID: t.ID, Type: Debit, Amount: t.Amount},
		{WalletID: t.ToWalletID, TransferID: t.ID, Type: Credit, Amount: t.Amount},
	}, nil
}
