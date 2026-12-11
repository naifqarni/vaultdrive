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
	"strings"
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
// Databases made before migrations existed have the baseline's tables but no
// schema_migrations table. They are adopted: the baseline runs (its
// statements are all IF NOT EXISTS, so it only adds what is missing), then
// columns that later versions added to existing tables are added with
// ALTER TABLE, and the database is recorded as being at version 1.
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
	return schemaVersion(s.DB, s.Dialect)
}

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

func schemaVersion(q querier, dialect string) (int64, error) {
	has, err := tableExists(q, dialect, "schema_migrations")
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
func applied(q querier, dialect string) (map[int64]bool, error) {
	has, err := tableExists(q, dialect, "schema_migrations")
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

// tableQuery counts tables, of one name when it is given one argument.
func tableQuery(dialect string, named bool) string {
	q := `SELECT COUNT(*) FROM sqlite_master WHERE type='table'`
	if dialect == "postgres" {
		q = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=current_schema()`
		if named {
			q += ` AND table_name=?`
		}
	} else if named {
		q += ` AND name=?`
	}
	return q
}

func tableExists(q querier, dialect, name string) (bool, error) {
	var n int
	err := q.QueryRow(tableQuery(dialect, true), name).Scan(&n)
	return n > 0, err
}

// HasData reports whether the database holds anything worth backing up: any
// table at all, which is the case for every database a server has started
// on.
func (s *Store) HasData() (bool, error) {
	var n int
	err := s.DB.QueryRow(tableQuery(s.Dialect, false)).Scan(&n)
	return n > 0, err
}

// Pending returns the migrations the database has not had yet.
func (s *Store) Pending() ([]Migration, error) {
	all, err := Migrations()
	if err != nil {
		return nil, err
	}
	done, err := applied(s.DB, s.Dialect)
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

func (s *Store) migrate(opts Options) error {
	pending, err := s.Pending()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	if opts.BeforeMigrate != nil {
		has, err := s.HasData()
		if err != nil {
			return err
		}
		if has {
			if err := opts.BeforeMigrate(s, pending); err != nil {
				return err
			}
		}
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
// it checks again inside the transaction, under a lock on Postgres.
func (s *Store) apply(m Migration) error {
	return s.TxContext(System(context.Background(), "schema migration"), func(tx *sql.Tx) error {
		run := func(sql string) error {
			if s.Dialect == "postgres" {
				sql = pgSchema(sql)
			}
			_, err := tx.Exec(sql)
			return err
		}
		if err := run(migrationsTable); err != nil {
			return err
		}
		// Nodes starting together take turns; the others find it applied.
		if s.Dialect == "postgres" {
			if err := Lock(tx, "schema_migrations"); err != nil {
				return err
			}
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version=?`, m.Version).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		if m.Version == 1 && s.Dialect != "postgres" {
			// A database from before migrations: its tables may lack
			// columns added since they were created. (Postgres support
			// came after migrations, so there is nothing to adopt.)
			if err := adopt(tx, m.SQL); err != nil {
				return err
			}
		}
		if err := run(m.SQL); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO schema_migrations(version, name, applied) VALUES(?,?,?)`, m.Version, m.Name, Now())
		return err
	})
}

var (
	reCreateTable = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+(\w+)\s*\(`)
	reSQLComment  = regexp.MustCompile(`--[^\n]*`)
	reColumnDef   = regexp.MustCompile(`^(\w+)\s+(\w+)(.*)$`)
	reReferences  = regexp.MustCompile(`(?i)\s+REFERENCES\s+\w+\s*\([^)]*\)(\s+ON\s+DELETE\s+(CASCADE|SET\s+NULL))?`)
)

// adopt adds the columns of baseline tables that an existing table lacks.
// Tables created by early versions of the server kept their old columns,
// because the schema was applied with CREATE TABLE IF NOT EXISTS alone.
//
// SQLite's ADD COLUMN cannot add a NOT NULL column without a default, so
// such a column gets the zero value of its type as default: rows written by
// the old version never had a value for it. Foreign-key clauses are left
// off added columns. Indexes on new columns are
// created by the baseline itself, which runs after this.
func adopt(tx *sql.Tx, baseline string) error {
	baseline = reSQLComment.ReplaceAllString(baseline, "")
	for _, loc := range reCreateTable.FindAllStringSubmatchIndex(baseline, -1) {
		table := baseline[loc[2]:loc[3]]
		body := tableBody(baseline[loc[1]:])
		have, err := columns(tx, table)
		if err != nil {
			return err
		}
		if len(have) == 0 {
			continue // a new table; the baseline creates it
		}
		for _, line := range splitColumnDefs(body) {
			m := reColumnDef.FindStringSubmatch(line)
			if m == nil || isConstraint(m[1]) || have[strings.ToLower(m[1])] {
				continue
			}
			// SQLite refuses to add a REFERENCES column with a non-NULL
			// default; old rows could not satisfy the reference anyway.
			def := reReferences.ReplaceAllString(line, "")
			upper := strings.ToUpper(def)
			if strings.Contains(upper, "PRIMARY KEY") || strings.Contains(upper, " UNIQUE") {
				return fmt.Errorf("table %s: cannot add key column %s to an existing table", table, m[1])
			}
			if strings.Contains(upper, "NOT NULL") && !strings.Contains(upper, "DEFAULT") {
				def += " DEFAULT " + zeroValue(m[2])
			}
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table, def)); err != nil {
				return fmt.Errorf("table %s: add column %s: %w", table, m[1], err)
			}
		}
	}
	return nil
}

// tableBody returns s up to the parenthesis that closes the one just before
// it.
func tableBody(s string) string {
	depth := 1
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[:i]
			}
		}
	}
	return s
}

// splitColumnDefs splits a CREATE TABLE body at top-level commas.
func splitColumnDefs(body string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range body {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(body[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(body[start:]))
}

func isConstraint(word string) bool {
	switch strings.ToUpper(word) {
	case "PRIMARY", "UNIQUE", "FOREIGN", "CHECK", "CONSTRAINT":
		return true
	}
	return false
}

func zeroValue(typ string) string {
	switch strings.ToUpper(typ) {
	case "INTEGER":
		return "0"
	case "BLOB":
		return "x''"
	}
	return "''"
}

func columns(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[strings.ToLower(name)] = true
	}
	return out, rows.Err()
}
