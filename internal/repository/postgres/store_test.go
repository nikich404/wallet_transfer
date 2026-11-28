//go:build integration

// Integration tests run against a real PostgreSQL. They TRUNCATE all tables,
// so TEST_DATABASE_URL must point to a disposable database:
//
//	make test-integration
package postgres_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/nikich404/wallet-transfer/internal/domain"
	"github.com/nikich404/wallet-transfer/internal/repository/postgres"
	"github.com/nikich404/wallet-transfer/internal/service"
	"github.com/nikich404/wallet-transfer/migrations"
)

var idCounter atomic.Int64

// openDB connects, applies migrations and empties all tables.
func openDB(t *testing.T) *sql.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(30)
	if err := db.Ping(); err != nil {
		t.Fatalf("ping: %v", err)
	}

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.Exec(`TRUNCATE ledger_entries, transfers, idempotency_records, wallets CASCADE`); err != nil {
		t.Fatal(err)
	}
	return db
}

func seed(t *testing.T, db *sql.DB, balances map[string]int64) {
	t.Helper()
	for id, b := range balances {
		if _, err := db.Exec(
			`INSERT INTO wallets (id, opening_balance, balance) VALUES ($1, $2, $2)`, id, b); err != nil {
			t.Fatal(err)
		}
	}
}

func newService(db *sql.DB) *service.TransferService {
	return service.NewTransferService(postgres.New(db), func() string {
		return fmt.Sprintf("tr_%d", idCounter.Add(1))
	})
}

func req(key, from, to string, amount int64) service.Request {
	return service.Request{IdempotencyKey: key, FromWalletID: from, ToWalletID: to, Amount: amount}
}

func scanInt(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func balance(t *testing.T, db *sql.DB, id string) int64 {
	t.Helper()
	return scanInt(t, db, `SELECT balance FROM wallets WHERE id = $1`, id)
}

func count(t *testing.T, db *sql.DB, table string) int64 {
	t.Helper()
	return scanInt(t, db, `SELECT count(*) FROM `+table)
}

func countStatus(t *testing.T, db *sql.DB, status string) int64 {
	t.Helper()
	return scanInt(t, db, `SELECT count(*) FROM transfers WHERE status = $1`, status)
}

// assertLedgerInvariants checks what must hold after any sequence of transfers:
// stored balances match the ledger, debits equal credits, money is conserved.
func assertLedgerInvariants(t *testing.T, db *sql.DB, wantTotal int64) {
	t.Helper()
	mismatched := scanInt(t, db, `
		SELECT count(*) FROM wallets w
		LEFT JOIN (
			SELECT wallet_id,
			       SUM(CASE type WHEN 'CREDIT' THEN amount ELSE -amount END) AS net
			  FROM ledger_entries GROUP BY wallet_id
		) l ON l.wallet_id = w.id
		WHERE w.balance <> w.opening_balance + COALESCE(l.net, 0)`)
	if mismatched != 0 {
		t.Errorf("%d wallets have a balance that does not match the ledger", mismatched)
	}
	unbalanced := scanInt(t, db, `
		SELECT count(*) FROM (
			SELECT 1
			  FROM ledger_entries
			HAVING COALESCE(SUM(amount) FILTER (WHERE type = 'DEBIT'), 0)
			    <> COALESCE(SUM(amount) FILTER (WHERE type = 'CREDIT'), 0)
		) x`)
	if unbalanced != 0 {
		t.Error("total debits differ from total credits")
	}
	if total := scanInt(t, db, `SELECT COALESCE(SUM(balance), 0) FROM wallets`); total != wantTotal {
		t.Errorf("sum of balances = %d, want %d", total, wantTotal)
	}
}

func TestTransferMovesMoneyAndWritesLedger(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 100, "b": 0})

	res, err := newService(db).CreateTransfer(context.Background(), req("k1", "a", "b", 40))
	if err != nil {
		t.Fatal(err)
	}

	if res.Status != http.StatusCreated {
		t.Errorf("status = %d, want 201", res.Status)
	}
	if a, b := balance(t, db, "a"), balance(t, db, "b"); a != 60 || b != 40 {
		t.Errorf("balances = %d, %d; want 60, 40", a, b)
	}
	if n := countStatus(t, db, "PROCESSED"); n != 1 {
		t.Errorf("processed transfers = %d, want 1", n)
	}
	if n := count(t, db, "ledger_entries"); n != 2 {
		t.Errorf("ledger entries = %d, want 2", n)
	}
	assertLedgerInvariants(t, db, 100)
}

func TestInsufficientFundsIsStoredAsFailed(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 10, "b": 0})
	svc := newService(db)

	first, err := svc.CreateTransfer(context.Background(), req("k1", "a", "b", 50))
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateTransfer(context.Background(), req("k1", "a", "b", 50))
	if err != nil {
		t.Fatal(err)
	}

	if first.Status != http.StatusUnprocessableEntity || !second.Replayed || second.Status != first.Status {
		t.Errorf("first = %+v, second = %+v", first, second)
	}
	if n := countStatus(t, db, "FAILED"); n != 1 {
		t.Errorf("failed transfers = %d, want 1", n)
	}
	if n := count(t, db, "ledger_entries"); n != 0 {
		t.Errorf("ledger entries = %d, want 0", n)
	}
	assertLedgerInvariants(t, db, 10)
}

func TestKeyReusedAndUnknownWalletStoreNothing(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 100, "b": 0})
	svc := newService(db)
	ctx := context.Background()

	if _, err := svc.CreateTransfer(ctx, req("k1", "a", "b", 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTransfer(ctx, req("k1", "a", "b", 20)); !errors.Is(err, service.ErrKeyReused) {
		t.Errorf("error = %v, want ErrKeyReused", err)
	}
	if _, err := svc.CreateTransfer(ctx, req("k2", "a", "missing", 10)); !errors.Is(err, domain.ErrWalletNotFound) {
		t.Errorf("error = %v, want ErrWalletNotFound", err)
	}

	if n := count(t, db, "idempotency_records"); n != 1 {
		t.Errorf("idempotency records = %d, want 1 (the unknown-wallet key must be rolled back)", n)
	}
	if n := count(t, db, "transfers"); n != 1 {
		t.Errorf("transfers = %d, want 1", n)
	}
	assertLedgerInvariants(t, db, 100)
}

// 20 goroutines send the same request at once: exactly one executes.
func TestConcurrentDuplicatesExecuteOnce(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 100, "b": 0})
	svc := newService(db)

	const n = 20
	results := make([]service.Result, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = svc.CreateTransfer(context.Background(), req("same", "a", "b", 40))
		}()
	}
	wg.Wait()

	fresh := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		if !results[i].Replayed {
			fresh++
		}
		if results[i].Status != results[0].Status || string(results[i].Body) != string(results[0].Body) {
			t.Errorf("response %d differs from response 0", i)
		}
	}
	if fresh != 1 {
		t.Errorf("%d requests executed, want exactly 1", fresh)
	}
	if a, b := balance(t, db, "a"), balance(t, db, "b"); a != 60 || b != 40 {
		t.Errorf("balances = %d, %d; want 60, 40", a, b)
	}
	if c := count(t, db, "transfers"); c != 1 {
		t.Errorf("transfers = %d, want 1", c)
	}
	assertLedgerInvariants(t, db, 100)
}

// Balance 100, twenty different transfers of 10: no double spending.
func TestConcurrentDebitsDoNotOverspend(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 100, "b": 0})
	svc := newService(db)

	const n = 20
	results := make([]service.Result, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = svc.CreateTransfer(context.Background(), req(fmt.Sprintf("k%d", i), "a", "b", 10))
		}()
	}
	wg.Wait()

	created, rejected := 0, 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		switch results[i].Status {
		case http.StatusCreated:
			created++
		case http.StatusUnprocessableEntity:
			rejected++
		default:
			t.Errorf("request %d: unexpected status %d", i, results[i].Status)
		}
	}
	if created != 10 || rejected != 10 {
		t.Errorf("created = %d, rejected = %d; want 10 and 10", created, rejected)
	}
	if a, b := balance(t, db, "a"), balance(t, db, "b"); a != 0 || b != 100 {
		t.Errorf("balances = %d, %d; want 0, 100", a, b)
	}
	if p, f := countStatus(t, db, "PROCESSED"), countStatus(t, db, "FAILED"); p != 10 || f != 10 {
		t.Errorf("processed = %d, failed = %d; want 10 and 10", p, f)
	}
	if e := count(t, db, "ledger_entries"); e != 20 {
		t.Errorf("ledger entries = %d, want 20", e)
	}
	assertLedgerInvariants(t, db, 100)
}

// A->B and B->A at the same time: the ascending lock order prevents deadlocks.
func TestOpposingTransfersDoNotDeadlock(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 1000, "b": 1000})
	svc := newService(db)

	const n = 100
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			from, to := "a", "b"
			if i%2 == 1 {
				from, to = "b", "a"
			}
			_, errs[i] = svc.CreateTransfer(context.Background(), req(fmt.Sprintf("k%d", i), from, to, 1))
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("request %d: %v", i, err)
		}
	}
	if p := countStatus(t, db, "PROCESSED"); p != n {
		t.Errorf("processed = %d, want %d", p, n)
	}
	assertLedgerInvariants(t, db, 2000)
}

// An error after some writes must leave nothing behind.
func TestWithinTxRollsBackOnError(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 100, "b": 0})
	store := postgres.New(db)
	boom := errors.New("boom")
	ctx := context.Background()

	err := store.WithinTx(ctx, func(tx service.Tx) error {
		if _, err := tx.ReserveKey(ctx, "k1", "hash"); err != nil {
			return err
		}
		if err := tx.UpdateBalance(ctx, domain.Wallet{ID: "a", Balance: 1}); err != nil {
			return err
		}
		return boom
	})

	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want boom", err)
	}
	if a := balance(t, db, "a"); a != 100 {
		t.Errorf("balance = %d, want 100 (rolled back)", a)
	}
	if n := count(t, db, "idempotency_records"); n != 0 {
		t.Errorf("idempotency records = %d, want 0", n)
	}
}

// The database enforces the invariants on its own, even against code that is wrong.
func TestDatabaseRejectsInvalidChanges(t *testing.T) {
	db := openDB(t)
	seed(t, db, map[string]int64{"a": 100, "b": 0})
	if _, err := newService(db).CreateTransfer(context.Background(), req("k1", "a", "b", 10)); err != nil {
		t.Fatal(err)
	}

	tests := []struct{ name, stmt string }{
		{"negative balance", `UPDATE wallets SET balance = -1 WHERE id = 'a'`},
		{"update ledger entry", `UPDATE ledger_entries SET amount = 1`},
		{"delete ledger entry", `DELETE FROM ledger_entries`},
		{"leave a final state", `UPDATE transfers SET status = 'FAILED'`},
		{"processed transfer without entries",
			`INSERT INTO transfers (id, from_wallet_id, to_wallet_id, amount, status)
			 VALUES ('orphan', 'a', 'b', 10, 'PROCESSED')`},
		{"third ledger entry",
			`INSERT INTO ledger_entries (wallet_id, transfer_id, type, amount)
			 SELECT wallet_id, transfer_id, type, amount FROM ledger_entries WHERE type = 'DEBIT'`},
		{"same wallet transfer",
			`INSERT INTO transfers (id, from_wallet_id, to_wallet_id, amount, status)
			 VALUES ('self', 'a', 'a', 10, 'PENDING')`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := db.Exec(tc.stmt); err == nil {
				t.Fatal("statement was accepted, want a database error")
			}
		})
	}
	assertLedgerInvariants(t, db, 100)
}
