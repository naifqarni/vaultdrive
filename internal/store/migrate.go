package store

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Versioned schema migrations.
//
// The schema is the sum of the files in migrations/, applied in order of
// their number: 0001_baseline.sql, 0002_<name>.sql, and so on. Each one runs
// once, in a transaction that also records it in schema_migrations, so a
// failed migration leaves the database at the previous version.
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

// Migration is one numbered schema change.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

var reMigrationFile = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// Migrations returns every migration in order. It fails when two files share
// a number or the numbers have a gap, which happens when two branches each
// add "the next" migration; renumber the later one.
func Migrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		m := reMigrationFile.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migrations/%s: name must be NNNN_lower_snake_case.sql", e.Name())
		}
		v, _ := strconv.Atoi(m[1])
		body, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{Version: v, Name: m[2], SQL: string(body)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	for i, m := range out {
		if m.Version != i+1 {
			return nil, fmt.Errorf("migrations: expected version %d, found %04d_%s.sql (numbers must be unique and without gaps)", i+1, m.Version, m.Name)
		}
	}
	return out, nil
}

// Version reports the schema version the database is at: 0 for an empty
// database, and also 0 for a database made before migrations existed.
func (s *Store) Version() (int, error) {
	return schemaVersion(s.DB, s.Dialect)
}

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func schemaVersion(q querier, dialect string) (int, error) {
	has, err := tableExists(q, dialect, "schema_migrations")
	if err != nil || !has {
		return 0, err
	}
	var v sql.NullInt64
	if err := q.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, err
	}
	return int(v.Int64), nil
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
	v, err := s.Version()
	if err != nil {
		return nil, err
	}
	if v > len(all) {
		return nil, fmt.Errorf("the database is at schema version %d, but this vaultdrive only knows versions up to %d; run a newer vaultdrive or restore a backup made by this version", v, len(all))
	}
	return all[v:], nil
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
			return fmt.Errorf("schema migration %04d_%s: %w", m.Version, m.Name, err)
		}
	}
	return nil
}

// apply runs one migration and records it, in one transaction. Another
// process may have applied it meanwhile (two commands started together); the
// version is checked again under the write lock.
func (s *Store) apply(m Migration) error {
	return s.Tx(func(tx *sql.Tx) error {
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
		v, err := schemaVersion(tx, s.Dialect)
		if err != nil {
			return err
		}
		if v >= m.Version {
			return nil
		}
		if v != m.Version-1 {
			return fmt.Errorf("database is at version %d, cannot apply %d", v, m.Version)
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
		_, err = tx.Exec(`INSERT INTO schema_migrations(version, name, applied) VALUES(?,?,?)`, m.Version, m.Name, Now())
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
