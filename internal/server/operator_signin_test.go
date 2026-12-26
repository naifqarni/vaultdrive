package server_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// A server that signed in with the shared token sets up its first
// operator with it; then the token stops working.
func TestAdminBootstrapFromSharedToken(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	a := newAdmin(t, srv)
	if s := a.ok("GET", "/api/state", nil); s["Bootstrap"] != true || s["Operators"] != false {
		t.Fatalf("state: %v", s)
	}
	a.want(401, "POST", "/api/bootstrap", J{"Token": "wrong-token-wrong-token-wrong", "Name": "root"})
	a.want(400, "POST", "/api/bootstrap", J{"Token": adminToken, "Name": "not a name"})
	// Running it again before the account is set up replaces the code.
	first := a.ok("POST", "/api/bootstrap", J{"Token": adminToken, "Name": "root"})["SetupCode"].(string)
	res := a.ok("POST", "/api/bootstrap", J{"Token": adminToken, "Name": "root"})
	code := res["SetupCode"].(string)
	if res["Name"] != "root" || code == first {
		t.Fatalf("bootstrap: %v", res)
	}
	a.want(401, "POST", "/api/enroll", J{"SetupCode": first, "Password": operatorPassword})
	secret, step := a.enroll(code)

	// The token is retired now: no second bootstrap, no sign-in.
	a.want(409, "POST", "/api/bootstrap", J{"Token": adminToken, "Name": "mallory"})
	if s := a.ok("GET", "/api/state", nil); s["Bootstrap"] != false || s["Operators"] != true {
		t.Fatalf("state after: %v", s)
	}
	a.signIn("root", secret, step+1)
	list := a.ok("GET", "/api/operators", nil)["Operators"].([]any)
	if len(list) != 1 || list[0].(J)["Name"] != "root" || list[0].(J)["CreatedBy"] != "shared admin token" || list[0].(J)["Status"] != "active" {
		t.Fatalf("operators: %v", list)
	}
	actions := logActions(t, st)
	for _, want := range []string{"operator.create", "operator.enrolled", "operator.shared_token_retired", "operator.sign_in"} {
		if !strings.Contains(actions, want) {
			t.Fatalf("operator log lacks %s: %s", want, actions)
		}
	}

	// A server with no token and no operator offers neither.
	b := newAdminNoToken(t, srv)
	b.want(404, "POST", "/api/bootstrap", J{"Token": adminToken, "Name": "x"})
}

func newAdminNoToken(t *testing.T, srv *server.Server) *adminClient {
	h, err := srv.AdminHandler("")
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(h)
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	return &adminClient{t: t, base: hs.URL, hc: &http.Client{Jar: jar}}
}

func logActions(t *testing.T, st *store.Store) string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT operator_name || ' ' || action FROM operator_audit ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestAdminOperators(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	root := newAdminNoToken(t, srv)
	root.newOperator(st, "root")
	if s := root.ok("GET", "/api/state", nil); s["Bootstrap"] != false {
		t.Fatalf("state: %v", s)
	}

	// An operator adds another; the new one sets up their own account.
	res := root.ok("POST", "/api/operators", root.confirm(st, J{"Name": "Bob"}))
	bobID, code := res["ID"].(string), res["SetupCode"].(string)
	root.want(409, "POST", "/api/operators", root.confirm(st, J{"Name": "bob"}))
	root.want(400, "POST", "/api/operators", root.confirm(st, J{"Name": "bob smith"}))
	bob := newAdminNoToken(t, srv)
	bobSecret, step := bob.enroll(code)
	bob.signIn("bob", bobSecret, step+1)
	list := root.ok("GET", "/api/operators", nil)["Operators"].([]any)
	if len(list) != 2 || list[0].(J)["Name"] != "bob" || list[0].(J)["CreatedBy"] != "root" || list[0].(J)["Authenticator"] != true {
		t.Fatalf("operators: %v", list)
	}

	// Nobody changes their own account here.
	var rootID string
	st.DB.QueryRow(`SELECT id FROM operators WHERE name='root'`).Scan(&rootID)
	root.want(409, "POST", "/api/operators/"+rootID+"/disable", root.confirm(st, nil))
	root.want(409, "POST", "/api/operators/"+rootID+"/reset", root.confirm(st, nil))
	root.want(404, "POST", "/api/operators/op_nobody/disable", root.confirm(st, nil))

	// Disabling signs them out at once; enabling lets them sign in again.
	root.ok("POST", "/api/operators/"+bobID+"/disable", root.confirm(st, nil))
	bob.want(401, "GET", "/api/overview", nil)
	root.want(409, "POST", "/api/operators/"+bobID+"/disable", root.confirm(st, nil))
	root.ok("POST", "/api/operators/"+bobID+"/enable", root.confirm(st, nil))
	root.want(409, "POST", "/api/operators/"+bobID+"/enable", root.confirm(st, nil))

	// A reset voids the password, the app and the tokens, with a new code.
	// It needs the caller's password and a fresh code, and an API token
	// cannot do it.
	root.want(400, "POST", "/api/operators/"+bobID+"/reset", nil)
	root.want(403, "POST", "/api/operators/"+bobID+"/reset", J{"Password": operatorPassword, "Code": "000000"})
	res = root.ok("POST", "/api/operators/"+bobID+"/reset", root.confirm(st, nil))
	if res["SetupCode"] == code || res["SetupCode"] == "" {
		t.Fatalf("reset: %v", res)
	}
	bob2 := newAdminNoToken(t, srv)
	bob2.want(401, "POST", "/api/login", J{"Name": "bob", "Password": operatorPassword, "Code": totpAt(t, bobSecret, step+1)})
	newSecret, step2 := bob2.enroll(res["SetupCode"].(string))
	if newSecret == bobSecret {
		t.Fatal("the reset kept the authenticator key")
	}
	bob2.signIn("bob", newSecret, step2+1)

	// Bob cannot leave the server with no operator: root is the other one,
	// and with root disabled bob is the last.
	bob2.ok("POST", "/api/operators/"+rootID+"/disable", bob2.confirm(st, nil))
	root.want(401, "GET", "/api/overview", nil)
	if err := server.SetOperatorDisabled(st, "bob", "tester", true); err != nil {
		t.Fatal(err) // the command line may: it is the way back in
	}
	if err := server.SetOperatorDisabled(st, "bob", "tester", false); err != nil {
		t.Fatal(err)
	}
	if err := server.SetOperatorDisabled(st, "nobody", "tester", false); err == nil {
		t.Fatal("enabled an operator that does not exist")
	}
	bob2.want(401, "GET", "/api/overview", nil) // disabling ended the session

	// The command line's reset gives a new code for a locked-out operator.
	code, err := server.ResetOperator(st, "root", "tester")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.ResetOperator(st, "nobody", "tester"); err == nil {
		t.Fatal("reset an operator that does not exist")
	}
	root2 := newAdminNoToken(t, srv)
	s, st3 := root2.enroll(code)
	root2.signIn("root", s, st3+1)

	all, err := server.ListOperators(context.Background(), st)
	if err != nil || len(all) != 2 || all[0].Status != "active" || all[1].Status != "active" {
		t.Fatalf("list: %+v %v", all, err)
	}

	// Everything above is in the operator log, by name.
	actions := logActions(t, st)
	for _, want := range []string{
		"cli:tester operator.create", "root operator.create", "root operator.disable", "root operator.enable", "root operator.reset",
		"bob operator.disable", "cli:tester operator.disable", "cli:tester operator.enable", "cli:tester operator.reset", "bob operator.enrolled",
	} {
		if !strings.Contains(actions, want+"\n") && !strings.HasSuffix(actions, want) {
			t.Errorf("operator log lacks %q:\n%s", want, actions)
		}
	}
}

func TestAdminOperatorTokens(t *testing.T) {
	_, st, _, a := newAdminServer(t, server.Config{})
	a.want(400, "POST", "/api/tokens", a.confirm(st, J{"Label": "x", "Days": 400}))
	res := a.ok("POST", "/api/tokens", a.confirm(st, J{"Label": "backup script"}))
	tok, id := res["Token"].(string), res["ID"].(string)
	if !strings.HasPrefix(tok, "vdop_") {
		t.Fatalf("token: %v", res)
	}
	bot := &adminClient{t: t, base: a.base, hc: http.DefaultClient, bearer: tok}
	bot.ok("GET", "/api/overview", nil)
	bot.ok("PUT", "/api/signup", J{"Mode": "invite"})
	// A token cannot add operators or make more tokens.
	bot.want(403, "POST", "/api/operators", J{"Name": "eve"})
	bot.want(403, "POST", "/api/tokens", J{"Label": "more"})
	if me := bot.ok("GET", "/api/me", nil); me["Name"] != "root" || me["Session"] != false {
		t.Fatalf("token me: %v", me)
	}
	list := a.ok("GET", "/api/tokens", nil)["Tokens"].([]any)
	if len(list) != 1 || list[0].(J)["Label"] != "backup script" || list[0].(J)["LastUsed"] == float64(0) {
		t.Fatalf("tokens: %v", list)
	}
	// What the token did is the operator's, in the log.
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM operator_audit WHERE operator_name='root' AND action='operator.signup_mode' AND target='mode=invite'`).Scan(&n)
	if n != 1 {
		t.Fatalf("token action logged %d times", n)
	}
	// An expired token stops working.
	st.DB.Exec(`UPDATE operator_tokens SET expires=1 WHERE id=?`, id)
	bot.want(401, "GET", "/api/overview", nil)
	st.DB.Exec(`UPDATE operator_tokens SET expires=4102444800 WHERE id=?`, id)
	bot.ok("GET", "/api/overview", nil)
	// A token can revoke itself.
	bot.ok("DELETE", "/api/tokens/"+id, nil)
	bot.want(401, "GET", "/api/overview", nil)
	a.want(404, "DELETE", "/api/tokens/"+id, nil)
}

// The operator log refuses changes and deletions, and its chain shows an
// entry that was changed anyway (with the triggers dropped), removed or
// added out of turn.
func TestOperatorLogAppendOnly(t *testing.T) {
	_, st, _, a := newAdminServer(t, server.Config{})
	a.ok("PUT", "/api/signup", J{"Mode": "open"})
	a.ok("POST", "/api/signup/invites", J{"Pattern": "@example.com"})

	res := a.ok("GET", "/api/operator-log", nil)
	entries := res["Entries"].([]any)
	if res["Total"].(float64) < 4 || entries[0].(J)["Action"] != "operator.signup_invite_add" || entries[0].(J)["Operator"] != "root" ||
		entries[0].(J)["Target"] != "pattern=@example.com" || entries[0].(J)["Time"].(float64) == 0 || entries[0].(J)["ClientIP"] == "" {
		t.Fatalf("operator log: %v", res)
	}
	for q, want := range map[string]int{"root": int(res["Total"].(float64)), "operator.signup": 2, "example.com": 1, "nothing": 0} {
		if got := a.ok("GET", "/api/operator-log?q="+q, nil)["Entries"].([]any); len(got) != want {
			t.Fatalf("search %q: %d entries, want %d", q, len(got), want)
		}
	}
	check := a.ok("GET", "/api/operator-log/verify", nil)
	if check["Intact"] != true || check["Entries"] != res["Total"] || check["HeadSeq"] != res["Total"] || check["HeadHash"] != entries[0].(J)["Hash"] {
		t.Fatalf("check: %v", check)
	}

	if _, err := st.DB.Exec(`UPDATE operator_audit SET operator_name='someone else' WHERE seq=1`); err == nil {
		t.Fatal("an entry of the operator log was changed")
	}
	if _, err := st.DB.Exec(`DELETE FROM operator_audit WHERE seq=1`); err == nil {
		t.Fatal("an entry of the operator log was deleted")
	}
	if st.Dialect != "sqlite" {
		return // the rest drops SQLite triggers
	}
	for _, tc := range []struct {
		name, sql, problem string
	}{
		{"changed", `UPDATE operator_audit SET target='pattern=@evil.com' WHERE seq=(SELECT MAX(seq) FROM operator_audit)`, "was changed"},
		{"removed in the middle", `DELETE FROM operator_audit WHERE seq=2`, "entry 2 is missing"},
		{"removed at the end", `DELETE FROM operator_audit WHERE seq=(SELECT MAX(seq) FROM operator_audit)`, "the log ends at entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := st.DB.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for _, q := range []string{`DROP TRIGGER operator_audit_no_update`, `DROP TRIGGER operator_audit_no_delete`, tc.sql} {
				if _, err := tx.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			c, err := server.VerifyOperatorLog(context.Background(), st)
			if err != nil || c.Intact || !strings.Contains(c.Problem, tc.problem) {
				t.Fatalf("check: %+v %v", c, err)
			}
			if v := a.ok("GET", "/api/operator-log/verify", nil); v["Intact"] != false {
				t.Fatalf("check route: %v", v)
			}
		})
		// Start the next case from a fresh, intact log.
		_, st, _, a = newAdminServer(t, server.Config{})
		a.ok("PUT", "/api/signup", J{"Mode": "open"})
		a.ok("POST", "/api/signup/invites", J{"Pattern": "@example.com"})
	}
}

// The admin listener has no reverse proxy in front of it by default (an SSH
// tunnel to loopback), so a client's own X-Forwarded-For must not choose the
// address that the operator log records and that sign-in limits count: not
// with the default proxy trust, nor with the API's trusted proxies named
// (the public proxy, or a container on its network, is not the admin
// listener's). Only proxies named for the admin listener are believed.
func TestAdminIgnoresForwardedForByDefault(t *testing.T) {
	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	for name, tc := range map[string]struct {
		cfg     server.Config
		believe bool
	}{
		"default":           {server.Config{}, false},
		"api proxies named": {server.Config{TrustedProxies: loopback}, false},
		"admin proxies":     {server.Config{AdminTrustedProxies: loopback}, true},
	} {
		t.Run(name, func(t *testing.T) {
			_, st, srv := newServerWith(t, tc.cfg)
			a := newAdminNoToken(t, srv)
			req, err := http.NewRequest("POST", a.base+"/api/login", strings.NewReader(`{"Name":"nobody","Password":"x","Code":"000000"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Vaultdrive-Admin", "1")
			req.Header.Set("X-Forwarded-For", "203.0.113.7")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 401 {
				t.Fatalf("status %d", res.StatusCode)
			}
			var ip string
			if err := st.DB.QueryRow(`SELECT client_ip FROM operator_audit WHERE action='operator.sign_in_failed'`).Scan(&ip); err != nil {
				t.Fatal(err)
			}
			if (ip == "203.0.113.7") != tc.believe {
				t.Fatalf("the operator log recorded %s; X-Forwarded-For believed: %v, want %v", ip, ip == "203.0.113.7", tc.believe)
			}
		})
	}
}
