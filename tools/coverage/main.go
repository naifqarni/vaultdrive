// Command coverage compares the endpoint inventory with the routes the server
// implements and the routes the contract tests exercised, then rewrites
// docs/inventory/coverage.md and the coverage block in README.md.
//
// Run from the repository root:
//
//	VAULTDRIVE_RECORD_ROUTES=$PWD/docs/inventory/tested.txt go test ./internal/server/
//	go run ./tools/coverage
package main

import (
	"database/sql"
	"errors"
	"net/url"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

var param = regexp.MustCompile(`\{[^}]*\}`)

// key normalises a route so that parameter names do not matter.
func key(route string) string { return param.ReplaceAllString(strings.TrimSpace(route), "{}") }

// covers reports whether a server pattern (normalised by key) serves a route
// that a client calls with a literal segment, such as status/{} for
// status/apple.
func covers(pattern, route string) bool {
	ps, rs := strings.Split(pattern, "/"), strings.Split(route, "/")
	if len(ps) != len(rs) {
		return false
	}
	for i := range ps {
		if ps[i] != rs[i] && ps[i] != "{}" {
			return false
		}
	}
	return true
}

// lookup finds a route in a set of patterns, exactly or through covers.
func lookup(set map[string]bool, k string) bool {
	if set[k] {
		return true
	}
	for p := range set {
		if covers(p, k) {
			return true
		}
	}
	return false
}

func readLines(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}

// area groups a route for the summary table.
func area(route string) string {
	p := strings.SplitN(route, " ", 2)[1]
	seg := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if seg[0] == "calendar" {
		return "Calendar"
	}
	if seg[0] == "docs" || seg[0] == "websockets" {
		return "Docs (documents, comments, real-time)"
	}
	if (seg[0] == "core" && len(seg) > 2 && (seg[2] == "organizations" || seg[2] == "members" || p == "/core/v4/users/invitations" || strings.HasPrefix(p, "/core/v4/users/invitations/"))) ||
		seg[0] == "members" || seg[0] == "domains" || seg[0] == "permissions" {
		return "Organizations and multi-user"
	}
	if seg[0] != "drive" {
		if seg[0] == "core" || seg[0] == "auth" || seg[0] == "account" || seg[0] == "users" || seg[0] == "keys" || seg[0] == "addresses" || seg[0] == "settings" {
			return "Account (login, keys, sessions)"
		}
		return "Other services (payments, feature flags, telemetry, ...)"
	}
	has := func(s string) bool { return strings.Contains(p, s) }
	switch {
	case has("/photos") || has("/albums"):
		return "Photos and albums"
	case has("/unauth/") || has("/urls"):
		return "Public links"
	case has("invitations") || has("/members") || has("sharedwithme") || has("shared-bookmarks") || has("/bookmark") ||
		has("sharedbyme") || has("user-link-access") || has("editors-can-share") || has("/security"):
		return "Sharing with people"
	case has("/devices"):
		return "Computers (sync devices)"
	case has("/events"):
		return "Events"
	case has("/trash") || has("delete_multiple") || has("remove-mine"):
		return "Trash and delete"
	case has("/revisions") || has("/files") || has("/blocks") || has("/thumbnails") || has("/documents"):
		return "Files, revisions and blocks"
	case has("/search"):
		return "Search"
	case has("/links") || has("/folders"):
		return "Folders and links"
	case has("/shares") || has("/volumes"):
		return "Volumes and shares"
	}
	return "Other"
}

func openStore() (*store.Store, func()) {
	dsn := os.Getenv("VAULTDRIVE_TEST_POSTGRES")
	if dsn == "" {
		check(errors.New("VAULTDRIVE_TEST_POSTGRES is not set"))
	}
	admin, err := sql.Open("pgx", dsn)
	check(err)
	schema := fmt.Sprintf("coverage_%d", time.Now().UnixNano())
	_, err = admin.Exec(`CREATE SCHEMA ` + schema)
	check(err)
	u, err := url.Parse(dsn)
	check(err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	st, err := store.OpenPostgres(u.String())
	check(err)
	return st, func() {
		admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		admin.Close()
	}
}

func main() {
	dir, err := os.MkdirTemp("", "coverage")
	check(err)
	defer os.RemoveAll(dir)
	// Listing the routes needs a server, and a server a database: a schema
	// of its own on the test Postgres, dropped at the end.
	st, drop := openStore()
	defer drop()
	srv, err := server.New(server.Config{DataDir: dir}, st)
	check(err)
	implemented := map[string]bool{}
	for _, r := range srv.Routes() {
		implemented[key(r)] = true
	}
	adminRoutes, err := srv.AdminRoutes()
	check(err)
	st.Close()
	tested := map[string]bool{}
	for _, r := range readLines("docs/inventory/tested.txt") {
		tested[key(r)] = true
	}
	// Routes the server refuses on purpose (docs/inventory/refused.txt).
	refused := map[string]bool{}
	for _, r := range readLines("docs/inventory/refused.txt") {
		refused[key(r)] = true
	}

	// Every docs/inventory/<client>-api.txt is one client's route list.
	// The SDK's own files are grouped as one client.
	clientOf := func(file string) string {
		switch base := strings.TrimSuffix(filepath.Base(file), "-api.txt"); base {
		case "drive", "account":
			return "SDK and CLI"
		case "web-drive", "web-account", "web-shared", "web-organizations", "web-account-shared":
			return "Web"
		case "web-calendar", "web-calendar-shared":
			return "Calendar web"
		default:
			return strings.ToUpper(base[:1]) + base[1:]
		}
	}
	files, err := filepath.Glob("docs/inventory/*-api.txt")
	check(err)
	sort.Strings(files)

	type row struct {
		route      string
		clients    map[string]bool
		impl, test bool
		refused    bool
	}
	byKey := map[string]*row{}
	var rows []*row
	var clients []string
	seenClient := map[string]bool{}
	for _, f := range files {
		cl := clientOf(f)
		if !seenClient[cl] {
			seenClient[cl] = true
			clients = append(clients, cl)
		}
		for _, r := range readLines(f) {
			k := key(r)
			if byKey[k] == nil {
				byKey[k] = &row{route: r, clients: map[string]bool{}, impl: lookup(implemented, k), test: lookup(tested, k), refused: refused[k]}
				rows = append(rows, byKey[k])
			}
			byKey[k].clients[cl] = true
		}
	}
	sort.SliceStable(clients, func(i, j int) bool {
		// The SDK first, then alphabetical.
		if (clients[i] == "SDK and CLI") != (clients[j] == "SDK and CLI") {
			return clients[i] == "SDK and CLI"
		}
		return clients[i] < clients[j]
	})

	type count struct{ total, impl, test, refused int }
	add := func(c *count, r *row) {
		c.total++
		if r.impl {
			c.impl++
		}
		if r.test {
			c.test++
		}
		if r.refused {
			c.refused++
		}
	}
	pct := func(n, d int) string {
		if d == 0 {
			return "0%"
		}
		return fmt.Sprintf("%d%%", n*100/d)
	}
	line := func(b *strings.Builder, name string, c count) {
		fmt.Fprintf(b, "| %s | %d | %d (%s) | %d (%s) | %d |\n", name, c.total, c.impl, pct(c.impl, c.total), c.test, pct(c.test, c.total), c.refused)
	}

	var sum strings.Builder
	sum.WriteString("**By client**\n\n| Client | Routes it calls | Implemented | Contract-tested | Refused on purpose |\n|---|---:|---:|---:|---:|\n")
	var all count
	for _, r := range rows {
		add(&all, r)
	}
	for _, cl := range clients {
		var c count
		for _, r := range rows {
			if r.clients[cl] {
				add(&c, r)
			}
		}
		line(&sum, cl, c)
	}
	line(&sum, "**All clients (distinct routes)**", all)

	areas := map[string]*count{}
	for _, r := range rows {
		a := area(r.route)
		if areas[a] == nil {
			areas[a] = &count{}
		}
		add(areas[a], r)
	}
	names := make([]string, 0, len(areas))
	for n := range areas {
		names = append(names, n)
	}
	sort.Strings(names)
	sum.WriteString("\n**By feature area (all clients)**\n\n| Area | Routes | Implemented | Contract-tested | Refused on purpose |\n|---|---:|---:|---:|---:|\n")
	for _, n := range names {
		line(&sum, n, *areas[n])
	}

	// Routes the server implements that no client inventory lists: our own
	// extensions on the client API (activity, favorites, SCIM, ...)
	// and the operator console's API on the admin port. Every one needs a
	// contract test too.
	inInventory := map[string]bool{}
	for k := range byKey {
		inInventory[k] = true
	}
	type extra struct {
		route         string
		test, refused bool
	}
	var extensions, console []extra
	seen := map[string]bool{}
	for _, r := range srv.Routes() {
		k := key(r)
		if seen[k] || lookup(inInventory, k) {
			continue
		}
		seen[k] = true
		extensions = append(extensions, extra{r, tested[k], refused[k]})
	}
	for _, r := range adminRoutes {
		k := key(r)
		if seen[k] {
			continue
		}
		seen[k] = true
		console = append(console, extra{strings.TrimPrefix(r, server.AdminRoutePrefix), tested[k], refused[k]})
	}
	for _, l := range [][]extra{extensions, console} {
		sort.Slice(l, func(i, j int) bool {
			return strings.SplitN(l[i].route, " ", 2)[1]+l[i].route < strings.SplitN(l[j].route, " ", 2)[1]+l[j].route
		})
	}
	countTested := func(l []extra) (n, ref int) {
		for _, e := range l {
			if e.test {
				n++
			}
			if e.refused {
				ref++
			}
		}
		return n, ref
	}
	sum.WriteString("\n**Server routes no client inventory lists**\n\n| Kind | Routes | Contract-tested | Refused on purpose |\n|---|---:|---:|---:|\n")
	for _, part := range []struct {
		name string
		list []extra
	}{{"Extensions on the client API (activity, favorites, SCIM, SSO, ...)", extensions}, {"Operator console API (admin port)", console}} {
		n, ref := countTested(part.list)
		fmt.Fprintf(&sum, "| %s | %d | %d (%s) | %d |\n", part.name, len(part.list), n, pct(n, len(part.list)), ref)
	}

	var doc strings.Builder
	doc.WriteString("# Endpoint coverage\n\nGenerated by `make coverage`. Do not edit by hand.\n\n")
	doc.WriteString("Each client's route list is a `docs/inventory/<client>-api.txt` file. Routes are compared with parameter names ignored. ")
	doc.WriteString("\"Implemented\" means the server registers the route. \"Contract-tested\" means a test in this repository got a successful answer from it. Neither means a real client has been run against it yet. \"Refused on purpose\" counts routes the server answers with a deliberate error that clients handle, such as payments and organization keys (listed with reasons in `docs/inventory/refused.txt`). These can never be contract-tested, so an implemented route that is neither tested nor refused is the real remaining work. The last sections list the routes no client inventory has: vaultdrive's own extensions on the client API, and the operator console's API on the admin port.\n\n")
	doc.WriteString(sum.String())
	doc.WriteString("\n## All routes\n\n| Route | Area | Used by | Implemented | Contract-tested | Refused on purpose |\n|---|---|---|:-:|:-:|:-:|\n")
	mark := func(b bool) string {
		if b {
			return "yes"
		}
		return "–"
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if area(rows[i].route) != area(rows[j].route) {
			return area(rows[i].route) < area(rows[j].route)
		}
		return strings.SplitN(rows[i].route, " ", 2)[1] < strings.SplitN(rows[j].route, " ", 2)[1]
	})
	for _, r := range rows {
		var used []string
		for _, cl := range clients {
			if r.clients[cl] {
				used = append(used, cl)
			}
		}
		fmt.Fprintf(&doc, "| `%s` | %s | %s | %s | %s | %s |\n", r.route, area(r.route), strings.Join(used, ", "), mark(r.impl), mark(r.test), mark(r.refused))
	}
	for _, part := range []struct {
		title string
		list  []extra
	}{{"Extensions on the client API", extensions}, {"Operator console API (admin port)", console}} {
		fmt.Fprintf(&doc, "\n## %s\n\nRoutes the server implements that no client inventory lists.\n\n| Route | Contract-tested | Refused on purpose |\n|---|:-:|:-:|\n", part.title)
		for _, e := range part.list {
			fmt.Fprintf(&doc, "| `%s` | %s | %s |\n", e.route, mark(e.test), mark(e.refused))
		}
	}
	check(os.WriteFile(filepath.Join("docs", "inventory", "coverage.md"), []byte(doc.String()), 0o644))

	const begin, end = "<!-- coverage:begin -->", "<!-- coverage:end -->"
	readme, err := os.ReadFile("README.md")
	check(err)
	s := string(readme)
	i, j := strings.Index(s, begin), strings.Index(s, end)
	if i < 0 || j < i {
		check(fmt.Errorf("README.md has no coverage markers"))
	}
	s = s[:i+len(begin)] + "\n" + sum.String() + s[j:]
	check(os.WriteFile("README.md", []byte(s), 0o644))
	fmt.Print(sum.String())
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
