-- +goose Up
CREATE TABLE wallets (
    id              TEXT PRIMARY KEY,
    opening_balance BIGINT NOT NULL CHECK (opening_balance >= 0),
    balance         BIGINT NOT NULL CHECK (balance >= 0)
);

CREATE TABLE transfers (
    id             TEXT PRIMARY KEY,
    from_wallet_id TEXT        NOT NULL REFERENCES wallets (id),
    to_wallet_id   TEXT        NOT NULL REFERENCES wallets (id),
    amount         BIGINT      NOT NULL CHECK (amount > 0),
    status         TEXT        NOT NULL CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED')),
    failure_reason TEXT        NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (from_wallet_id <> to_wallet_id)
);

CREATE TABLE ledger_entries (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    wallet_id   TEXT        NOT NULL REFERENCES wallets (id),
    transfer_id TEXT        NOT NULL REFERENCES transfers (id),
    type        TEXT        NOT NULL CHECK (type IN ('DEBIT', 'CREDIT')),
    amount      BIGINT      NOT NULL CHECK (amount > 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (transfer_id, type)
);

CREATE INDEX ledger_entries_wallet_idx ON ledger_entries (wallet_id, id);

-- transfer_id has no foreign key on purpose: the key is reserved
-- before the transfer row exists.
CREATE TABLE idempotency_records (
    key             TEXT PRIMARY KEY,
    request_hash    TEXT        NOT NULL,
    transfer_id     TEXT,
    response_status INT,
    response_body   BYTEA,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose StatementBegin
CREATE FUNCTION guard_transfer_state() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'PENDING' THEN
        RAISE EXCEPTION 'transfer % is final (%)', OLD.id, OLD.status
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER transfers_state_guard BEFORE UPDATE ON transfers
    FOR EACH ROW EXECUTE FUNCTION guard_transfer_state();

-- +goose StatementBegin
CREATE FUNCTION forbid_ledger_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'ledger_entries is append-only' USING ERRCODE = 'check_violation';
END $$;
-- +goose StatementEnd

CREATE TRIGGER ledger_append_only BEFORE UPDATE OR DELETE ON ledger_entries
    FOR EACH ROW EXECUTE FUNCTION forbid_ledger_change();

-- +goose StatementBegin
CREATE FUNCTION check_ledger_balance() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    tid   TEXT;
    t     transfers%ROWTYPE;
    total INT;
    good  INT;
BEGIN
    IF TG_TABLE_NAME = 'transfers' THEN
        tid := NEW.id;
    ELSE
        tid := NEW.transfer_id;
    END IF;

    SELECT * INTO t FROM transfers WHERE id = tid;

    SELECT count(*),
           count(*) FILTER (WHERE e.amount = t.amount AND
               ((e.type = 'DEBIT' AND e.wallet_id = t.from_wallet_id) OR
                (e.type = 'CREDIT' AND e.wallet_id = t.to_wallet_id)))
      INTO total, good
      FROM ledger_entries e
     WHERE e.transfer_id = tid;

    IF (t.status = 'PROCESSED' AND (total <> 2 OR good <> 2))
       OR (t.status <> 'PROCESSED' AND total <> 0) THEN
        RAISE EXCEPTION 'unbalanced ledger for transfer %', tid
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER transfers_ledger_check
    AFTER INSERT OR UPDATE ON transfers
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION check_ledger_balance();

CREATE CONSTRAINT TRIGGER entries_ledger_check
    AFTER INSERT ON ledger_entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION check_ledger_balance();

-- +goose Down
DROP TABLE idempotency_records, ledger_entries, transfers, wallets;
DROP FUNCTION check_ledger_balance, forbid_ledger_change, guard_transfer_state;
