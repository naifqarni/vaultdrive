package server

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// The sign-in checks read session limits and the organization's two-factor
// requirement from the database. A failed read must refuse, never count as
// "no limit" or "no requirement": these tests break the tables those reads
// use (as a lost connection, a busy database or a bad migration would) and
// check that every check returns the error.

func newSignInErrorServer(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st := pgtest.Open(t)
	s, err := New(Config{DataDir: dir}, st)
	if err != nil {
		t.Fatal(err)
	}
	userID, err := account.Create(st, account.Params{Name: "bob", Email: "bob@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return s, st, userID
}

func breakTable(t *testing.T, st *store.Store, table string) {
	t.Helper()
	if _, err := st.SystemQ("test: break a table").Exec(`ALTER TABLE ` + table + ` RENAME TO ` + table + `_broken`); err != nil {
		t.Fatal(err)
	}
}

func TestSessionLimitDatabaseError(t *testing.T) {
	s, st, _ := newSignInErrorServer(t)
	bg := context.Background()
	// No row is a full session.
	if kind, err := s.sessionLimit("no-such-session"); kind != "" || err != nil {
		t.Fatalf("no row: %q %v", kind, err)
	}
	if kind, err := s.effectiveLimit(bg, "no-such-session"); kind != "" || err != nil {
		t.Fatalf("effective limit, no session: %q %v", kind, err)
	}
	breakTable(t, st, "session_limits")
	if kind, err := s.sessionLimit("no-such-session"); err == nil {
		t.Fatalf("a failed read gave limit %q and no error", kind)
	}
	if kind, err := s.effectiveLimit(bg, "no-such-session"); err == nil {
		t.Fatalf("effective limit: a failed read gave %q and no error", kind)
	}
}

func TestTwoFactorPolicyDatabaseError(t *testing.T) {
	s, st, userID := newSignInErrorServer(t)
	bg := context.Background()
	// An unknown user has no requirement, and that is not an error.
	if p, err := s.twoFactorPolicyOf(bg, "no-such-user"); err != nil || p != (twoFactorPolicyRow{}) {
		t.Fatalf("unknown user: %+v %v", p, err)
	}
	if _, err := s.twoFactorPolicyOf(bg, userID); err != nil {
		t.Fatal(err)
	}
	breakTable(t, st, "organizations")
	if p, err := s.twoFactorPolicyOf(bg, userID); err == nil {
		t.Fatalf("a failed read gave policy %+v and no error", p)
	}
	if req, err := s.twoFactorRequiredOf(bg, userID); err == nil {
		t.Fatalf("a failed read gave required=%v and no error", req)
	}
	// The password step refuses: a locked-out member must not get a
	// session because the requirement could not be read.
	c := &ctx{s: s, r: httptest.NewRequest("POST", "/auth/v4", nil)}
	if err := s.orgPasswordSignInRules(c, userID, nil); err == nil {
		t.Fatal("password sign-in rules passed with the requirement unreadable")
	}
}

func TestOrgTwoFactorSettingDamaged(t *testing.T) {
	// Settings that name a requirement but are not valid JSON keep the
	// requirement on, so a damaged row cannot switch it off.
	if o := orgTwoFactorSetting(`{"_TwoFactorRequired":2,`); o.req != 2 {
		t.Fatalf("damaged settings: %+v", o)
	}
	if o := orgTwoFactorSetting(`{"Other":1}`); o.req != 0 {
		t.Fatalf("no requirement: %+v", o)
	}
}

func TestSignInScopeChecksDatabaseError(t *testing.T) {
	s, st, userID := newSignInErrorServer(t)
	breakTable(t, st, "session_info")
	c := &ctx{s: s, r: httptest.NewRequest("GET", "/", nil), userID: userID, uid: "some-session"}
	if s.hasPasswordScope(c) || s.freshPasswordScope(c) || s.signInSecondFactorRecent(c) {
		t.Fatal("a scope check passed with session_info unreadable")
	}
}
