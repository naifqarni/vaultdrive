package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Organization scope (docs/architecture.md, section 3a, items 2 and 3).
//
// Every statement that reads or writes an organization's drive data must
// run with a Scope, carried by the context of the call or of its
// transaction. The database driver checks this on every statement (see
// guard.go): a statement that names a scoped table without a scope fails
// with ErrNoScope before it reaches the database, so no code path can read another organization's rows by
// forgetting to say whose rows it means.
//
// A scope is one of two kinds:
//
//   - Tenants: the organizations a request may touch, which are the caller's
//     own and the ones that shared something with them. On Postgres the
//     driver hands these to row-level security (rls.go), which hides every
//     other organization's rows even from a query that forgot its filter.
//   - System: a named crossing, for work that is not done for one caller
//     (the operator's console, clean-up jobs, the outgoing mail queue,
//     finding the share behind a public link before its session exists).
//     Each is one call to System with a reason, so the crossings can be
//     listed and reviewed in one search.

// Scope says whose data a statement may touch.
type Scope struct {
	// tenants are the organizations visible to the statement, sorted.
	tenants []string
	// system names the reason for a scope that crosses organizations.
	system string
}

// TenantScope is the scope of a request made for tenant, which may also
// see the rows of the other tenants listed (organizations that shared
// something with the caller). Empty IDs are dropped.
func TenantScope(tenant string, others ...string) Scope {
	all := make([]string, 0, 1+len(others))
	for _, t := range append([]string{tenant}, others...) {
		if t != "" {
			all = append(all, t)
		}
	}
	slices.Sort(all)
	return Scope{tenants: slices.Compact(all)}
}

// SystemScope is the scope of work that crosses organizations on purpose.
// reason says why, in a few words; it shows in errors and in reviews.
func SystemScope(reason string) Scope {
	if reason == "" {
		reason = "unnamed"
	}
	return Scope{system: reason}
}

// IsZero reports a missing scope.
func (s Scope) IsZero() bool { return s.system == "" && len(s.tenants) == 0 }

// System reports whether s crosses organizations, and why.
func (s Scope) System() (string, bool) { return s.system, s.system != "" }

// Tenants are the organizations a tenant scope may see.
func (s Scope) Tenants() []string { return slices.Clone(s.tenants) }

func (s Scope) String() string {
	if s.system != "" {
		return "system(" + s.system + ")"
	}
	if len(s.tenants) == 0 {
		return "none"
	}
	return "tenants(" + strings.Join(s.tenants, ",") + ")"
}

type scopeKey struct{}

// WithScope returns ctx carrying scope. Statements and transactions run with
// the returned context are checked against it.
func WithScope(ctx context.Context, scope Scope) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope)
}

// System returns ctx carrying SystemScope(reason).
func System(ctx context.Context, reason string) context.Context {
	return WithScope(ctx, SystemScope(reason))
}

// ScopeOf returns the scope ctx carries, or the zero Scope.
func ScopeOf(ctx context.Context) Scope {
	if ctx == nil {
		return Scope{}
	}
	s, _ := ctx.Value(scopeKey{}).(Scope)
	return s
}

// ErrNoScope is returned for a statement on organization data that runs
// without a scope.
var ErrNoScope = errors.New("store: query on organization data without an organization scope")

// scopeError names the statement's scoped tables, so a failure points at
// the code that forgot its scope.
type scopeError struct{ tables []string }

func (e *scopeError) Error() string {
	return fmt.Sprintf("%v (tables %s)", ErrNoScope, strings.Join(e.tables, ", "))
}

func (e *scopeError) Unwrap() error { return ErrNoScope }

// ScopedTables are the tables that hold an organization's drive data: each
// row belongs to one volume, and each volume to one organization. A
// statement that names any of them needs a scope. On Postgres each has a
// row-level security policy (rls.go): volumes compare their own tenant_id,
// the rest are visible when their volume or share is.
//
// TestScopedTablesCoverVolumeData fails when a migration adds a table with
// a volume_id, share_id or link_id column that is not listed here.
var ScopedTables = map[string]scopePath{
	"volumes": {},

	"activity":             {via: "volume_id"},
	"albums":               {via: "volume_id"},
	"blocks":               {via: "volume_id"},
	"devices":              {via: "volume_id"},
	"doc_commits":          {via: "volume_id"},
	"doc_locks":            {via: "volume_id"},
	"doc_recents":          {via: "volume_id"},
	"doc_threads":          {via: "volume_id"},
	"doc_updates":          {via: "volume_id"},
	"events":               {via: "volume_id"},
	"favorites":            {via: "volume_id"},
	"links":                {via: "volume_id"},
	"office_log":           {via: "volume_id"},
	"office_members":       {via: "volume_id"},
	"office_rooms":         {via: "volume_id"},
	"photo_tag_migrations": {via: "volume_id"},
	"photo_volumes":        {via: "volume_id"},
	"photos":               {via: "volume_id"},
	"recently_accessed":    {via: "volume_id"},
	"revisions":            {via: "volume_id"},
	"search_extracts":      {via: "volume_id"},
	"search_issues":        {via: "volume_id"},
	"search_leases":        {via: "volume_id"},
	"shares":               {via: "volume_id"},
	"volume_usage":         {via: "volume_id"},

	"external_invitations": {via: "share_id"},
	"invitations":          {via: "share_id"},
	"members":              {via: "share_id"},
	"share_urls":           {via: "share_id"},

	"album_photos":   {via: "link_id"},
	"photo_tags":     {via: "link_id"},
	"public_created": {via: "link_id"},

	// Guarded without row-level security (see guardOnly): calendars and
	// contacts.
	"calendars":                    guardOnly,
	"calendar_event_attendees":     guardOnly,
	"calendar_event_personal":      guardOnly,
	"calendar_held_invites":        guardOnly,
	"calendar_events":              guardOnly,
	"calendar_holiday_offers":      guardOnly,
	"calendar_invitations":         guardOnly,
	"calendar_keys":                guardOnly,
	"calendar_member_passphrases":  guardOnly,
	"calendar_members":             guardOnly,
	"calendar_model_events":        guardOnly,
	"calendar_passphrases":         guardOnly,
	"calendar_settings":            guardOnly,
	"calendar_shared_events":       guardOnly,
	"calendar_subscription_events": guardOnly,
	"calendar_subscriptions":       guardOnly,
	"calendar_urls":                guardOnly,
	"calendar_user_settings":       guardOnly,
	"contacts":                     guardOnly,
	"contact_emails":               guardOnly,
	"contact_group_members":        guardOnly,
	"labels":                       guardOnly,
}

// scopePath says how a scoped table's rows reach their organization: by
// their own tenant_id (volumes), or by the volume, share or link they
// belong to.
type scopePath struct{ via string }

// guardOnly marks a table whose statements need a scope, like any scoped
// table, but that has no row-level security policy yet: its rows reach
// their organization through an account (users.tenant_id) rather than a
// volume, and calendars are shared across organizations on purpose, which
// the request scope (the organizations that shared Drive items with the
// caller) does not cover.
var guardOnly = scopePath{via: "guard"}

// reTableRef finds the clauses that name tables: FROM, JOIN, UPDATE, INTO,
// USING (DELETE ... USING) and TRUNCATE. FROM and USING take a list (FROM
// a x, b y), which reTableItem reads one entry at a time.
var (
	reTableRef  = regexp.MustCompile(`(?i)\b(FROM|JOIN|UPDATE|INTO|USING|TRUNCATE(?:\s+TABLE)?)\s+`)
	reTableItem = regexp.MustCompile(`(?i)^(?:ONLY\s+)?(?:"?[A-Za-z_][A-Za-z0-9_]*"?\s*\.\s*)?"?([A-Za-z_][A-Za-z0-9_]*)"?(?:\s+(?:AS\s+)?([A-Za-z_][A-Za-z0-9_]*))?`)
	reListNext  = regexp.MustCompile(`^\s*,\s*`)
)

// tablesCache keeps the scoped tables of each statement (see stmtcache.go).
var tablesCache = newStmtCache(4<<20, func(v []string) int { return 16 * len(v) })

// scopedTablesOf returns the scoped tables a statement names, from its FROM
// (each entry of the list), JOIN, UPDATE, INTO, USING and TRUNCATE clauses,
// subqueries and CTE bodies included; a name may be schema-qualified or
// quoted. The result is cached per statement text and shared: callers must
// not change it.
func scopedTablesOf(q string) []string { return tablesCache.get(q, findScopedTables) }

// sqlKeywords may follow a table where an alias could stand; they are not
// aliases, so a list does not continue after them.
var sqlKeywords = map[string]bool{
	"where": true, "join": true, "on": true, "set": true, "left": true, "right": true, "inner": true,
	"outer": true, "full": true, "cross": true, "natural": true, "group": true, "order": true,
	"limit": true, "offset": true, "union": true, "except": true, "intersect": true, "using": true,
	"returning": true, "values": true, "select": true, "default": true, "having": true, "window": true,
	"for": true, "lateral": true, "as": true, "do": true,
}

func findScopedTables(q string) []string {
	var out []string
	add := func(name string) {
		t := strings.ToLower(name)
		if _, ok := ScopedTables[t]; ok && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, loc := range reTableRef.FindAllStringSubmatchIndex(q, -1) {
		kw := strings.ToUpper(q[loc[2]:loc[3]])
		list := kw == "FROM" || kw == "USING"
		rest := q[loc[1]:]
		for {
			m := reTableItem.FindStringSubmatch(rest)
			if m == nil {
				break
			}
			add(m[1])
			n := len(m[0])
			if m[2] != "" && sqlKeywords[strings.ToLower(m[2])] {
				// Not an alias: the entry ends at the table name.
				n = strings.Index(rest, m[1]) + len(m[1])
				if strings.HasPrefix(rest[n:], `"`) {
					n++
				}
			}
			next := reListNext.FindString(rest[n:])
			if !list || next == "" {
				break
			}
			rest = rest[n+len(next):]
		}
	}
	return slices.Clip(out)
}

// checkScope fails a statement that names scoped tables without a scope.
func checkScope(scope Scope, q string) ([]string, error) {
	tables := scopedTablesOf(q)
	if len(tables) > 0 && scope.IsZero() {
		return tables, &scopeError{tables: tables}
	}
	return tables, nil
}

// Q runs statements with one context, and so with its scope. It has the
// methods of *sql.DB that the handlers use, so code written against
// *sql.DB or the querier interface takes it unchanged.
//
// The methods without a context argument do not stop when ctx is
// cancelled, as on *sql.DB; they only take its scope. The ones with a
// context argument stop when that context is cancelled, and run with Q's
// scope, whatever scope that context carries.
type Q struct {
	db  *sql.DB
	ctx context.Context
}

// With returns a Q that runs statements on s with ctx's scope.
func (s *Store) With(ctx context.Context) Q {
	return Q{db: s.DB, ctx: ctx}
}

// SystemQ returns a Q with SystemScope(reason).
func (s *Store) SystemQ(reason string) Q {
	return s.With(System(context.Background(), reason))
}

func (q Q) bg() context.Context { return context.WithoutCancel(q.ctx) }

// in is ctx with Q's scope, which wins over any scope ctx carries: a
// SystemQ stays a system scope when it is given a request's context for its
// cancellation, and a request's Q stays the request's.
func (q Q) in(ctx context.Context) context.Context {
	if sc := ScopeOf(q.ctx); !sc.IsZero() {
		return WithScope(ctx, sc)
	}
	return ctx
}

// Context is the context Q runs with.
func (q Q) Context() context.Context { return q.ctx }

func (q Q) QueryRow(query string, args ...any) *sql.Row {
	return q.db.QueryRowContext(q.bg(), query, args...)
}

func (q Q) Query(query string, args ...any) (*sql.Rows, error) {
	return q.db.QueryContext(q.bg(), query, args...)
}

func (q Q) Exec(query string, args ...any) (sql.Result, error) {
	return q.db.ExecContext(q.bg(), query, args...)
}

func (q Q) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return q.db.QueryRowContext(q.in(ctx), query, args...)
}

func (q Q) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return q.db.QueryContext(q.in(ctx), query, args...)
}

func (q Q) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.db.ExecContext(q.in(ctx), query, args...)
}
