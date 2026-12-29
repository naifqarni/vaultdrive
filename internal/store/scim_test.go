package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestSCIM(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso, suspended, display_name) VALUES
			('u1','owner','','','',0,1,0,0,'Owner'), ('u2','Bob@Acme.test','','','',0,2,1,1,'Bob'), ('u3','other','','','',0,3,0,0,'')`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o2','Other',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, owner) VALUES
			('m1','o1','u1',2,1,1,0,1), ('m2','o1','u2',1,1,1,0,0), ('m3','o2','u3',2,1,1,0,1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','Owner@acme.test',1), ('a2','u2','bob@acme.test',1), ('a3','u3','carol@other.test',1)`,
		`INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, created, match_by, realm_domains) VALUES
			('o1','acme.test','i','c','s',0,'domain','')`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := SCIMTokenEnabled(ctx, q, "o1"); err != nil || on {
		t.Fatalf("no token: %v %v", on, err)
	}
	if ok, err := HasSSOProvider(ctx, q, "o1"); err != nil || !ok {
		t.Fatalf("provider: %v %v", ok, err)
	}
	if ok, err := HasSSOProvider(ctx, q, "o2"); err != nil || ok {
		t.Fatalf("no provider: %v %v", ok, err)
	}
	if err := PutSCIMToken(ctx, q, "o1", "h1", 5); err != nil {
		t.Fatal(err)
	}
	if err := PutSCIMToken(ctx, q, "o2", "h1", 5); !IsUniqueViolation(err) {
		t.Fatalf("the same token for another organization: %v", err)
	}
	if err := PutSCIMToken(ctx, q, "o2", "h2", 5); err != nil {
		t.Fatal(err)
	}
	tok, err := SCIMTokenByHash(ctx, q, "h1")
	if err != nil || tok != (SCIMTokenOwner{OrgID: "o1", TokenHash: "h1", Domain: "acme.test", MatchBy: "domain"}) {
		t.Fatalf("by hash: %+v %v", tok, err)
	}
	if tok, err := SCIMTokenByHash(ctx, q, "h2"); err != nil || tok.Domain != "" || tok.MatchBy != "" {
		t.Fatalf("without a provider: %+v %v", tok, err)
	}
	if err := DisableSCIM(ctx, q, "o2"); err != nil {
		t.Fatal(err)
	}
	if _, err := SCIMTokenByHash(ctx, q, "h2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a token turned off: %v", err)
	}
	if on, _ := SCIMOn(ctx, q, "o2"); on {
		t.Fatal("off")
	}
	if on, err := SCIMTokenEnabled(ctx, q, "o2"); err != nil || on {
		t.Fatalf("token off: %v %v", on, err)
	}
	if err := PutSCIMToken(ctx, q, "o1", "h3", 6); err != nil {
		t.Fatal(err)
	}
	if _, err := SCIMTokenByHash(ctx, q, "h1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the old token: %v", err)
	}
	if on, _ := SCIMOn(ctx, q, "o1"); !on {
		t.Fatal("on")
	}

	// The directory.
	c, err := SCIMCandidates(ctx, q, "o1")
	if err != nil || len(c) != 2 {
		t.Fatalf("candidates: %+v %v", c, err)
	}
	for _, m := range c {
		if m.Email == "bob@acme.test" && (!m.Suspended || m.Name != "Bob") {
			t.Fatalf("bob: %+v", m)
		}
		if err := AddSCIMEntryIfMissing(ctx, q, "o1", SCIMEntry{ID: "e-" + m.Email, UserName: lowerASCII(m.Email), Display: m.Name, Active: !m.Suspended, Created: 1, Modified: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddSCIMEntryIfMissing(ctx, q, "o1", SCIMEntry{ID: "dup", UserName: "bob@acme.test", Created: 2, Modified: 2}); err != nil {
		t.Fatal(err)
	}
	if c, _ := SCIMCandidates(ctx, q, "o1"); len(c) != 0 {
		t.Fatalf("no candidates left (in any case): %+v", c)
	}
	if n, err := SCIMEntryCount(ctx, q, "o1"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	e, err := SCIMEntryByUserName(ctx, q, "o1", "bob@acme.test")
	if err != nil || e.ID != "e-bob@acme.test" || e.Active || e.Display != "Bob" {
		t.Fatalf("by user name: %+v %v", e, err)
	}
	if _, err := SCIMEntryByUserName(ctx, q, "o2", "bob@acme.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's: %v", err)
	}
	e.ExternalID, e.GivenName, e.FamilyName, e.Title, e.StorageTier, e.Enterprise, e.Active, e.Modified = "x1", "Bob", "B", "CTO", "gold", `{"department":"R"}`, true, 9
	e.UserName = "changed@acme.test" // not stored
	if err := UpdateSCIMEntry(ctx, q, "o1", e); err != nil {
		t.Fatal(err)
	}
	if err := UpdateSCIMEntry(ctx, q, "o2", SCIMEntry{ID: e.ID, Display: "hijack"}); err != nil {
		t.Fatal(err)
	}
	got, err := GetSCIMEntry(ctx, q, "o1", e.ID)
	if err != nil || got.UserName != "bob@acme.test" || got.ExternalID != "x1" || got.Title != "CTO" || got.StorageTier != "gold" ||
		got.Enterprise != `{"department":"R"}` || !got.Active || got.Modified != 9 || got.Created != 1 || got.Display != "Bob" {
		t.Fatalf("updated (another organization's update touched nothing): %+v %v", got, err)
	}
	if _, err := GetSCIMEntry(ctx, q, "o2", e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's entry: %v", err)
	}
	if err := AddSCIMEntry(ctx, q, "o1", SCIMEntry{ID: "e3", UserName: "new@acme.test", ExternalID: "x3", Active: true, Created: 3, Modified: 3}); err != nil {
		t.Fatal(err)
	}
	if err := AddSCIMEntry(ctx, q, "o2", SCIMEntry{ID: "e4", UserName: "new@acme.test", Created: 3, Modified: 3}); !IsUniqueViolation(err) {
		t.Fatalf("the same address twice: %v", err)
	}
	if ok, _ := SCIMUserNameTaken(ctx, q, "new@acme.test"); !ok {
		t.Fatal("taken")
	}
	for _, c := range []struct {
		email string
		want  bool
	}{{"bob@acme.test", true}, {"owner@acme.test", true}, {"nobody@acme.test", false}} {
		if ok, err := AccountUsesAddress(ctx, q, c.email); err != nil || ok != c.want {
			t.Fatalf("account uses %s: %v %v", c.email, ok, err)
		}
	}
	list, total, err := SCIMEntries(ctx, q, "o1", SCIMEntryFilter{}, 2, 0)
	if err != nil || total != 3 || len(list) != 2 || list[0].Created != 1 {
		t.Fatalf("list: %+v %d %v", list, total, err)
	}
	if list, total, _ := SCIMEntries(ctx, q, "o1", SCIMEntryFilter{}, 2, 2); total != 3 || len(list) != 1 || list[0].ID != "e3" {
		t.Fatalf("second page: %+v %d", list, total)
	}
	if list, total, _ := SCIMEntries(ctx, q, "o1", SCIMEntryFilter{"external_id", "x3"}, 10, 0); total != 1 || list[0].ID != "e3" {
		t.Fatalf("by external ID: %+v %d", list, total)
	}
	if list, total, _ := SCIMEntries(ctx, q, "o1", SCIMEntryFilter{"user_name", "bob@acme.test"}, 10, 0); total != 1 || len(list) != 1 {
		t.Fatalf("by user name: %+v %d", list, total)
	}
	if _, _, err := SCIMEntries(ctx, q, "o1", SCIMEntryFilter{"org_id", "o2"}, 10, 0); err == nil {
		t.Fatal("a filter on another column is refused")
	}
	if _, total, _ := SCIMEntries(ctx, q, "o2", SCIMEntryFilter{}, 10, 0); total != 0 {
		t.Fatalf("another organization sees none: %d", total)
	}
	if err := DeleteSCIMEntry(ctx, q, "o2", "e3"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetSCIMEntry(ctx, q, "o1", "e3"); err != nil {
		t.Fatalf("another organization's delete touched nothing: %v", err)
	}
	if err := DeleteSCIMEntry(ctx, q, "o1", "e3"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetSCIMEntry(ctx, q, "o1", "e3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}

	// The accounts behind entries.
	if u, owner, ok, err := MemberByAddress(ctx, q, "o1", "owner@acme.test"); err != nil || !ok || u != "u1" || !owner {
		t.Fatalf("member by address, any case: %q %v %v %v", u, owner, ok, err)
	}
	if _, _, ok, err := MemberByAddress(ctx, q, "o1", "carol@other.test"); err != nil || ok {
		t.Fatalf("another organization's member: %v %v", ok, err)
	}
	if s, by, err := UserSuspension(ctx, q, "u2"); err != nil || !s || by {
		t.Fatalf("suspension: %v %v %v", s, by, err)
	}
	if err := MarkSuspendedByIdP(ctx, q, "u2"); err != nil {
		t.Fatal(err)
	}
	if _, by, _ := UserSuspension(ctx, q, "u2"); !by {
		t.Fatal("by the provider")
	}
	if _, _, err := UserSuspension(ctx, q, "u9"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("gone stays ErrNoRows: %v", err)
	}
	for _, u := range []string{"u1", "u2"} {
		if err := SetSSODisplayName(ctx, q, u, "Named"); err != nil {
			t.Fatal(err)
		}
	}
	var n1, n2 string
	if err := q.QueryRowContext(ctx, `SELECT (SELECT display_name FROM users WHERE id='u1'), (SELECT display_name FROM users WHERE id='u2')`).Scan(&n1, &n2); err != nil ||
		n1 != "Owner" || n2 != "Named" {
		t.Fatalf("only single sign-on accounts are named: %q %q %v", n1, n2, err)
	}
	if id, err := MemberIDOf(ctx, q, "o1", "u2"); err != nil || id != "m2" {
		t.Fatalf("member ID: %q %v", id, err)
	}
	if _, err := MemberIDOf(ctx, q, "o2", "u2"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("not a member stays ErrNoRows: %v", err)
	}
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
