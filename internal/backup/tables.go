package backup

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The row copy between databases, used both ways: Postgres into a snapshot
// (exportPostgres) and a snapshot into a fresh server (importRows).
//
// Both databases have the same tables and columns, made by the same
// migrations (Postgres runs them through store's translation), with two
// differences the copy has to bridge:
//
//   - every Postgres table has a rowid identity column that SQLite tables
//     have implicitly. It is copied too, because queries order by it. In a
//     SQLite table whose INTEGER PRIMARY KEY is the rowid, the key column
//     carries it instead.
//   - Postgres folds unquoted names to lower case.

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type column struct {
	name    string
	typ     string
	notNull bool
	pk      int
}

// sqliteColumns reads a SQLite table's columns and whether its rowid is an
// alias of an INTEGER PRIMARY KEY column.
func sqliteColumns(ctx context.Context, q queryer, table string) ([]column, bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT name, type, "notnull", pk FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var cols []column
	pks := 0
	intPK := false
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.name, &c.typ, &c.notNull, &c.pk); err != nil {
			return nil, false, err
		}
		if c.pk > 0 {
			pks++
			intPK = strings.EqualFold(strings.TrimSpace(c.typ), "INTEGER")
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(cols) == 0 {
		return nil, false, fmt.Errorf("table %s has no columns", table)
	}
	return cols, pks == 1 && intPK, nil
}

// resultColumns lists the columns a table has, as the database names them.
func resultColumns(ctx context.Context, q queryer, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT * FROM `+table+` WHERE 1=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	return cols, rows.Err()
}

// copyRows runs selectSQL on from and inserts each row with insertSQL, which
// has one placeholder per selected column.
func copyRows(ctx context.Context, from queryer, selectSQL string, to *sql.Tx, insertSQL string) (int64, error) {
	rows, err := from.QueryContext(ctx, selectSQL)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	ins, err := to.PrepareContext(ctx, insertSQL)
	if err != nil {
		return 0, err
	}
	defer ins.Close()
	vals := make([]any, len(names))
	ptrs := make([]any, len(names))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	var n int64
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return n, err
		}
		if _, err := ins.ExecContext(ctx, vals...); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

func placeholderList(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func quotedList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = quote(n)
	}
	return strings.Join(q, ",")
}

// exportPostgres writes every table of a Postgres store into a new SQLite
// database at path, reading them all in one repeatable-read transaction so
// the copy is one consistent point in time.
func exportPostgres(ctx context.Context, st *store.Store, path string) error {
	work, err := os.MkdirTemp(filepath.Dir(path), ".export-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	// The same migrations make the snapshot's tables. They are as new as the
	// source's: store refuses to open a database newer than this build, and
	// the source was opened by it.
	fresh, err := store.Open(work)
	if err != nil {
		return err
	}
	fresh.Close()
	snapPath := filepath.Join(work, DBName)
	snap, err := sql.Open("sqlite", "file:"+snapPath+"?_txlock=immediate&_pragma=foreign_keys(0)&_pragma=busy_timeout(10000)")
	if err != nil {
		return err
	}
	defer snap.Close()
	snap.SetMaxOpenConns(1)

	srcVersion, err := st.Version()
	if err != nil {
		return err
	}
	snapVersion, err := snapshotVersion(snap)
	if err != nil {
		return err
	}
	if srcVersion != snapVersion {
		return fmt.Errorf("the database is at schema version %d and this vaultdrive at %d: back up with the vaultdrive that runs the server", srcVersion, snapVersion)
	}

	src, err := st.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer src.Rollback()
	dst, err := snap.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer dst.Rollback()
	// Rows are copied as they are: the triggers that keep counters (used
	// space) would count them a second time.
	triggers, err := dropSQLiteTriggers(ctx, dst)
	if err != nil {
		return err
	}
	tables, err := sqliteTables(dst, ctx)
	if err != nil {
		return err
	}
	for _, t := range tables {
		cols, alias, err := sqliteColumns(ctx, dst, t)
		if err != nil {
			return err
		}
		pgCols, err := resultColumns(ctx, src, strings.ToLower(t))
		if err != nil {
			return fmt.Errorf("table %s: %w", t, err)
		}
		names := make([]string, len(cols))
		pgNames := make([]string, len(cols))
		for i, c := range cols {
			names[i], pgNames[i] = c.name, strings.ToLower(c.name)
		}
		for _, c := range pgCols {
			if c != "rowid" && !slices.Contains(pgNames, c) {
				return fmt.Errorf("table %s: column %s is in Postgres but not in this vaultdrive's schema", t, c)
			}
		}
		if !alias && slices.Contains(pgCols, "rowid") {
			names = append([]string{"rowid"}, names...)
			pgNames = append([]string{"rowid"}, pgNames...)
		}
		sel := `SELECT ` + quotedList(pgNames) + ` FROM ` + quote(strings.ToLower(t))
		ins := `INSERT INTO ` + quote(t) + `(` + quotedList(names) + `) VALUES(` + placeholderList(len(names)) + `)`
		// Rows the migrations seed (such as the operator audit chain's
		// head) are in the source too: the source's copy wins.
		if _, err := dst.ExecContext(ctx, `DELETE FROM `+quote(t)); err != nil {
			return fmt.Errorf("table %s: %w", t, err)
		}
		if _, err := copyRows(ctx, src, sel, dst, ins); err != nil {
			return fmt.Errorf("table %s: %w", t, err)
		}
	}
	for _, sqlText := range triggers {
		if _, err := dst.ExecContext(ctx, sqlText); err != nil {
			return err
		}
	}
	if err := dst.Commit(); err != nil {
		return err
	}
	if err := src.Commit(); err != nil {
		return err
	}
	if _, err := snap.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return err
	}
	// VACUUM INTO gives a single self-contained file, as the SQLite path
	// writes, with no WAL beside it.
	if _, err := snap.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return err
	}
	return nil
}

// dropSQLiteTriggers removes every trigger in a SQLite transaction and
// returns the statements that make them again.
func dropSQLiteTriggers(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, sql FROM sqlite_master WHERE type='trigger' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var names, stmts []string
	for rows.Next() {
		var n, s string
		if err := rows.Scan(&n, &s); err != nil {
			rows.Close()
			return nil, err
		}
		names, stmts = append(names, n), append(stmts, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, n := range names {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER `+quote(n)); err != nil {
			return nil, err
		}
	}
	return stmts, nil
}
