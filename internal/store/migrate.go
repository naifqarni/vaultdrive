package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Versioned schema migrations.
//
// The schema is the sum of the files in migrations/, applied in order of
// their ID. The first eight are numbered (0001_baseline.sql to
// 0008_tenants.sql); every later one is named by the UTC time it was written,
// YYYYMMDDHHMMSS_name.sql, so two branches adding a migration at once do not
// collide. Each one runs once, in a transaction that also records its ID in
// schema_migrations, and a database is up to date when every ID is recorded
// there: a migration merged after a newer one was applied still runs. A
// database at schema version N from before timestamp IDs has the rows 1..N,
// so it needs nothing re-run.
//
// Rules for new migrations are in docs/storage.md ("Changing the schema").

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migration is one schema change. Version is its ID: 1 to 8 for the
// numbered ones, YYYYMMDDHHMMSS for the rest.
type Migration struct {
	Version int64
	Name    string
	SQL     string
}

// File is the migration's file name.
func (m Migration) File() string {
	if m.Version <= lastNumbered {
		return fmt.Sprintf("%04d_%s.sql", m.Version, m.Name)
	}
	return fmt.Sprintf("%d_%s.sql", m.Version, m.Name)
}

// lastNumbered is the last migration named by a sequence number; later ones
// are named by time.
const lastNumbered = 8

var reMigrationFile = regexp.MustCompile(`^(\d{4}|\d{14})_([a-z0-9_]+)\.sql$`)

// Migrations returns every migration in order of ID.
func Migrations() ([]Migration, error) {
	return parseMigrations(migrationFiles, "migrations")
}

func parseMigrations(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []Migration
	seen := map[int64]string{}
	for _, e := range entries {
		m := reMigrationFile.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migrations/%s: name must be YYYYMMDDHHMMSS_lower_snake_case.sql (the UTC time, e.g. %s_add_things.sql)", e.Name(), time.Now().UTC().Format("20060102150405"))
		}
		v, _ := strconv.ParseInt(m[1], 10, 64)
		if len(m[1]) == 4 && (v < 1 || v > lastNumbered) {
			return nil, fmt.Errorf("migrations/%s: numbered migrations end at %04d; name new ones by time, e.g. %s_%s.sql", e.Name(), lastNumbered, time.Now().UTC().Format("20060102150405"), m[2])
		}
		if len(m[1]) == 14 {
			if _, err := time.Parse("20060102150405", m[1]); err != nil {
				return nil, fmt.Errorf("migrations/%s: %s is not a YYYYMMDDHHMMSS time", e.Name(), m[1])
			}
		}
		if other, ok := seen[v]; ok {
			return nil, fmt.Errorf("migrations/%s and %s have the same ID", e.Name(), other)
		}
		seen[v] = e.Name()
		body, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{Version: v, Name: m[2], SQL: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i := range min(len(out), lastNumbered) {
		if out[i].Version != int64(i+1) {
			return nil, fmt.Errorf("migrations: %04d is missing", i+1)
		}
	}
	return out, nil
}

// Version reports the newest migration the database has had (its ID): 0 for
// an empty database, and also 0 for a database made before migrations
// existed.
func (s *Store) Version() (int64, error) {
	return schemaVersion(s.DB)
}

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

func schemaVersion(q querier) (int64, error) {
	has, err := tableExists(q, "schema_migrations")
	if err != nil || !has {
		return 0, err
	}
	var v sql.NullInt64
	if err := q.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, err
	}
	return v.Int64, nil
}

// applied returns the IDs of the migrations the database has had.
func applied(q querier) (map[int64]bool, error) {
	has, err := tableExists(q, "schema_migrations")
	if err != nil || !has {
		return nil, err
	}
	rows, err := q.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}

// pendingFrom returns the migrations of all that are not in done, in order.
// It fails when done holds an ID that all does not: the database was
// migrated by a newer vaultdrive.
func pendingFrom(all []Migration, done map[int64]bool) ([]Migration, error) {
	known := map[int64]bool{}
	var out []Migration
	for _, m := range all {
		known[m.Version] = true
		if !done[m.Version] {
			out = append(out, m)
		}
	}
	for v := range done {
		if !known[v] {
			return nil, fmt.Errorf("the database has schema migration %d, which this vaultdrive does not know; run a newer vaultdrive or restore a backup made by this version", v)
		}
	}
	return out, nil
}

func tableExists(q querier, name string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=current_schema() AND table_name=?`, name).Scan(&n)
	return n > 0, err
}

// Pending returns the migrations the database has not had yet.
func (s *Store) Pending() ([]Migration, error) {
	all, err := Migrations()
	if err != nil {
		return nil, err
	}
	done, err := applied(s.DB)
	if err != nil {
		return nil, err
	}
	return pendingFrom(all, done)
}

const migrationsTable = `CREATE TABLE IF NOT EXISTS schema_migrations(
  version INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  applied INTEGER NOT NULL
);`

func (s *Store) migrate() error {
	pending, err := s.Pending()
	if err != nil {
		return err
	}
	for _, m := range pending {
		if err := s.apply(m); err != nil {
			return fmt.Errorf("schema migration %s: %w", m.File(), err)
		}
	}
	return nil
}

// apply runs one migration and records it, in one transaction. Another
// process may have applied it meanwhile (two commands started together), so
// it checks again inside the transaction, under a lock.
func (s *Store) apply(m Migration) error {
	return s.TxContext(System(context.Background(), "schema migration"), func(tx *sql.Tx) error {
		run := func(sql string) error {
			_, err := tx.Exec(pgSchema(sql))
			return err
		}
		if err := run(migrationsTable); err != nil {
			return err
		}
		// Nodes starting together take turns; the others find it applied.
		if err := Lock(tx, "schema_migrations"); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=?`, m.Version).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		if err := run(m.SQL); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO schema_migrations(version, name, applied) VALUES(?,?,?)`, m.Version, m.Name, Now())
		return err
	})
}
