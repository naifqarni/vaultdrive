package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The SQLite dialect is on its way out (pgQuery in postgres.go still
// translates it). New SQL is written for Postgres: ON CONFLICT instead of
// INSERT OR IGNORE / OR REPLACE, GREATEST and LEAST instead of the
// two-argument MAX and MIN, and ILIKE (with COLLATE "C" on a
// case-insensitive column) instead of LIKE. ? placeholders are still
// accepted everywhere until the last step.
//
// sqliteOnly lists, per file (tests included), how many statements still use each of those.
// The counts may only go down: a file not listed, or a count that grows,
// fails. When a count goes down the test says so, and the entry can be
// lowered (or left for whoever removes the translation).
var sqliteOnly = map[string]map[string]int{
	"internal/server/org_admin.go": {"like": 3, "or-ignore": 1},
	"internal/server/photos.go":    {"or-ignore": 3},
}

var (
	reSQLOrIgnore  = regexp.MustCompile(`(?i)\bINSERT\s+OR\s+IGNORE\b`)
	reSQLOrReplace = regexp.MustCompile(`(?i)\bINSERT\s+OR\s+REPLACE\b`)
	reSQLLike      = regexp.MustCompile(`(^|[^I])\bLIKE\b`) // SQL here is upper case; "like Gecko" is not SQL
	reMinMax       = regexp.MustCompile(`(?i)\b(MAX|MIN)\s*\(`)
	reSQLWord      = regexp.MustCompile(`(?i)\b(SELECT|INSERT|UPDATE|DELETE|WHERE|FROM|SET|VALUES)\b`)
)

// sqliteFeatures returns the SQLite-only constructs in one string literal
// that looks like SQL.
func sqliteFeatures(s string) []string {
	if !reSQLWord.MatchString(s) && !strings.Contains(s, "LIKE") {
		return nil
	}
	var out []string
	if reSQLOrIgnore.MatchString(s) {
		out = append(out, "or-ignore")
	}
	if reSQLOrReplace.MatchString(s) {
		out = append(out, "or-replace")
	}
	if scalarMinMax(s) != s {
		out = append(out, "scalar-min-max")
	}
	if reSQLLike.MatchString(s) {
		out = append(out, "like")
	}
	return out
}

func TestSQLiteDialectRatchet(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]int{}
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			switch rel {
			case "internal/store/postgres.go", "internal/store/postgres_test.go", "internal/store/sqlcheck_test.go":
				return nil // the translator, its tests and this check
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				for _, k := range sqliteFeatures(s) {
					if got[rel] == nil {
						got[rel] = map[string]int{}
					}
					got[rel][k]++
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	files := make([]string, 0, len(got)+len(sqliteOnly))
	for f := range got {
		files = append(files, f)
	}
	for f := range sqliteOnly {
		if got[f] == nil {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	for _, f := range files {
		for _, k := range []string{"or-ignore", "or-replace", "scalar-min-max", "like"} {
			have, allowed := got[f][k], sqliteOnly[f][k]
			switch {
			case have > allowed:
				t.Errorf("%s: %d statements use SQLite's %s, at most %d allowed: write it for Postgres (see sqliteOnly)", f, have, k, allowed)
			case have < allowed:
				t.Logf("%s: %s down to %d from %d; sqliteOnly can be lowered", f, k, have, allowed)
			}
		}
	}
}

func TestSQLiteFeatures(t *testing.T) {
	for s, want := range map[string]string{
		`INSERT OR IGNORE INTO t(a) VALUES(?)`:                      "or-ignore",
		`insert or replace into t(a) values(?)`:                     "or-replace",
		`UPDATE t SET a=MAX(a, excluded.a)`:                         "scalar-min-max",
		`SELECT MAX(a) FROM t`:                                      "",
		`SELECT id FROM t WHERE name LIKE ?`:                        "like",
		`SELECT id FROM t WHERE name ILIKE ?`:                       "",
		`INSERT INTO t(a) VALUES($1) ON CONFLICT DO NOTHING`:        "",
		`UPDATE t SET a=GREATEST(a, excluded.a) WHERE b NOT LIKE ?`: "like",
		`the user is LIKEly to see this`:                            "",
	} {
		if got := strings.Join(sqliteFeatures(s), ","); got != want {
			t.Errorf("sqliteFeatures(%q) = %q, want %q", s, got, want)
		}
	}
}

// scalarMinMax renames MAX and MIN calls (as the translator once did) with more than one argument (the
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
