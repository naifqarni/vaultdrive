package server_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// policies is what Proton's Security page sends: every rule, the minimum
// length a parameter.
func policies(minChars int, enabled ...string) []J {
	out := []J{{"PolicyName": "AtLeastXCharacters", "State": 1, "Parameters": J{"MinimumCharacters": minChars}}}
	for _, n := range []string{"AtLeastOneNumber", "AtLeastOneSpecialCharacter", "AtLeastOneUpperCaseAndOneLowercase", "DisallowSequences", "DisallowCommonPasswords"} {
		state := 2
		for _, e := range enabled {
			if e == n {
				state = 1
			}
		}
		out = append(out, J{"PolicyName": n, "State": state, "Parameters": nil})
	}
	return out
}

func TestOrgPasswordRules(t *testing.T) {
	alice, st, _, _ := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	giveOrgKey(t, alice, "correct horse", "Acme")
	bob := signedIn(t, alice, st, "bob", "bob@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")
	dave := signedIn(t, alice, st, "dave", "dave@rival.test")

	// None by default: the apps' own minimum of 8 applies.
	if p := bob.ok("GET", "/auth/v4/password-policies", nil)["PasswordPolicies"].([]any); len(p) != 0 {
		t.Fatalf("default rules: %v", p)
	}

	// Saved, and given back in the settings form the page reads.
	s := alice.ok("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": policies(14, "AtLeastOneNumber", "DisallowCommonPasswords", "DisallowSequences")})
	got := s["PasswordPolicies"].([]any)
	if len(got) != 6 || got[0].(J)["Parameters"].(J)["MinimumCharacters"].(float64) != 14 || got[1].(J)["State"].(float64) != 1 || got[2].(J)["State"].(float64) != 2 {
		t.Fatalf("saved rules: %v", got)
	}
	if again := alice.ok("GET", "/core/v4/organizations/settings", nil)["PasswordPolicies"].([]any); len(again) != 6 {
		t.Fatalf("rules after reload: %v", again)
	}

	// A member gets them as the apps check them.
	rules := bob.ok("GET", "/auth/v4/password-policies", nil)["PasswordPolicies"].([]any)
	if len(rules) != 6 {
		t.Fatalf("member's rules: %v", rules)
	}
	first := rules[0].(J)
	if first["PolicyName"] != "AtLeastXCharacters" || first["Regex"] != `^[\s\S]{14,}$` || first["RequirementMessage"] != "At least 14 characters" {
		t.Fatalf("length rule: %v", first)
	}
	// In Arabic when the app is.
	bob.locale = "ar_SA"
	if ar := bob.ok("GET", "/auth/v4/password-policies", nil)["PasswordPolicies"].([]any)[0].(J); ar["RequirementMessage"] != "14 حرفًا على الأقل" {
		t.Fatalf("Arabic length rule: %v", ar)
	}
	bob.locale = ""

	// Someone outside the organization, and a visitor, get none.
	if p := dave.ok("GET", "/auth/v4/password-policies", nil)["PasswordPolicies"].([]any); len(p) != 0 {
		t.Fatalf("outsider's rules: %v", p)
	}
	if p := alice.as("", "").ok("GET", "/auth/v4/password-policies", nil)["PasswordPolicies"].([]any); len(p) != 0 {
		t.Fatalf("visitor's rules: %v", p)
	}

	// Only an administrator with the security policy permission sets them.
	bob.refused("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": policies(8)}, 403, 2011)

	// A Security Admin may, but only the rules and check-ins: any other key
	// in the same request is the Owner's.
	var bobMember string
	st.DB.QueryRow(`SELECT id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='bob')`).Scan(&bobMember)
	// As a sign-in service's group makes one: an administrator without the
	// organization key whose only role is Security Admin.
	alice.ok("PUT", "/permissions/v1/members/"+bobMember+"/roles", J{"Add": []string{"predefined-security-admin"}})
	st.DB.Exec(`UPDATE org_members SET role=2 WHERE id=?`, bobMember)
	bob.ok("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": policies(15, "AtLeastOneNumber", "DisallowCommonPasswords", "DisallowSequences")})
	bob.refused("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": policies(16, "AtLeastOneNumber", "DisallowCommonPasswords", "DisallowSequences"), "ShowName": true}, 403, 2011)
	bob.refused("PUT", "/core/v4/organizations/settings", J{"PasswordReminderEnforced": true, "TwoFactorLockout": true}, 403, 2011)
	bob.ok("PUT", "/core/v4/organizations/settings", J{"PasswordReminderEnforced": true})

	// Loosening them, or no longer enforcing check-ins, asks for the
	// password again; tightening does not.
	st.DB.Exec(`UPDATE session_info SET scope_until=0`)
	for _, weaker := range []J{
		{"PasswordPolicies": policies(12, "AtLeastOneNumber", "DisallowCommonPasswords", "DisallowSequences")},
		{"PasswordPolicies": policies(15, "DisallowCommonPasswords", "DisallowSequences")},
		{"PasswordPolicies": nil},
		{"PasswordReminderEnforced": false},
	} {
		bob.refused("PUT", "/core/v4/organizations/settings", weaker, 403, 9101)
	}
	bob.ok("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": policies(16, "AtLeastOneNumber", "DisallowCommonPasswords", "DisallowSequences", "AtLeastOneSpecialCharacter")})
	bob.ok("PUT", "/core/v4/users/unlock", bob.proof("correct horse"))
	bob.ok("PUT", "/core/v4/organizations/settings", J{"PasswordReminderEnforced": false})
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": policies(14, "AtLeastOneNumber", "DisallowCommonPasswords", "DisallowSequences")})

	// Nonsense is refused, not dropped.
	for _, bad := range []any{
		policies(7), policies(70), "rules", []J{{"PolicyName": "Emoji", "State": 1}},
		[]J{{"PolicyName": "AtLeastOneNumber", "State": 3}},
		[]J{{"PolicyName": "AtLeastOneNumber", "State": 1}, {"PolicyName": "AtLeastOneNumber", "State": 2}},
		[]J{{"PolicyName": "AtLeastXCharacters", "State": 1}},
	} {
		alice.refused("PUT", "/core/v4/organizations/settings", J{"PasswordPolicies": bad}, 422, 2001)
	}

	// A recovery phrase session, which sets a new password, gets them too.
	phrase := setPhrase(t, bob, "/core/v4/settings/mnemonic", bob.proof("correct horse"))
	m := phraseSignIn(t, bob, "bob", phrase)
	if p := m.ok("GET", "/auth/v4/password-policies", nil)["PasswordPolicies"].([]any); len(p) != 6 {
		t.Fatalf("recovery phrase session's rules: %v", p)
	}

	// The rules, run as the apps run them (new RegExp(Regex).test(password)).
	checkRulesInJS(t, rules)
}

// checkRulesInJS runs the rules in Node, when it is installed, against
// passwords that must pass and fail them.
func checkRulesInJS(t *testing.T, rules []any) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Log("node not installed: the expressions were not run")
		return
	}
	cases := map[string]map[string]bool{
		"AtLeastXCharacters":         {"short1!": false, "fourteen chars": true, "thirteen char": false},
		"AtLeastOneNumber":           {"no digits here": false, "one 1 here": true},
		"AtLeastOneSpecialCharacter": {"plain words": false, "with#hash": true, "كلمة مرور": false},
		"DisallowSequences":          {"my 1234 pass": false, "aaaa long": false, "QWERTY flat": false, "xbcde": false, "river stone 1975": true, "zyxw back": false},
		"DisallowCommonPasswords":    {"Password123!": false, "qwerty12": false, "LetMeIn": false, "password river": true, "correct horse": true},
	}
	b, _ := json.Marshal(J{"rules": rules, "cases": cases})
	dir := t.TempDir()
	script := filepath.Join(dir, "check.js")
	os.WriteFile(script, []byte(`
const {rules, cases} = JSON.parse(require('fs').readFileSync(0, 'utf8'));
const bad = [];
for (const r of rules) {
  const re = new RegExp(r.Regex.replace(/^\/|\/$/g, ''));
  for (const [pw, want] of Object.entries(cases[r.PolicyName] || {})) {
    if (re.test(pw) !== want) bad.push(r.PolicyName + ': ' + JSON.stringify(pw) + ' should ' + (want ? 'pass' : 'fail'));
  }
}
console.log(bad.join('\n'));
`), 0o600)
	cmd := exec.Command(node, script)
	cmd.Stdin = strings.NewReader(string(b))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		t.Fatal(s)
	}
}

func TestPasswordCheckIns(t *testing.T) {
	alice, st, _, _ := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	giveOrgKey(t, alice, "correct horse", "Acme")
	bob := signedIn(t, alice, st, "bob", "bob@acme.test")
	inviteIntoOrg(t, alice, bob, "bob@acme.test")

	settings := func() J { return bob.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J) }
	s := settings()
	first, _ := s["NextPasswordReminderTime"].(float64)
	if first == 0 || s["Flags"].(J)["PasswordReminderOptOut"].(float64) != 0 {
		t.Fatalf("defaults: next %v flags %v", s["NextPasswordReminderTime"], s["Flags"])
	}

	// A wrong password is not a check-in; a right one returns the server
	// proof and moves the next one further away.
	bob.refused("POST", "/auth/v4/reminder", bob.proofWith("wrong horse"), 422, 8002)
	if r := bob.ok("POST", "/auth/v4/reminder", bob.proofWith("correct horse")); r["ServerProof"] == "" || r["ServerProof"] == nil {
		t.Fatalf("check-in: %v", r)
	}
	after := settings()["NextPasswordReminderTime"].(float64)
	if after <= first {
		t.Fatalf("next check-in %v not after %v", after, first)
	}
	// "Not now" asks again sooner than that.
	bob.ok("DELETE", "/auth/v4/reminder", nil)
	if snoozed := settings()["NextPasswordReminderTime"].(float64); snoozed >= after {
		t.Fatalf("snoozed %v, after a check-in %v", snoozed, after)
	}

	// A member may turn them off, until the organization requires them.
	bob.ok("PUT", "/core/v4/settings/flags", J{"PasswordReminderOptOut": 1})
	if f := settings()["Flags"].(J)["PasswordReminderOptOut"].(float64); f != 1 {
		t.Fatalf("opted out: %v", f)
	}
	alice.ok("PUT", "/core/v4/organizations/settings", J{"PasswordReminderEnforced": true})
	if f := settings()["Flags"].(J)["PasswordReminderOptOut"].(float64); f != 0 {
		t.Fatalf("required, yet opted out: %v", f)
	}
	bob.refused("PUT", "/core/v4/settings/flags", J{"PasswordReminderOptOut": 1}, 422, 2011)
	// Another flag changed meanwhile keeps the member's own choice for when
	// the organization stops requiring them.
	bob.ok("PUT", "/core/v4/settings/flags", J{"EdmOptOut": 1})
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/settings", J{"PasswordReminderEnforced": false})
	if f := settings()["Flags"].(J); f["PasswordReminderOptOut"].(float64) != 1 || f["EdmOptOut"].(float64) != 1 {
		t.Fatalf("own choice after enforcement: %v", f)
	}
	alice.ok("PUT", "/core/v4/organizations/settings", J{"PasswordReminderEnforced": true})
	bob.ok("PUT", "/core/v4/settings/flags", J{"PasswordReminderOptOut": 0})
	// The server's own schedule keys never reach the apps.
	for k := range settings() {
		if strings.HasPrefix(k, "_") {
			t.Fatalf("internal key %s in the settings", k)
		}
	}
}
