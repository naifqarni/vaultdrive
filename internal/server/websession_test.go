package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"github.com/naifqarni/endtoenddrive/internal/account"
)

// webCall sends a request the way the web client does: through /api, with
// cookies from jar, and with the bearer token only when tok is set.
func webCall(t *testing.T, hc *http.Client, base, method, path, uid, tok string, body any) (int, J) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, base+"/api"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if uid != "" {
		req.Header.Set("x-pm-uid", uid)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := J{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestWebCookieSession(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}

	// 1. Unauthenticated session, moved into cookies.
	status, un := webCall(t, hc, c.base, "POST", "/auth/v4/sessions", "", "", J{})
	if status != 200 || un["UID"] == nil || un["AccessToken"] == nil || un["RefreshToken"] == nil {
		t.Fatalf("auth/v4/sessions: %d %v", status, un)
	}
	unUID := un["UID"].(string)
	if status, out := webCall(t, hc, c.base, "POST", "/auth/v4/cookies", unUID, un["AccessToken"].(string),
		J{"UID": unUID, "RefreshToken": "wrong", "ResponseType": "token", "GrantType": "refresh_token"}); status != 422 {
		t.Fatalf("cookies with a wrong refresh token: %d %v", status, out)
	}
	if status, out := webCall(t, hc, c.base, "POST", "/auth/v4/cookies", unUID, "wrong",
		J{"UID": unUID, "RefreshToken": un["RefreshToken"]}); status != 401 {
		t.Fatalf("cookies with a wrong access token: %d %v", status, out)
	}
	if status, out := webCall(t, hc, c.base, "POST", "/auth/v4/cookies", unUID, un["AccessToken"].(string),
		J{"UID": unUID, "RefreshToken": un["RefreshToken"], "ResponseType": "token", "GrantType": "refresh_token", "State": "x"}); status != 200 || out["UID"] != unUID {
		t.Fatalf("cookies: %d %v", status, out)
	}
	// An unauthenticated session reaches no account data.
	if status, _ := webCall(t, hc, c.base, "GET", "/core/v4/users", unUID, "", nil); status != 401 {
		t.Fatalf("users with an unauthenticated session: %d", status)
	}

	// 2. Sign in over it, then move the signed-in session into cookies.
	status, res := c.login("alice", "correct horse")
	if status != 200 {
		t.Fatalf("login: %v", res)
	}
	uid, access, refresh := res["UID"].(string), res["AccessToken"].(string), res["RefreshToken"].(string)
	if status, out := webCall(t, hc, c.base, "POST", "/auth/v4/cookies", uid, access,
		J{"UID": uid, "RefreshToken": refresh, "ResponseType": "token", "GrantType": "refresh_token", "State": "y"}); status != 200 {
		t.Fatalf("cookies after login: %d %v", status, out)
	}
	var authCookie, refreshCookie *http.Cookie
	for _, ck := range jar.Cookies(mustURL(t, c.base+"/api/auth/refresh")) {
		switch ck.Name {
		case "AUTH-" + uid:
			authCookie = ck
		case "REFRESH-" + uid:
			refreshCookie = ck
		}
	}
	if authCookie == nil || refreshCookie == nil {
		t.Fatal("auth/v4/cookies did not set AUTH- and REFRESH- cookies")
	}
	// The refresh cookie is only sent to the refresh endpoint.
	for _, ck := range jar.Cookies(mustURL(t, c.base+"/api/core/v4/users")) {
		if strings.HasPrefix(ck.Name, "REFRESH-") {
			t.Fatal("refresh cookie sent outside /api/auth/refresh")
		}
	}

	// 3. Cookie plus x-pm-uid is enough.
	if status, out := webCall(t, hc, c.base, "GET", "/core/v4/users", uid, "", nil); status != 200 {
		t.Fatalf("users with the cookie: %d %v", status, out)
	}

	// 4. Refresh through the cookie rotates both cookies.
	status, ref := webCall(t, hc, c.base, "POST", "/auth/refresh", uid, "", J{})
	if status != 200 {
		t.Fatalf("refresh with the cookie: %d %v", status, ref)
	}
	if status, _ := webCall(t, hc, c.base, "GET", "/core/v4/users", uid, "", nil); status != 200 {
		t.Fatal("users after a cookie refresh")
	}
	if status, _ := webCall(t, hc, c.base, "GET", "/core/v4/users", uid, access, nil); status != 401 {
		t.Fatal("the old access token still works after a refresh")
	}

	// 5. Logout clears the cookies.
	if status, out := webCall(t, hc, c.base, "DELETE", "/core/v4/auth", uid, "", nil); status != 200 {
		t.Fatalf("logout: %d %v", status, out)
	}
	if status, _ := webCall(t, hc, c.base, "GET", "/core/v4/users", uid, "", nil); status != 401 {
		t.Fatal("session still valid after logout")
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
