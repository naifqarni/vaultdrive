package server_test

import (
	"net/http"

	"net/http/cookiejar"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Tests of the session model in docs/architecture.md, section 3.

// aliceSession signs alice in and returns her client, the store and the
// sign-in response (with its refresh token).
func aliceSession(t *testing.T) (*client, *store.Store, J) {
	t.Helper()
	c, st, _ := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	status, res := c.login("alice", "correct horse")
	if status != 200 {
		t.Fatalf("login: %v", res)
	}
	return c, st, res
}

func refreshBody(uid, refresh string) J {
	return J{"UID": uid, "RefreshToken": refresh, "GrantType": "refresh_token", "ResponseType": "token"}
}

// Many clients refreshing with the same token at once (tabs, apps sharing a
// cookie) all succeed with the same new pair, and that pair works.
func TestConcurrentRefreshKeepsSessionAlive(t *testing.T) {
	c, _, login := aliceSession(t)
	refresh := login["RefreshToken"].(string)
	const n = 12
	var wg sync.WaitGroup
	results := make([]J, n)
	statuses := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i], results[i] = c.as("", "").call("POST", "/auth/v4/refresh", refreshBody(c.uid, refresh))
		}()
	}
	wg.Wait()
	for i := range n {
		if statuses[i] != 200 {
			t.Fatalf("refresh %d: %d %v", i, statuses[i], results[i])
		}
		if results[i]["AccessToken"] != results[0]["AccessToken"] || results[i]["RefreshToken"] != results[0]["RefreshToken"] {
			t.Fatalf("refresh %d got a different pair", i)
		}
	}
	next := c.as(c.uid, results[0]["AccessToken"].(string))
	next.ok("GET", "/core/v4/users", nil)
	// The new refresh token rotates normally.
	next.ok("POST", "/auth/v4/refresh", refreshBody(c.uid, results[0]["RefreshToken"].(string)))
}

// A client whose refresh response was lost retries with the old token long
// after the grace window; since the new pair was never used, it gets it.
func TestLostRefreshResponseCanBeRetried(t *testing.T) {
	c, st, login := aliceSession(t)
	refresh := login["RefreshToken"].(string)
	first := c.ok("POST", "/auth/v4/refresh", refreshBody(c.uid, refresh))
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET rotated_at=rotated_at-3600 WHERE uid=?`, c.uid); err != nil {
		t.Fatal(err)
	}
	retry := c.ok("POST", "/auth/v4/refresh", refreshBody(c.uid, refresh))
	if retry["RefreshToken"] != first["RefreshToken"] || retry["AccessToken"] != first["AccessToken"] {
		t.Fatal("retry got a different pair")
	}
	// Once the new pair is used, the old refresh token is dead for good,
	// and presenting it ends the session.
	c.as(c.uid, first["AccessToken"].(string)).ok("GET", "/core/v4/users", nil)
	c.as("", "").refused("POST", "/auth/v4/refresh", refreshBody(c.uid, refresh), 422, 10013)
	if status, _ := c.as(c.uid, first["AccessToken"].(string)).call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("session survived refresh-token reuse: %d", status)
	}
}

// A refresh token that was never issued fails without ending the session.
func TestWrongRefreshTokenLeavesSession(t *testing.T) {
	c, _, _ := aliceSession(t)
	c.as("", "").refused("POST", "/auth/v4/refresh", refreshBody(c.uid, "made-up"), 422, 10013)
	c.ok("GET", "/core/v4/users", nil)
}

// A session that has not refreshed for the idle timeout ends.
func TestIdleSessionEnds(t *testing.T) {
	c, st, login := aliceSession(t)
	old := time.Now().Add(-100 * 24 * time.Hour).Unix()
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET created=?, rotated_at=? WHERE uid=?`, old, old, c.uid); err != nil {
		t.Fatal(err)
	}
	c.as("", "").refused("POST", "/auth/v4/refresh", refreshBody(c.uid, login["RefreshToken"].(string)), 422, 10013)
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM sessions WHERE uid=?`, c.uid).Scan(&n)
	if n != 0 {
		t.Fatal("idle session kept")
	}
}

// The apps opened from a session (forks) survive their parent expiring, and
// end with it when the user signs out.
func TestForksOutliveExpiredParent(t *testing.T) {
	parent, st, login := aliceSession(t)
	fork := func() *client {
		sel := parent.ok("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "web-drive", "Independent": 0})["Selector"].(string)
		pulled := parent.as("", "").ok("GET", "/auth/v4/sessions/forks/"+sel, nil)
		return parent.as(pulled["UID"].(string), pulled["AccessToken"].(string))
	}
	child := fork()
	// The parent passes its absolute lifetime and refreshes: it ends alone.
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET created=created-200*86400 WHERE uid=?`, parent.uid); err != nil {
		t.Fatal(err)
	}
	parent.as("", "").refused("POST", "/auth/v4/refresh", refreshBody(parent.uid, login["RefreshToken"].(string)), 422, 10013)
	child.ok("GET", "/core/v4/users", nil)

	// A fresh sign-in: signing out ends the apps opened from it.
	parent = parent.as("", "")
	if status, res := parent.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	child2 := fork()
	parent.ok("DELETE", "/core/v4/auth", nil)
	if status, _ := child2.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("fork after sign-out: %d", status)
	}
	child.ok("GET", "/core/v4/users", nil) // a fork of the earlier sign-in is unaffected
}

// Web apps on one host share the REFRESH- cookie; two tabs refreshing from it
// at once both keep a working session.
func TestConcurrentCookieRefresh(t *testing.T) {
	c, _, login := aliceSession(t)
	jar, _ := cookiejar.New(nil)
	b := &browser{t: t, base: c.base, hc: &http.Client{Jar: jar}, uid: c.uid}
	if status, out := b.call("POST", "/auth/v4/cookies", J{"UID": c.uid, "RefreshToken": login["RefreshToken"], "State": "s", "Persistent": 0},
		map[string]string{"Authorization": "Bearer " + c.tok}); status != 200 {
		t.Fatalf("cookies: %d %v", status, out)
	}
	// Both tabs send the same cookies before either answer arrives.
	req := func() *http.Request {
		r, _ := http.NewRequest("POST", c.base+"/api/auth/refresh", strings.NewReader(`{"UID":"`+c.uid+`"}`))
		r.Header.Set("x-pm-uid", c.uid)
		for _, ck := range jar.Cookies(r.URL) {
			r.AddCookie(ck)
		}
		return r
	}
	r1, r2 := req(), req()
	for _, r := range []*http.Request{r1, r2} {
		resp, err := b.hc.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("cookie refresh: %d", resp.StatusCode)
		}
	}
	if status, out := b.call("GET", "/core/v4/users", nil, nil); status != 200 {
		t.Fatalf("after concurrent cookie refresh: %d %v", status, out)
	}
}

// A session that sends far more than any client does is slowed down with 429
// and Retry-After; other sessions are not affected.
func TestSessionRateLimit(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{SessionRateLimit: 60})
	for _, name := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	limited := 0
	for range 40 {
		req, _ := http.NewRequest("GET", c.base+"/core/v4/users", nil)
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			limited++
			if resp.Header.Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
		}
	}
	if limited == 0 || limited > 15 {
		t.Fatalf("%d of 40 requests limited, want about 10", limited)
	}
	bob := c.as("", "")
	if status, res := bob.login("bob", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bob.ok("GET", "/core/v4/users", nil)
}
