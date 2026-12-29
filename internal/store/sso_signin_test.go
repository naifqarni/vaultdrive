package store

import (
	"context"
	"errors"
	"testing"
)

func TestSSOSignIn(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, sso, sso_converted) VALUES
			('u1','alice','','','',0,1,0,0), ('u2','bob@acme.test','','','',0,2,1,1), ('u3','owner','','','',0,3,0,0)`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','Acme',0), ('o2','Realm',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, state, private, created, owner) VALUES
			('m1','o1','u1',1,1,1,0,0), ('m2','o1','u2',1,0,1,0,0), ('m3','o1','u3',2,1,1,0,1)`,
		`INSERT INTO addresses(id, user_id, email, ord) VALUES('a1','u1','alice@acme.test',1), ('a2','u1','alice@other.test',2)`,
		`INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, enabled, required, created, match_by, realm_domains, org_set) VALUES
			('o1','acme.test','https://idp.test/realms/a','c1','sealed',1,1,0,'domain','',0),
			('o2','#realm:o2','https://idp.test/realms/a/','c2','sealed2',1,0,0,'realm','gmail.com shared.test',1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Providers.
	p, err := SSOProviderByDomain(ctx, q, "acme.test")
	if err != nil || p.OrgID != "o1" || p.SealedSecret != "sealed" || !p.Required || p.OrgSet || p.MatchBy != "domain" {
		t.Fatalf("by domain: %+v %v", p, err)
	}
	if _, err := SSOProviderByDomain(ctx, q, "#realm:o2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a realm's marker is no email domain: %v", err)
	}
	if p, err := SSOProviderOf(ctx, q, "o2", true); err != nil || !p.OrgSet || p.RealmDomains != "gmail.com shared.test" {
		t.Fatalf("of: %+v %v", p, err)
	}
	if _, err := q.ExecContext(ctx, `UPDATE sso_providers SET enabled=0 WHERE org_id='o2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := SSOProviderOf(ctx, q, "o2", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("turned off: %v", err)
	}
	if _, err := SSOProviderOf(ctx, q, "o2", false); err != nil {
		t.Fatalf("turned off, any: %v", err)
	}
	if has, req, err := OrgSSOState(ctx, q, "o2"); err != nil || has || req {
		t.Fatalf("state, turned off: %v %v %v", has, req, err)
	}
	if has, req, err := OrgSSOState(ctx, q, "o1"); err != nil || !has || !req {
		t.Fatalf("state: %v %v %v", has, req, err)
	}
	if list, err := SSOProvidersByIssuer(ctx, q, "https://idp.test/realms/a"); err != nil || len(list) != 2 {
		t.Fatalf("by issuer, with and without the slash: %+v %v", list, err)
	}
	if p, err := RequiredSSOProviderOfMember(ctx, q, "u1"); err != nil || p.OrgID != "o1" {
		t.Fatalf("required, member: %+v %v", p, err)
	}
	for _, u := range []string{"u2", "u3"} { // disabled; owner
		if _, err := RequiredSSOProviderOfMember(ctx, q, u); !errors.Is(err, ErrNotFound) {
			t.Fatalf("required, %s: %v", u, err)
		}
	}
	for _, c := range []struct {
		org, domain string
		want        bool
	}{{"o1", "gmail.com", true}, {"o1", "shared.test", true}, {"o2", "gmail.com", false}, {"o1", "mail.com", false}} {
		if ok, err := RealmListsDomain(ctx, q, c.org, c.domain); err != nil || ok != c.want {
			t.Fatalf("realm lists %s for %s: %v %v", c.domain, c.org, ok, err)
		}
	}
	for _, c := range []struct {
		user string
		want bool
	}{{"u1", true}, {"u2", false}, {"u3", false}, {"u9", false}} {
		if ok, err := ActiveNonOwnerMember(ctx, q, "o1", c.user); err != nil || ok != c.want {
			t.Fatalf("active member %s: %v %v", c.user, ok, err)
		}
	}
	if id, sso, err := AccountByNameOrAddress(ctx, q, "bob@acme.test"); err != nil || id != "u2" || !sso {
		t.Fatalf("by name: %q %v %v", id, sso, err)
	}
	if id, sso, err := AccountByNameOrAddress(ctx, q, "alice@acme.test"); err != nil || id != "u1" || sso {
		t.Fatalf("by address: %q %v %v", id, sso, err)
	}
	if _, _, err := AccountByNameOrAddress(ctx, q, "eve@acme.test"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nobody: %v", err)
	}

	// A sign-in, from the challenge to the response token.
	if err := AddSSOLogin(ctx, q, "ch", "o1", "alice@acme.test", "guest", 100); err != nil {
		t.Fatal(err)
	}
	if c, err := GetSSOChallenge(ctx, q, "ch"); err != nil || c.OrgID != "o1" || c.Email != "alice@acme.test" || c.Expires != 100 || c.Started {
		t.Fatalf("challenge: %+v %v", c, err)
	}
	if _, err := GetSSOChallenge(ctx, q, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no challenge: %v", err)
	}
	start := SSOStart{StateHash: "st", Nonce: "n", Verifier: "v", Origin: "https://acme", BrowserHash: "b"}
	if ok, err := StartSSOLogin(ctx, q, "ch", start); err != nil || !ok {
		t.Fatalf("start: %v %v", ok, err)
	}
	if ok, err := StartSSOLogin(ctx, q, "ch", SSOStart{StateHash: "st2"}); err != nil || ok {
		t.Fatalf("started twice: %v %v", ok, err)
	}
	if c, _ := GetSSOChallenge(ctx, q, "ch"); !c.Started {
		t.Fatalf("started: %+v", c)
	}
	pd, err := SSOLoginByState(ctx, q, "st")
	if err != nil || pd.OrgID != "o1" || pd.Nonce != "n" || pd.Verifier != "v" || pd.Origin != "https://acme" || pd.Guest != "guest" || pd.BrowserHash != "b" || pd.Answered {
		t.Fatalf("by state: %+v %v", pd, err)
	}
	if ok, err := AnswerSSOLogin(ctx, q, "st", "resp", "u1", 200); err != nil || !ok {
		t.Fatalf("answer: %v %v", ok, err)
	}
	if ok, err := AnswerSSOLogin(ctx, q, "st", "resp2", "u3", 300); err != nil || ok {
		t.Fatalf("answered twice: %v %v", ok, err)
	}
	if pd, _ := SSOLoginByState(ctx, q, "st"); !pd.Answered {
		t.Fatalf("answered: %+v", pd)
	}
	a, err := SSOLoginByResponse(ctx, q, "resp")
	if err != nil || a.UserID.String != "u1" || a.Expires != 200 || a.BrowserHash != "b" || a.Guest != "guest" {
		t.Fatalf("by response: %+v %v", a, err)
	}
	if ok, err := TakeSSOLogin(ctx, q, "resp"); err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if ok, err := TakeSSOLogin(ctx, q, "resp"); err != nil || ok {
		t.Fatalf("taken twice: %v %v", ok, err)
	}
	if _, err := SSOLoginByResponse(ctx, q, "resp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gone: %v", err)
	}

	// Refused by the provider, and expired.
	if err := AddSSOLogin(ctx, q, "ch2", "o1", "", "redirect", 50); err != nil {
		t.Fatal(err)
	}
	if ok, _ := StartSSOLogin(ctx, q, "ch2", SSOStart{StateHash: "st3"}); !ok {
		t.Fatal("start 2")
	}
	if err := DeleteSSOLoginByState(ctx, q, "st3"); err != nil {
		t.Fatal(err)
	}
	if _, err := SSOLoginByState(ctx, q, "st3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused: %v", err)
	}
	for _, c := range []struct {
		h   string
		exp int64
	}{{"old", 10}, {"new", 1000}} {
		if err := AddSSOLogin(ctx, q, c.h, "o1", "", "", c.exp); err != nil {
			t.Fatal(err)
		}
	}
	if err := PruneSSOLogins(ctx, q, 500); err != nil {
		t.Fatal(err)
	}
	if _, err := GetSSOChallenge(ctx, q, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pruned: %v", err)
	}
	if _, err := GetSSOChallenge(ctx, q, "new"); err != nil {
		t.Fatalf("kept: %v", err)
	}
	if c, err := SSOConverted(ctx, q, "u2"); err != nil || !c {
		t.Fatalf("converted: %v %v", c, err)
	}
	if _, err := SSOConverted(ctx, q, "u9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no account: %v", err)
	}
}
