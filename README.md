# Wallet Transfer Service

A small Go service for wallet-to-wallet transfers with idempotent requests, a
double-entry ledger and safe concurrent execution on PostgreSQL.

Design decisions, failure modes and trade-offs are in [docs/DESIGN.md](docs/DESIGN.md).

## Run

```bash
cp .env.example .env
docker compose up --build
```

The server listens on `localhost:8080`, applies the migrations on start and
seeds two wallets: `wallet_1` (1000) and `wallet_2` (500). Amounts are integers
in minor units (e.g. cents).

```bash
curl -i -X POST localhost:8080/transfers \
  -d '{"idempotencyKey":"abc123","fromWalletId":"wallet_1","toWalletId":"wallet_2","amount":100}'
```

Send the same command again: the response is identical, carries the header
`Idempotent-Replayed: true`, and no second transfer is made.

| Case | HTTP |
|---|---|
| Transfer processed | 201 |
| Insufficient funds (stored as FAILED, replayable) | 422 |
| Invalid request | 400 |
| Wallet not found | 404 |
| Key reused with a different payload | 409 |
| Internal error | 500 |

## Tests

```bash
make test               # domain, service and handler tests (no database needed)
make test-integration   # unit tests + real PostgreSQL (needs Docker)
```

`make test-integration` starts the PostgreSQL container, creates a separate
`wallet_test` database and runs the tests with `-tags=integration`. They cover
atomicity, duplicate requests, 20 concurrent duplicates, concurrent debits
(no double spending), opposing transfers (no deadlocks) and the invariants
enforced by the database itself.

## Layout

```
cmd/server                  entry point, wiring, graceful shutdown
internal/handler            HTTP: validation, status mapping, logging
internal/service            transfer workflow and idempotency; declares the Store port
internal/domain             entities, state machine, business rules
internal/repository/postgres  PostgreSQL implementation of the Store port
migrations                  goose SQL migrations (embedded in the binary)
docs/DESIGN.md              design note
```

