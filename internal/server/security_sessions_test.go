package server_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Regression tests for the sign-in and session review (sec/sessions).

// Wrong second factors count against the account, not only the session:
// someone who knows the password cannot get five fresh guesses by signing
// in again each time.
func TestTwoFactorGuessesLimitedPerAccount(t *testing.T) {
	c, _ := newAlice(t)
	step := totpStep()
	secret, _ := enableTOTP(t, c, step)
	for i := 0; i < 2; i++ {
		l := c.as("", "")
		if status, res := l.login("alice", "correct horse"); status != 200 || !hasScope(res, "twofactor") {
			t.Fatalf("login %d: %d %v", i, status, res)
		}
		for j := 0; j < 5; j++ {
			l.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": "000000"}, 422, 8002)
		}
	}
	l := c.as("", "")
	if status, res := l.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %d %v", status, res)
	}
	// Even the right code is refused until the window ends.
	l.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)}, 422, 2028)
	l.refused("GET", "/core/v4/users", nil, 403, 9101)
}

// The limits hold for guesses sent in parallel too: each is counted
// before it is checked, so at most five per session, and ten per account,
// are ever checked.
func TestTwoFactorGuessesLimitedInParallel(t *testing.T) {
	c, _ := newAlice(t)
	enableTOTP(t, c, totpStep())
	var mu sync.Mutex
	checked := 0
	guess := func(l *client, n int) {
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, res := l.call("POST", "/auth/v4/2fa", J{"TwoFactorCode": "000000"}); res["Code"] == float64(8002) {
					mu.Lock()
					checked++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	}
	l := c.as("", "")
	if status, res := l.login("alice", "correct horse"); status != 200 || !hasScope(res, "twofactor") {
		t.Fatalf("login: %d %v", status, res)
	}
	guess(l, 40)
	if checked > 5 {
		t.Fatalf("%d parallel guesses checked in one session, want at most 5", checked)
	}
	var sessions []*client
	for i := 0; i < 4; i++ {
		l := c.as("", "")
		if status, res := l.login("alice", "correct horse"); status != 200 {
			t.Fatalf("login: %d %v", status, res)
		}
		sessions = append(sessions, l)
	}
	var wg sync.WaitGroup
	for _, l := range sessions {
		wg.Add(1)
		go func() { defer wg.Done(); guess(l, 20) }()
	}
	wg.Wait()
	if checked > 10 {
		t.Fatalf("%d parallel guesses checked on the account, want at most 10", checked)
	}
}

// A fork carries its parent session: once the parent is signed out, or
// ended by a password change elsewhere, nobody can pull a session from it.
func TestForkDiesWithParentSession(t *testing.T) {
	c, _ := newAlice(t)
	anon := c.as("", "")

	sel := c.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
	c.ok("DELETE", "/auth/v4", nil)
	anon.refused("GET", "/auth/v4/sessions/forks/"+sel, nil, 422, 2501)

	// A stolen session's fork does not outlive the password change that
	// ends that session.
	thief := c.as("", "")
	if status, res := thief.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	owner := c.as("", "")
	if status, res := owner.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	sel = thief.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 1})["Selector"].(string)
	owner.ok("PUT", "/core/v4/settings/password", merge(J{"Auth": verifierFor(t, owner, "new horse")}, owner.proof("correct horse")))
	anon.refused("GET", "/auth/v4/sessions/forks/"+sel, nil, 422, 2501)

	// A device-flow fork approved by a session that has ended is gone too.
	start := anon.ok("GET", "/auth/v4/sessions/forks", nil)
	other := c.as("", "")
	if status, res := other.login("alice", "new horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	other.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "cli", "Independent": 1, "UserCode": start["UserCode"]})
	other.ok("DELETE", "/auth/v4", nil)
	anon.refused("GET", "/auth/v4/sessions/forks/"+start["Selector"].(string), nil, 422, 2501)

	// A live parent still forks.
	owner.ok("GET", "/auth/v4/sessions/forks/"+owner.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string), nil)
}

// The recovery phrase signs in without the second factor, so setting one
// from the "locked" scope (password only) must not work for a user who has
// a second factor: that would turn a password and a stolen session into a
// way past it.
func TestPhraseReactivateNeedsSecondFactor(t *testing.T) {
	c, _ := newAlice(t)
	step := totpStep()
	secret, _ := enableTOTP(t, c, step)
	k, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, k, "a phrase")
	body := J{
		"MnemonicUserKeys": []J{{"ID": c.userKeyID(), "PrivateKey": arm}},
		"MnemonicSalt":     salt,
		"MnemonicAuth":     verifierFor(t, c, "a phrase"),
	}
	c.ok("PUT", "/core/v4/users/lock", nil)
	c.ok("PUT", "/core/v4/users/unlock", c.proof("correct horse"))
	c.refused("PUT", "/core/v4/settings/mnemonic/reactivate", body, 403, 9101)
	// With the second factor it works, as the web client retries after 9101.
	c.ok("PUT", "/core/v4/users/password", merge(c.proof("correct horse"), J{"TwoFactorCode": totpAt(t, secret, step+1)}))
	c.ok("PUT", "/core/v4/settings/mnemonic/reactivate", body)
}

// A user who has just given their second factor to sign in is not asked for
// it again to reactivate the phrase: unlocking with the password is enough
// for the next few minutes, as after a re-authentication with both.
func TestPhraseReactivateAfterSignInSecondFactor(t *testing.T) {
	c, _ := newAlice(t)
	step := totpStep()
	secret, _ := enableTOTP(t, c, step)
	l := c.as("", "")
	if status, res := l.login("alice", "correct horse"); status != 200 || !hasScope(res, "twofactor") {
		t.Fatalf("login: %d %v", status, res)
	}
	l.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)})
	k, err := l.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	arm, salt := relock(t, k, "a phrase")
	l.ok("PUT", "/core/v4/users/unlock", l.proof("correct horse"))
	l.ok("PUT", "/core/v4/settings/mnemonic/reactivate", J{
		"MnemonicUserKeys": []J{{"ID": l.userKeyID(), "PrivateKey": arm}},
		"MnemonicSalt":     salt,
		"MnemonicAuth":     verifierFor(t, l, "a phrase"),
	})
}

// POST /auth/info answers an unknown name with fake parameters. They must
// not change across the spellings that name one real account (spaces
// around it, case, name@<this server's domain>), or comparing two
// spellings tells whether the account exists.
func TestAuthInfoFakeSaltFollowsLoginSpellings(t *testing.T) {
	c, _ := newAliceWith(t, server.Config{Domain: "example.test"})
	anon := c.as("", "")
	salt := func(name string) string {
		return anon.ok("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})["Salt"].(string)
	}
	for _, who := range []string{"alice", "nobody"} {
		want := salt(who)
		for _, v := range []string{" " + who, who + " ", "  " + who + "\t", strings.ToUpper(who), who + "@example.test", " " + strings.ToUpper(who) + "@Example.Test "} {
			if got := salt(v); got != want {
				t.Errorf("%q: salt %q, %q has %q", v, got, who, want)
			}
		}
	}
}
