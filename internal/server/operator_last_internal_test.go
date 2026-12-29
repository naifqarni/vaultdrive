package server

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// Two operators changing each other's accounts at once cannot leave the
// panel with no active operator: the changes take turns, and the second
// sees the first's result.
func TestOperatorChangesLeaveOneActive(t *testing.T) {
	st := pgtest.Open(t)
	for _, name := range []string{"ann", "bob"} {
		if err := st.Tx(func(tx *sql.Tx) error {
			id, err := newEnrollment(tx, name, "test", "code-"+name, true, true)
			if err != nil {
				return err
			}
			return store.SetOperatorStatus(context.TODO(), tx, id, operatorActive)
		}); err != nil {
			t.Fatal(err)
		}
	}
	disable := func(name string) func(tx *sql.Tx) error {
		return func(tx *sql.Tx) error { _, err := setOperatorDisabledTx(tx, name, true, false); return err }
	}
	reset := func(tx *sql.Tx) error {
		_, err := newEnrollment(tx, "ann", "bob", "new-code", false, false)
		return err
	}
	for round := 0; round < 4; round++ {
		// A disable against a reset, then the two disabling each other.
		change := []func(tx *sql.Tx) error{disable("bob"), reset}
		if round >= 2 {
			change[1] = disable("ann")
		}
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range change {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = st.TxContext(store.WithLocks(context.Background(), operatorAccountsLock), change[(i+round)%2])
			}()
		}
		wg.Wait()
		if n, err := activeOperators(st.DB); err != nil || n != 1 {
			t.Fatalf("round %d: %d active operators (%v), errors %v", round, n, err, errs)
		}
		if !errors.Is(errs[0], errLastOperator) && !errors.Is(errs[1], errLastOperator) {
			t.Fatalf("round %d: neither change was refused: %v", round, errs)
		}
		// Back to two active operators.
		if _, err := st.DB.Exec(`UPDATE operators SET status=?`, operatorActive); err != nil {
			t.Fatal(err)
		}
	}
}
