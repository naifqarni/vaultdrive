package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// Postgres support.
//
// The handlers write SQL in the SQLite dialect against Store.DB. Instead of
// a second copy of every query, a Postgres Store hands out a *sql.DB whose
// driver translates each statement on the way through (see pgQuery). The
// schema migrations are plain Postgres SQL and run as they are. The
// translation is small because the code keeps to SQL that both databases share; the parts
// it covers are listed on each function.
//
// Store.Tx runs transactions at READ COMMITTED, each first taking the locks
// named in its context, and retries those Postgres aborts with a deadlock
// or serialization error (see TxContext). Differences that remain: case-insensitive
// columns compare with a Unicode collation where SQLite's NOCASE folds only
// ASCII.

// OpenPostgres opens the Postgres database at dsn (a postgres:// URL or a
// "key=value" string) and brings its schema up to date by running the
// migrations (see migrate.go).
func OpenPostgres(dsn string) (*Store, error) {
	s, err := OpenPostgresReadOnly(dsn)
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.Exec(pgLockFunc); err != nil {
		s.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	if err := s.migrate(); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.enableRLS(context.Background()); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// pgLockFunc defines vd_lock(key): a lock on key held until the transaction
// ends (see Lock).
const pgLockFunc = `CREATE OR REPLACE FUNCTION vd_lock(k text) RETURNS bigint LANGUAGE sql AS $$
  SELECT pg_advisory_xact_lock(hashtextextended(k, 0));
  SELECT 0::bigint;
$$`

// retryable reports a serialization failure or deadlock: the transaction
// was aborted only because of another one, and may run again.
func retryable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40001" || pe.Code == "40P01")
}

// OpenPostgresReadOnly opens the Postgres database at dsn without changing
// its schema. For inspecting the schema version.
func OpenPostgresReadOnly(dsn string) (*Store, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	rls := &rlsConfig{}
	db := sql.OpenDB(&guardConnector{inner: &pgConnector{inner: stdlib.GetConnector(*cfg)}, pg: rls})
	db.SetMaxOpenConns(16)
	// Keep every connection open between queries. database/sql keeps only two
	// idle by default, so under load nearly every query closed a connection
	// and opened a new one (on Postgres a new backend process, a TLS and
	// authentication handshake, and an empty statement cache), which capped
	// throughput (docs/performance.md, "What the load test
	// found and fixed").
	db.SetMaxIdleConns(16)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	return &Store{DB: db, Dialect: "postgres", rls: rls, listenCfg: cfg}, nil
}

var (
	reNotLike = regexp.MustCompile(`(?i)\bNOT\s+LIKE\b`)
	reLike    = regexp.MustCompile(`(?i)(^|[^I])\bLIKE\b`)
	reMinMax  = regexp.MustCompile(`(?i)\b(MAX|MIN)\s*\(`)
	reOrIgn   = regexp.MustCompile(`(?i)^(\s*INSERT)\s+OR\s+IGNORE\b`)
	reOrRepl  = regexp.MustCompile(`(?i)^\s*INSERT\s+OR\s+REPLACE\b`)
	reReplace = regexp.MustCompile(`(?is)^\s*INSERT\s+OR\s+REPLACE\s+INTO\s+(\w+)\s*\(([^)]*)\)(.*?);?\s*$`)
	reTable   = regexp.MustCompile(`(?is)CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(\w+)\s*\((.*?)\n\);`)
	reColPK   = regexp.MustCompile(`(?im)^\s*(\w+)\s+[^,\n]*\bPRIMARY\s+KEY\b`)
	reTablePK = regexp.MustCompile(`(?i)\bPRIMARY\s+KEY\s*\(([^)]*)\)`)
)

// pgCache keeps translations: 4 MiB of statement text, about the 900
// statements a full test run sends several times over (see stmtcache.go).
var pgCache = newStmtCache(4<<20, func(v string) int { return len(v) })

// pgQuery translates one statement:
//   - ? and ?NNN placeholders become $1, $2, ... (outside quotes and comments);
//   - INSERT OR IGNORE becomes INSERT ... ON CONFLICT DO NOTHING;
//   - INSERT OR REPLACE INTO t(cols) becomes an upsert on t's primary key
//     (other unique constraints still fail instead of replacing rows);
//   - the scalar MAX(a, b) and MIN(a, b) become GREATEST and LEAST;
//   - x LIKE y becomes x COLLATE "C" ILIKE y: SQLite's LIKE ignores case,
//     and Postgres refuses LIKE on the case-insensitive collation.
//
// ON CONFLICT ... DO UPDATE with excluded.col, COALESCE, || and the
// rest are the same in both dialects.
func pgQuery(q string) string { return pgCache.get(q, translate) }

func translate(q string) string {
	out := placeholders(q)
	out = scalarMinMax(out)
	out = reNotLike.ReplaceAllString(out, `COLLATE "C" NOT ILIKE`)
	out = reLike.ReplaceAllString(out, `${1}COLLATE "C" ILIKE`)
	if reOrIgn.MatchString(out) {
		out = reOrIgn.ReplaceAllString(out, "$1")
		out = strings.TrimRight(strings.TrimSpace(out), ";") + " ON CONFLICT DO NOTHING"
	}
	if reOrRepl.MatchString(out) {
		out = orReplace(out)
	}
	return out
}

var (
	pkOnce sync.Once
	pkCols map[string][]string // table -> primary key columns, from the migrations
)

func primaryKeys() map[string][]string {
	pkOnce.Do(func() {
		pkCols = map[string][]string{}
		all, _ := Migrations()
		var schema strings.Builder
		for _, m := range all {
			schema.WriteString(m.SQL + "\n")
		}
		for _, m := range reTable.FindAllStringSubmatch(schema.String(), -1) {
			if t := reTablePK.FindStringSubmatch(m[2]); t != nil {
				pkCols[m[1]] = splitCols(t[1])
			} else if c := reColPK.FindStringSubmatch(m[2]); c != nil {
				pkCols[m[1]] = []string{c[1]}
			}
		}
	})
	return pkCols
}

func splitCols(s string) []string {
	var out []string
	for _, c := range strings.Split(s, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// orReplace turns INSERT OR REPLACE into an upsert on the table's primary
// key. A statement it cannot read fails with an explanation instead of
// running something different.
func orReplace(q string) string {
	m := reReplace.FindStringSubmatch(q)
	if m == nil {
		return "SELECT 'INSERT OR REPLACE needs a column list on Postgres'::int"
	}
	pk := primaryKeys()[m[1]]
	if pk == nil {
		return "SELECT 'INSERT OR REPLACE into a table without a primary key is not supported on Postgres'::int"
	}
	isPK := map[string]bool{}
	for _, c := range pk {
		isPK[c] = true
	}
	var set []string
	for _, c := range splitCols(m[2]) {
		if !isPK[c] {
			set = append(set, c+"=excluded."+c)
		}
	}
	action := "DO NOTHING"
	if len(set) > 0 {
		action = "DO UPDATE SET " + strings.Join(set, ", ")
	}
	return "INSERT INTO " + m[1] + "(" + m[2] + ")" + strings.TrimRight(m[3], " \t\n") +
		" ON CONFLICT(" + strings.Join(pk, ", ") + ") " + action
}

func placeholders(q string) string {
	if !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	n := 0
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(q) && q[j] != c {
				j++
			}
			b.WriteString(q[i:min(j+1, len(q))])
			i = j
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			j := strings.IndexByte(q[i:], '\n')
			if j < 0 {
				j = len(q) - i
			}
			b.WriteString(q[i : i+j])
			i += j - 1
		case c == '?':
			// ?NNN names a parameter by number; a bare ? takes the
			// next number after the largest one used so far, as in SQLite.
			j := i + 1
			for j < len(q) && q[j] >= '0' && q[j] <= '9' {
				j++
			}
			if j > i+1 {
				k, _ := strconv.Atoi(q[i+1 : j])
				n = max(n, k)
				b.WriteString("$" + q[i+1:j])
				i = j - 1
				continue
			}
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// pgArg turns Go values SQLite stores loosely into what Postgres expects:
// booleans go into integer columns as 0 and 1.
func pgArg(v any) any {
	switch x := v.(type) {
	case bool:
		if x {
			return int64(1)
		}
		return int64(0)
	}
	return v
}

// scalarMinMax renames MAX and MIN calls with more than one argument (the
// scalar functions of SQLite) to GREATEST and LEAST. The aggregates take one
// argument and are left alone.
func scalarMinMax(q string) string {
	locs := reMinMax.FindAllStringIndex(q, -1)
	if locs == nil {
		return q
	}
	var b strings.Builder
	last := 0
	for _, loc := range locs {
		name := strings.ToUpper(q[loc[0] : loc[0]+3])
		if (loc[0] > 0 && isWord(q[loc[0]-1])) || !topLevelComma(q[loc[1]:]) {
			continue
		}
		b.WriteString(q[last:loc[0]])
		if name == "MAX" {
			b.WriteString("GREATEST")
		} else {
			b.WriteString("LEAST")
		}
		last = loc[0] + 3
	}
	b.WriteString(q[last:])
	return b.String()
}

func isWord(c byte) bool {
	return c == '_' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// topLevelComma reports whether the argument list that s starts (just after
// its opening parenthesis) has a comma outside nested parentheses and quotes.
func topLevelComma(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'', '"':
			j := strings.IndexByte(s[i+1:], c)
			if j < 0 {
				return false
			}
			i += j + 1
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return false
			}
			depth--
		case ',':
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

type pgConnector struct{ inner driver.Connector }

func (c *pgConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &pgConn{conn.(*stdlib.Conn)}, nil
}

func (c *pgConnector) Driver() driver.Driver { return c.inner.Driver() }

// pgConn is a pgx connection that translates statements and arguments.
type pgConn struct{ *stdlib.Conn }

func (c *pgConn) Prepare(q string) (driver.Stmt, error) { return c.Conn.Prepare(pgQuery(q)) }

func (c *pgConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	return c.Conn.PrepareContext(ctx, pgQuery(q))
}

func (c *pgConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.ExecContext(ctx, pgQuery(q), args)
}

func (c *pgConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.Conn.QueryContext(ctx, pgQuery(q), args)
	if err != nil {
		return nil, err
	}
	return pgRows{rows}, nil
}

// pgRows returns booleans as 0 and 1, as SQLite does: a comparison in a
// select list (SELECT a=b) is boolean on Postgres, and the handlers scan
// such columns into integers. Scanning 0 and 1 into a Go bool still works.
type pgRows struct{ driver.Rows }

func (r pgRows) Next(dest []driver.Value) error {
	if err := r.Rows.Next(dest); err != nil {
		return err
	}
	for i, v := range dest {
		if b, ok := v.(bool); ok {
			dest[i] = pgArg(b)
		}
	}
	return nil
}

func (c *pgConn) CheckNamedValue(nv *driver.NamedValue) error {
	nv.Value = pgArg(nv.Value)
	return c.Conn.CheckNamedValue(nv)
}
