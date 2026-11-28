# Wallet transfer service

Implements `POST /transfers` with idempotency, a double-entry ledger and safe
concurrent execution. Full design note: `docs/DESIGN.md`.

## Database schema design
- `wallets`: stored `balance` with `CHECK (balance >= 0)` plus an immutable
  `opening_balance`. Invariant: `balance = opening_balance + credits - debits`.
- `transfers`: state machine `PENDING -> PROCESSED | FAILED`. CHECKs on amount,
  status and `from <> to`. A trigger forbids leaving a final state.
- `ledger_entries`: append-only (trigger), `UNIQUE (transfer_id, type)`. A deferred
  constraint trigger verifies at COMMIT that a PROCESSED transfer has exactly one
  DEBIT and one CREDIT with the right wallets and amount, and any other transfer has none.
- `idempotency_records`: `PRIMARY KEY (key)`, request hash, stored HTTP status and body.
- Indexes: primary keys, the unique `(transfer_id, type)` index, `ledger_entries(wallet_id, id)`.
- Amounts are `BIGINT` in minor units; no floats.

## Idempotency strategy
The key is the primary key of `idempotency_records`. Inside the transaction the
service runs `INSERT ... ON CONFLICT DO NOTHING`. A concurrent duplicate waits on that
INSERT until the first transaction ends; if it committed, the duplicate inserts
nothing, reads the stored response and returns it byte-for-byte (`Idempotent-Replayed: true`).
If the first one rolled back, the duplicate proceeds as the first request. A SHA-256 of
`(from, to, amount)` detects the same key with a different payload (409).
Business failures (insufficient funds) are stored and replayed; validation errors,
unknown wallets and internal errors are not stored, so the client can retry.

## Concurrency handling
One transaction per request, `READ COMMITTED`. Both wallets are locked with
`SELECT ... FOR UPDATE` in ascending id order, so A->B and B->A cannot deadlock, and
two debits of one wallet are serialized, so there is no double spending. I chose row locks
over optimistic locking (retry storms on a hot wallet) and over `SERIALIZABLE` (needs a
retry loop for serialization failures). Integration tests cover 20 concurrent duplicates,
20 concurrent debits against a balance that covers only 10, and 100 opposing transfers.

## Assumptions and trade-offs
- Single currency, single database, no authentication.
- Wallets are seeded by a migration; there is no wallet API.
- Idempotency records never expire (production needs a retention policy).
- "Exactly two ledger entries" applies to PROCESSED transfers; FAILED ones move no money.
- A hot wallet serializes its transfers: correctness over throughput.
- Not done (optional in the task): balance API, transfer history API, metrics.

## Testing
- `make test`: domain, service (in-memory store) and handler (`httptest`) tests.
- `make test-integration`: real PostgreSQL, including concurrency and DB-level constraints.

## AI usage
1. **Tool:** Claude (claude.ai chat with code execution).

What the AI generated: design note, migrations, repository, tests, readme and comments.
What I wrote, changed, or verified myself. All files without  design note, migrations, repository, tests, readme.
I reviewed all of it and can explain it.
