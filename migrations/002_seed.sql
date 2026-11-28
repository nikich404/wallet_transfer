-- +goose Up
INSERT INTO wallets (id, opening_balance, balance) VALUES
    ('wallet_1', 1000, 1000),
    ('wallet_2', 500, 500);

-- +goose Down
DELETE FROM wallets WHERE id IN ('wallet_1', 'wallet_2');
