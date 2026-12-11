package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"
)

func TestTxRollsBackOnErrorAndPanic(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	insert := func(tx *sql.Tx, k string) error {
		_, err := tx.Exec(`INSERT INTO meta(k,v) VALUES(?,?)`, k, []byte("v"))
		return err
	}
	boom := errors.New("boom")
	if err := st.Tx(func(tx *sql.Tx) error { _ = insert(tx, "failed"); return boom }); !errors.Is(err, boom) {
		t.Fatalf("Tx returned %v, want boom", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic did not reach the caller")
			}
		}()
		_ = st.Tx(func(tx *sql.Tx) error {
			_ = insert(tx, "panicked")
			panic("handler bug")
		})
	}()

	// The write lock was released: the next transaction neither waits for
	// the busy timeout nor fails.
	start := time.Now()
	if err := st.Tx(func(tx *sql.Tx) error { return insert(tx, "ok") }); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the next transaction waited %v for the lock", d)
	}
	for k, want := range map[string]int{"failed": 0, "panicked": 0, "ok": 1} {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM meta WHERE k=?`, k).Scan(&n); err != nil || n != want {
			t.Fatalf("rows for %q: %d (%v), want %d", k, n, err, want)
		}
	}
}

func TestNewIDHasNoTilde(t *testing.T) {
	for range 1000 {
		id := NewID()
		if len(id) != 32 {
			t.Fatalf("ID %q has length %d", id, len(id))
		}
		for _, r := range id {
			if r == '~' {
				t.Fatalf("ID %q contains ~", id)
			}
		}
	}
}

func TestTxContextCancelled(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithCancel(context.Background())
	err = st.TxContext(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(k,v) VALUES('cancelled','x')`); err != nil {
			return err
		}
		cancel()
		_, err := tx.ExecContext(ctx, `INSERT INTO meta(k,v) VALUES('after','x')`)
		return err
	})
	if err == nil {
		t.Fatal("transaction went on after its context was cancelled")
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM meta WHERE k IN ('cancelled','after')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows kept after a cancelled transaction: %d %v", n, err)
	}
	// The write lock was released: a later transaction commits.
	if err := st.Tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO meta(k,v) VALUES('later','x')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// Connections stay open between queries: under concurrent load, closing and
// reopening them (database/sql keeps two idle by default) costs more than
// the queries, and on Postgres loses each connection's statement cache.
func TestPoolKeepsConnections(t *testing.T) {
	stores := map[string]*Store{}
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stores["sqlite"] = s
	if dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES"); dsn != "" {
		p, err := OpenPostgres(dsn)
		if err != nil {
			t.Fatal(err)
		}
		stores["postgres"] = p
	}
	for name, s := range stores {
		t.Cleanup(func() { s.Close() })
		for range 3 {
			var wg sync.WaitGroup
			for range 32 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var n int
					if err := s.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
		}
		if st := s.DB.Stats(); st.MaxIdleClosed > 0 {
			t.Errorf("%s: %d connections closed for want of idle room (open %d)", name, st.MaxIdleClosed, st.OpenConnections)
		}
	}
}
