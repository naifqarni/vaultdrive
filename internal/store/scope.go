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
	// user is the signed-in person a tenant scope acts for, if any: the
	// rows that are one person's own (contacts) show only to them.
	user string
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

// ForPerson returns s acting for the signed-in person userID: their own
// rows (the "person" tables of ScopedTables, contacts) show only under such
// a scope. A system scope is returned as it is: it sees every row.
func (s Scope) ForPerson(userID string) Scope {
	if s.system == "" && !s.IsZero() {
		s.user = userID
	}
	return s
}

// User is the person a tenant scope acts for, or "" for none.
func (s Scope) User() string { return s.user }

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
	if s.user != "" {
		return "tenants(" + strings.Join(s.tenants, ",") + ") for " + s.user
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

	// A public link's allowed emails, their codes and grants, and the
	// sessions of its visitors belong to the link.
	"public_sessions":  {via: "share_url_id"},
	"share_url_codes":  {via: "share_url_id"},
	"share_url_emails": {via: "share_url_id"},
	"share_url_grants": {via: "share_url_id"},

	"doc_comments":    {via: "thread_id"},
	"upload_activity": {via: "revision_id"},

	// A bookmark belongs to the person who saved it, whoever's the link:
	// it is visible to the bookmarker's organization, not the link's.
	"bookmarks": {via: "user_id"},

	// A person's own contacts and their addresses, in plain text: only
	// that person sees them, and only under a scope that acts for them
	// (Scope.ForPerson). A colleague, a visitor of their public link or an
	// organization-wide scope does not; an administrator only by signing in
	// as the member (org_admin.go authAsMember), which acts as the member.
	"contacts":       {via: "person"},
	"contact_emails": {via: "person"},

	// Guarded without row-level security (see guardOnly): calendars, and
	// contact groups and teams (labels), which colleagues share.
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
	"contact_group_members":        guardOnly,
	"labels":                       guardOnly,
}

// scopePath says how a scoped table's rows reach their organization: by
// their own tenant_id (volumes), by the volume, share, link, public link,
// document thread or revision they belong to, by the account
// (users.tenant_id) that owns them, or by the person (their user_id, which
// must be the scope's User) whose own rows they are.
type scopePath struct{ via string }

// guardOnly marks a table whose statements need a scope, like any scoped
// table, but that has no row-level security policy yet: its rows reach
// their organization through an account (users.tenant_id) rather than a
// volume, and calendars are shared across organizations on purpose, which
// the request scope (the organizations that shared Drive items with the
// caller) does not cover.
var guardOnly = scopePath{via: "guard"}

// reWord finds every word of a statement. A statement names a scoped table
// when any word is one, wherever it stands: in a FROM list, after USING,
// TRUNCATE, TABLE or COPY, in parentheses, after a comment, quoted or
// schema-qualified. Reading the grammar instead would miss shapes it does
// not know, and a miss runs the statement unchecked; reading every word can
// only ask for a scope where none was needed, which fails loudly (in tests)
// instead of quietly. Over the 3,536 statements of a full test run it asks
// for no scope beyond the schema setup, which runs with a system scope.
// So don't name a column or alias after a scoped table. Triggers that write
// scoped tables are not seen here; row-level security covers them.
var reWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_$]*`)

// tablesCache keeps the scoped tables of each statement (see stmtcache.go).
var tablesCache = newStmtCache(4<<20, func(v []string) int { return 16 * len(v) })

// scopedTablesOf returns the scoped tables a statement names (see reWord).
// The result is cached per statement text and shared: callers must not
// change it.
func scopedTablesOf(q string) []string { return tablesCache.get(q, findScopedTables) }

func findScopedTables(q string) []string {
	out := []string{}
	for _, w := range reWord.FindAllString(q, -1) {
		t := strings.ToLower(w)
		if _, ok := ScopedTables[t]; ok && !slices.Contains(out, t) {
			out = append(out, t)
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
