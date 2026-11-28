                  # Wallet Transfer Service — Design Note

## 1. Problem statement
Move money between two wallets so that retries, duplicates, concurrent requests
and crashes never create, lose or double-spend money.

## 2. API contract
`POST /transfers`

```json
{"idempotencyKey":"abc123","fromWalletId":"wallet_1","toWalletId":"wallet_2","amount":100}
```
`amount` is a positive integer in minor units (e.g. cents). Floats are never used.

| Case | HTTP | Stored under the key? |
|---|---|---|
| Transfer processed | 201 | yes |
| Insufficient funds (transfer is FAILED) | 422 | yes |
| Invalid request (bad JSON, unknown field, non-integer amount, missing key) | 400 | no |
| Body larger than 1 MiB | 413 | no |
| Wallet not found | 404 | no |
| Key reused with a different payload | 409 | original record is kept |
| Internal error | 500 | no (transaction rolled back) |

Success / business failure body:
```json
{"transferId":"tr_...","status":"PROCESSED","fromWalletId":"wallet_1","toWalletId":"wallet_2","amount":100}
```
A FAILED transfer also has `"failureReason":"INSUFFICIENT_FUNDS"`.
Error body: `{"error":"message"}`.
A replayed response is byte-identical to the original (same status and body) and
adds the header `Idempotent-Replayed: true`. `GET /healthz` returns 200.

## 3. Expected behavior and side effects
A PROCESSED transfer atomically: inserts the transfer, updates two balances,
inserts one DEBIT and one CREDIT, and stores the response under the key.
A FAILED transfer stores the transfer and the response only. No money moves.

## 4. Database schema
- `wallets`: stored `balance` (CHECK >= 0) plus immutable `opening_balance`.
  Invariant: `balance = opening_balance + credits - debits`.
- `transfers`: state machine PENDING -> PROCESSED | FAILED. CHECKs on amount,
  distinct wallets, status. A trigger forbids leaving a final state.
- `ledger_entries`: append-only; UNIQUE (transfer_id, type). A deferred
  constraint trigger verifies at COMMIT that a PROCESSED transfer has exactly
  two matching entries and any other transfer has none.
- `idempotency_records`: PRIMARY KEY on the key, request hash, stored response.

Indexes: primary keys, the UNIQUE (transfer_id, type) index, and
`ledger_entries(wallet_id, id)` for wallet history.

## 5. Transaction and concurrency strategy
One database transaction per request, isolation READ COMMITTED:
1. `INSERT ... ON CONFLICT DO NOTHING` into `idempotency_records`.
2. If the key already exists: compare hashes, return the stored response.
3. Lock both wallets with `SELECT ... FOR UPDATE`, always in ascending id order
   (prevents deadlocks between A->B and B->A).
4. Insert the PENDING transfer, check funds on the locked balance.
5. Update balances, insert ledger entries, set final status.
6. Store the response, COMMIT.

Why row locks: the conflict is on specific rows, so locking them is explicit and
needs no retry loop. Optimistic locking retries heavily on a hot wallet.
SERIALIZABLE is also correct but requires retrying serialization failures.

## 6. Idempotency
The key is the primary key of `idempotency_records`. A concurrent duplicate
blocks on the INSERT until the first transaction ends. If it committed, the
duplicate inserts nothing and reads the stored response. If it rolled back, the
duplicate proceeds as the first request. The request hash (SHA-256 of from, to,
amount) detects key reuse with a different payload.

## 7. Failure modes and retries
- Crash or lost connection before COMMIT: nothing is persisted; retry is safe.
- Response lost after COMMIT: retry returns the stored response.
- PENDING exists only inside the transaction, so no stuck transfers.

## 8. Observability
Structured logs (`log/slog`): idempotency key, transfer id, status, replayed,
duration. Internal error details are logged, not returned to clients.

## 9. Testing strategy
Domain unit tests; service behavior tests with an in-memory store; integration
tests against real PostgreSQL (atomicity, duplicates, concurrent debits).

## 10. Assumptions and tradeoffs
- Single currency, single database. Authentication is out of scope.
- Wallets are seeded; there is no wallet creation API.
- Idempotency records never expire (production would add a retention policy).
- "Exactly two entries" applies to PROCESSED transfers; FAILED ones move nothing.
- The HTTP status is replayed together with the body (including 201).
- A hot wallet serializes its transfers: correctness over throughput.
