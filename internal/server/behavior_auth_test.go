package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

type authResp struct {
	status int
	header http.Header
	body   J
	raw    []byte
}

func authRaw(t *testing.T, base, method, path string, rawBody []byte, headers map[string]string) authResp {
	t.Helper()
	var rd io.Reader
	if rawBody != nil {
		rd = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if rawBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := J{}
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		out = J{}
	}
	return authResp{status: resp.StatusCode, header: resp.Header, body: out, raw: raw}
}

func authJSON(t *testing.T, base, method, path string, body any, headers map[string]string) authResp {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	return authRaw(t, base, method, path, raw, headers)
}

func authUploadBlock(t *testing.T, url, token string, data []byte) authResp {
	t.Helper()
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fw, err := mw.CreateFormFile("Block", "blob")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", url, buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("pm-storage-token", token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := J{}
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		out = J{}
	}
	return authResp{status: resp.StatusCode, header: resp.Header, body: out, raw: raw}
}

func authWithT(t *testing.T, c *client) *client {
	return &client{t: t, base: c.base, uid: c.uid, tok: c.tok}
}

func authHeaders(c *client) map[string]string {
	return map[string]string{"x-pm-uid": c.uid, "Authorization": "Bearer " + c.tok}
}

func authCreateUser(t *testing.T, st *store.Store, name, password string) {
	t.Helper()
	if _, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte(password), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
}

func authExpireAccess(t *testing.T, st *store.Store, uid string) {
	t.Helper()
	res, err := st.SystemQ("test").Exec(`UPDATE sessions SET access_expires=? WHERE uid=?`, time.Now().Unix()-60, uid)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("expire session %s: rows=%d err=%v", uid, n, err)
	}
}

// authAgeRotation moves a session's last refresh past the grace window and
// marks its current tokens as used, as if time had passed since the refresh.
func authAgeRotation(t *testing.T, st *store.Store, uid string) {
	t.Helper()
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET rotated_at=rotated_at-3600, current_used=1 WHERE uid=?`, uid); err != nil {
		t.Fatal(err)
	}
}

func authSRPChallenge(t *testing.T, base, path, username string) authResp {
	t.Helper()
	return authJSON(t, base, "POST", path, J{"Username": username, "Intent": "Proton"}, nil)
}

func authSRPProofs(t *testing.T, info J, username, password string) (clientEph, clientProof, expectedServerProof string) {
	t.Helper()
	ver, ok := info["Version"].(float64)
	if !ok {
		t.Fatalf("missing numeric Version in SRP info: %v", info)
	}
	salt, _ := info["Salt"].(string)
	mod, _ := info["Modulus"].(string)
	se, _ := info["ServerEphemeral"].(string)
	auth, err := srp.NewAuth(int(ver), username, []byte(password), salt, mod, se)
	if err != nil {
		t.Fatal(err)
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		base64.StdEncoding.EncodeToString(proofs.ClientProof),
		base64.StdEncoding.EncodeToString(proofs.ExpectedServerProof)
}

func authCheckErrorEnvelope(t *testing.T, r authResp) {
	t.Helper()
	if ct := r.header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want %q (body: %s)", ct, "application/json", r.raw)
	}
	if _, ok := r.body["Code"].(float64); !ok {
		t.Errorf("missing numeric Code in error body: %s", r.raw)
	}
	if msg, ok := r.body["Error"].(string); !ok || msg == "" {
		t.Errorf("missing or empty Error in error body: %s", r.raw)
	}
}

func authCheckRetryAfterInt(t *testing.T, r authResp) int {
	t.Helper()
	ra := r.header.Get("Retry-After")
	if ra == "" {
		t.Fatalf("missing Retry-After header (status %d, body %s)", r.status, r.raw)
	}
	n, err := strconv.Atoi(ra)
	if err != nil || n <= 0 || strconv.Itoa(n) != ra {
		t.Fatalf("Retry-After = %q, want positive whole seconds", ra)
	}
	return n
}

// Rule 3.1: Session is x-pm-uid plus Authorization: Bearer <AccessToken>,
// together with x-pm-appversion; missing or mismatched headers return 401.
func TestBehavior3_1_SessionHeaders(t *testing.T) {
	alice, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")
	authCreateUser(t, st, "bob", "password bob")
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("alice login: %d %v", status, res)
	}
	alice2 := newLogin(t, alice)
	bob := alice.as("", "")
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("bob login: %d %v", status, res)
	}

	t.Run("valid_headers_with_appversion", func(t *testing.T) {
		versions := []string{"web-drive@5.0.0", "windows-drive@1.0.0", "android-drive@2.0.0", "custom-client@0.0.1"}
		for _, path := range []string{"/core/v4/users", "/drive/volumes"} {
			for _, ver := range versions {
				hdrs := map[string]string{
					"x-pm-uid":        alice.uid,
					"Authorization":   "Bearer " + alice.tok,
					"x-pm-appversion": ver,
				}
				r := authJSON(t, alice.base, "GET", path, nil, hdrs)
				if r.status != http.StatusOK || code(r.body) != 1000 {
					t.Fatalf("GET %s with appversion %q: status %d body %s", path, ver, r.status, r.raw)
				}
				if c := code(r.body); c == 5002 || c == 5003 {
					t.Fatalf("GET %s rejected appversion %q with code %v", path, ver, c)
				}
			}
		}
	})

	t.Run("missing_or_mismatched_headers_return_401", func(t *testing.T) {
		cases := []struct {
			name    string
			headers map[string]string
		}{
			{"no_headers", nil},
			{"missing_uid", map[string]string{"Authorization": "Bearer " + alice.tok}},
			{"missing_authorization", map[string]string{"x-pm-uid": alice.uid}},
			{"empty_uid", map[string]string{"x-pm-uid": "", "Authorization": "Bearer " + alice.tok}},
			{"empty_bearer_token", map[string]string{"x-pm-uid": alice.uid, "Authorization": "Bearer "}},
			{"bare_bearer_keyword", map[string]string{"x-pm-uid": alice.uid, "Authorization": "Bearer"}},
			{"wrong_scheme_basic", map[string]string{"x-pm-uid": alice.uid, "Authorization": "Basic " + alice.tok}},
			{"wrong_scheme_lowercase", map[string]string{"x-pm-uid": alice.uid, "Authorization": "bearer " + alice.tok}},
			{"missing_scheme", map[string]string{"x-pm-uid": alice.uid, "Authorization": alice.tok}},
			{"wrong_token", map[string]string{"x-pm-uid": alice.uid, "Authorization": "Bearer wrong-token"}},
			{"unknown_uid", map[string]string{"x-pm-uid": "unknown-uid", "Authorization": "Bearer " + alice.tok}},
			{"same_user_other_session_token", map[string]string{"x-pm-uid": alice.uid, "Authorization": "Bearer " + alice2.tok}},
			{"other_user_token", map[string]string{"x-pm-uid": alice.uid, "Authorization": "Bearer " + bob.tok}},
		}
		for _, path := range []string{"/core/v4/users", "/drive/volumes"} {
			for _, tc := range cases {
				r := authJSON(t, alice.base, "GET", path, nil, tc.headers)
				if r.status != http.StatusUnauthorized {
					t.Errorf("GET %s (%s): status %d, want 401 (body %s)", path, tc.name, r.status, r.raw)
				}
			}
		}
	})

	t.Run("api_prefix_uses_same_session_headers", func(t *testing.T) {
		for _, path := range []string{"/api/core/v4/users", "/api/drive/volumes"} {
			if r := authJSON(t, alice.base, "GET", path, nil, nil); r.status != http.StatusUnauthorized {
				t.Errorf("GET %s without headers: status %d, want 401", path, r.status)
			}
			r := authJSON(t, alice.base, "GET", path, nil, map[string]string{
				"x-pm-uid":        alice.uid,
				"Authorization":   "Bearer " + alice.tok,
				"x-pm-appversion": "web-drive@5.0.0",
			})
			if r.status != http.StatusOK || code(r.body) != 1000 {
				t.Errorf("GET %s with headers: status %d body %s", path, r.status, r.raw)
			}
		}
	})
}

// Rule 3.2: HTTP 401 means "access token expired" and nothing else; clients
// refresh and replay on 401, and permission errors must never return 401.
func TestBehavior3_2_401OnlyForExpiredAccessToken(t *testing.T) {
	alice, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")
	authCreateUser(t, st, "bob", "correct horse")
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("alice login: %d %v", status, res)
	}
	v, root := alice.bootstrap()
	sub := alice.folder(v, root, "sub")
	bob := alice.as("", "")
	if status, res := bob.login("bob", "correct horse"); status != 200 {
		t.Fatalf("bob login: %d %v", status, res)
	}

	t.Run("expired_access_token_returns_401_and_refresh_repairs", func(t *testing.T) {
		s := &client{t: t, base: alice.base}
		status, loginRes := s.login("alice", "correct horse")
		if status != http.StatusOK {
			t.Fatalf("login: %d %v", status, loginRes)
		}
		s.ok("GET", "/core/v4/users", nil)
		authExpireAccess(t, st, s.uid)
		for _, path := range []string{"/core/v4/users", "/drive/volumes"} {
			if stCode, res := s.call("GET", path, nil); stCode != http.StatusUnauthorized {
				t.Fatalf("GET %s with expired token: status %d, want 401 (body %v)", path, stCode, res)
			}
		}
		ref := s.as("", "").ok("POST", "/auth/v4/refresh", J{"UID": s.uid, "RefreshToken": loginRes["RefreshToken"], "GrantType": "refresh_token"})
		s.tok = ref["AccessToken"].(string)
		s.ok("GET", "/core/v4/users", nil)
		s.ok("GET", "/drive/volumes", nil)
	})

	t.Run("permission_and_ownership_errors_never_401", func(t *testing.T) {
		b := authWithT(t, bob)
		cases := []struct {
			method string
			path   string
			body   any
		}{
			{"GET", "/drive/volumes/" + v, nil},
			{"POST", "/drive/v2/volumes/" + v + "/links", J{"LinkIDs": []string{sub}}},
			{"GET", "/drive/v2/volumes/" + v + "/folders/" + root + "/children", nil},
			{"POST", "/drive/v2/volumes/" + v + "/folders", J{
				"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk",
				"NodePassphrase": "p", "NodePassphraseSignature": "s", "Name": "enc:x", "Hash": "hash:x",
			}},
			{"DELETE", "/auth/v4/sessions/" + alice.uid, nil},
		}
		for _, tc := range cases {
			stCode, res := b.call(tc.method, tc.path, tc.body)
			if stCode == http.StatusUnauthorized {
				t.Errorf("%s %s returned 401 for cross-user access (body %v); rule 3.2 forbids 401 for permission errors", tc.method, tc.path, res)
			}
			if stCode != http.StatusUnprocessableEntity {
				t.Errorf("%s %s: status %d, want 422 (body %v)", tc.method, tc.path, stCode, res)
			}
		} // Bob's revoke left Alice's session alone.
		authWithT(t, alice).ok("GET", "/core/v4/users", nil)
	})

	t.Run("missing_password_scope_never_401", func(t *testing.T) {
		a := authWithT(t, alice)
		st1, res1 := a.call("PUT", "/core/v4/settings/email", J{"Email": "recovery@example.test"})
		if st1 == http.StatusUnauthorized || st1 != http.StatusForbidden || code(res1) != 9101 {
			t.Errorf("PUT /core/v4/settings/email without password scope: status %d body %v, want 403 / 9101", st1, res1)
		}
		st2, res2 := a.call("PUT", "/core/v4/settings/password", J{"Auth": verifierFor(t, a, "new horse")})
		if st2 == http.StatusUnauthorized || st2 != http.StatusForbidden || code(res2) != 9101 {
			t.Errorf("PUT /core/v4/settings/password without password scope: status %d body %v, want 403 / 9101", st2, res2)
		}
	})

	t.Run("twofactor_limited_session_never_401", func(t *testing.T) {
		b := authWithT(t, bob)
		step := totpStep()
		enableTOTP(t, b, step-1)
		limited := b.as("", "")
		stLogin, res := limited.login("bob", "correct horse")
		if stLogin != http.StatusOK || !hasScope(res, "twofactor") {
			t.Fatalf("2FA login: %d %v", stLogin, res)
		}
		for _, path := range []string{"/core/v4/users", "/drive/volumes"} {
			stCode, body := limited.call("GET", path, nil)
			if stCode == http.StatusUnauthorized {
				t.Errorf("GET %s on 2FA-limited session returned 401 (body %v); rule 3.2 forbids 401 for scope/permission errors", path, body)
			}
			if stCode != http.StatusForbidden || code(body) != 9101 {
				t.Errorf("GET %s on 2FA-limited session: status %d body %v, want 403 / 9101", path, stCode, body)
			}
		}
	})
}

// Rule 3.3: POST auth/v4/refresh returns 400 or 422 only when the refresh token
// is invalid, and rotates both AccessToken and RefreshToken under the same UID.
func TestBehavior3_3_RefreshRotationAndErrors(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")

	t.Run("rotates_both_tokens_under_same_uid", func(t *testing.T) {
		a := authWithT(t, c).as("", "")
		stLogin, loginRes := a.login("alice", "correct horse")
		if stLogin != http.StatusOK {
			t.Fatalf("login: %d %v", stLogin, loginRes)
		}
		uid := loginRes["UID"].(string)
		access1 := loginRes["AccessToken"].(string)
		refresh1 := loginRes["RefreshToken"].(string)

		r1 := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": uid, "RefreshToken": refresh1, "GrantType": "refresh_token"}, nil)
		if r1.status != http.StatusOK || code(r1.body) != 1000 {
			t.Fatalf("refresh 1: status %d body %s", r1.status, r1.raw)
		}
		if r1.body["UID"] != uid {
			t.Fatalf("refresh 1 changed UID: got %v, want %q", r1.body["UID"], uid)
		}
		if r1.body["TokenType"] != "Bearer" {
			t.Errorf("TokenType = %v, want Bearer", r1.body["TokenType"])
		}
		if exp, ok := r1.body["ExpiresIn"].(float64); !ok || exp <= 0 {
			t.Errorf("ExpiresIn = %v, want > 0", r1.body["ExpiresIn"])
		}
		access2, _ := r1.body["AccessToken"].(string)
		refresh2, _ := r1.body["RefreshToken"].(string)
		if access2 == "" || access2 == access1 {
			t.Fatalf("AccessToken did not rotate: old=%q new=%q", access1, access2)
		}
		if refresh2 == "" || refresh2 == refresh1 {
			t.Fatalf("RefreshToken did not rotate: old=%q new=%q", refresh1, refresh2)
		}

		// Within the grace window the old access token still works, and a
		// concurrent refresh with the old refresh token gets the same pair.
		a.as(uid, access2).ok("GET", "/core/v4/users", nil)
		a.as(uid, access1).ok("GET", "/core/v4/users", nil)
		rAgain := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": uid, "RefreshToken": refresh1, "GrantType": "refresh_token"}, nil)
		if rAgain.status != http.StatusOK || rAgain.body["AccessToken"] != access2 || rAgain.body["RefreshToken"] != refresh2 {
			t.Fatalf("concurrent refresh in the grace window: status %d body %s", rAgain.status, rAgain.raw)
		}
		// After the window the old access token fails.
		authAgeRotation(t, st, uid)
		if stOld, _ := a.as(uid, access1).call("GET", "/core/v4/users", nil); stOld != http.StatusUnauthorized {
			t.Errorf("old AccessToken after the grace window: status %d, want 401", stOld)
		}

		// A second consecutive refresh rotates again under the same UID.
		r2 := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": uid, "RefreshToken": refresh2, "GrantType": "refresh_token"}, nil)
		if r2.status != http.StatusOK || r2.body["UID"] != uid {
			t.Fatalf("refresh 2: status %d body %s", r2.status, r2.raw)
		}
		access3, _ := r2.body["AccessToken"].(string)
		refresh3, _ := r2.body["RefreshToken"].(string)
		if access3 == "" || access3 == access2 || refresh3 == "" || refresh3 == refresh2 {
			t.Fatalf("second refresh did not rotate both tokens: %s", r2.raw)
		}
		a.as(uid, access3).ok("GET", "/core/v4/users", nil)
		authAgeRotation(t, st, uid)
		if stOld2, _ := a.as(uid, access2).call("GET", "/core/v4/users", nil); stOld2 != http.StatusUnauthorized {
			t.Errorf("previous AccessToken after second refresh: status %d, want 401", stOld2)
		}

		// The previous refresh token presented after its window is a copy:
		// it fails with 10013 and ends the session.
		rOld := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": uid, "RefreshToken": refresh2, "GrantType": "refresh_token"}, nil)
		if rOld.status != http.StatusBadRequest && rOld.status != http.StatusUnprocessableEntity {
			t.Errorf("reused RefreshToken: status %d, want 400 or 422 (body %s)", rOld.status, rOld.raw)
		}
		if code(rOld.body) != 10013 {
			t.Errorf("reused RefreshToken: code %v, want 10013 (body %s)", rOld.body["Code"], rOld.raw)
		}
		if stNew, _ := a.as(uid, access3).call("GET", "/core/v4/users", nil); stNew != http.StatusUnauthorized {
			t.Errorf("session after refresh-token reuse: status %d, want 401", stNew)
		}
	})

	t.Run("uid_from_header_and_expired_bearer_accepted", func(t *testing.T) {
		s := authWithT(t, c).as("", "")
		stLogin, loginRes := s.login("alice", "correct horse")
		if stLogin != http.StatusOK {
			t.Fatalf("login: %d %v", stLogin, loginRes)
		}
		authExpireAccess(t, st, s.uid)
		r := authJSON(t, c.base, "POST", "/auth/v4/refresh",
			J{"RefreshToken": loginRes["RefreshToken"], "GrantType": "refresh_token"},
			map[string]string{"x-pm-uid": s.uid, "Authorization": "Bearer " + s.tok})
		if r.status != http.StatusOK || r.body["UID"] != s.uid {
			t.Fatalf("refresh with x-pm-uid header and expired bearer: status %d body %s", r.status, r.raw)
		}
		s.as(s.uid, r.body["AccessToken"].(string)).ok("GET", "/core/v4/users", nil)
	})

	t.Run("refresh_route_aliases", func(t *testing.T) {
		for _, path := range []string{"/core/v4/auth/refresh", "/auth/refresh"} {
			s := authWithT(t, c).as("", "")
			stLogin, loginRes := s.login("alice", "correct horse")
			if stLogin != http.StatusOK {
				t.Fatalf("login: %d %v", stLogin, loginRes)
			}
			r := authJSON(t, c.base, "POST", path, J{"UID": s.uid, "RefreshToken": loginRes["RefreshToken"], "GrantType": "refresh_token"}, nil)
			if r.status != http.StatusOK || r.body["UID"] != s.uid || r.body["AccessToken"] == s.tok || r.body["RefreshToken"] == loginRes["RefreshToken"] {
				t.Fatalf("POST %s: status %d body %s", path, r.status, r.raw)
			}
			s.as(s.uid, r.body["AccessToken"].(string)).ok("GET", "/core/v4/users", nil)
		}
	})

	t.Run("invalid_refresh_returns_400_or_422", func(t *testing.T) {
		a := authWithT(t, c)
		s1 := a.as("", "")
		st1, l1 := s1.login("alice", "correct horse")
		if st1 != http.StatusOK {
			t.Fatalf("login s1: %d %v", st1, l1)
		}
		s2 := a.as("", "")
		st2, l2 := s2.login("alice", "correct horse")
		if st2 != http.StatusOK {
			t.Fatalf("login s2: %d %v", st2, l2)
		}
		s3 := a.as("", "")
		st3, l3 := s3.login("alice", "correct horse")
		if st3 != http.StatusOK {
			t.Fatalf("login s3: %d %v", st3, l3)
		}
		s2.ok("DELETE", "/auth/v4", nil)
		s1.ok("DELETE", "/auth/v4/sessions/"+s3.uid, nil)

		cases := []struct {
			name string
			body J
		}{
			{"wrong_refresh_token", J{"UID": s1.uid, "RefreshToken": "not-a-valid-token"}},
			{"unknown_uid", J{"UID": "unknown-uid", "RefreshToken": l1["RefreshToken"]}},
			{"empty_refresh_token", J{"UID": s1.uid, "RefreshToken": ""}},
			{"logged_out_session", J{"UID": s2.uid, "RefreshToken": l2["RefreshToken"]}},
			{"revoked_session", J{"UID": s3.uid, "RefreshToken": l3["RefreshToken"]}},
		}
		for _, tc := range cases {
			r := authJSON(t, c.base, "POST", "/auth/v4/refresh", tc.body, nil)
			if r.status != http.StatusBadRequest && r.status != http.StatusUnprocessableEntity {
				t.Errorf("%s: status %d, want 400 or 422 (body %s)", tc.name, r.status, r.raw)
			}
			authCheckErrorEnvelope(t, r)
			if code(r.body) != 10013 {
				t.Errorf("%s: code %v, want 10013 (body %s)", tc.name, r.body["Code"], r.raw)
			}
		}
		// A failed refresh attempt with a wrong token must not break s1's real token.
		r := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": s1.uid, "RefreshToken": l1["RefreshToken"]}, nil)
		if r.status != http.StatusOK || r.body["UID"] != s1.uid {
			t.Fatalf("live session refresh after bogus attempt failed: %d %s", r.status, r.raw)
		}
	})
}

// Rule 3.4: Access-token expiry must not drop the session; the refresh token
// stays valid so clients can repair the 401 and resume without logging in again.
func TestBehavior3_4_AccessTokenExpiryKeepsSession(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")
	stLogin, loginRes := c.login("alice", "correct horse")
	if stLogin != http.StatusOK {
		t.Fatalf("login: %d %v", stLogin, loginRes)
	}
	v, root := c.bootstrap()
	folderID := c.folder(v, root, "persisted")

	uid := loginRes["UID"].(string)
	access := loginRes["AccessToken"].(string)
	refresh := loginRes["RefreshToken"].(string)

	// Expire the access token and hit multiple 401s (as concurrent requests do).
	authExpireAccess(t, st, uid)
	expired := &client{t: t, base: c.base, uid: uid, tok: access}
	for _, path := range []string{"/core/v4/users", "/drive/volumes", "/drive/v2/volumes/" + v + "/folders/" + root + "/children"} {
		if stCode, res := expired.call("GET", path, nil); stCode != http.StatusUnauthorized {
			t.Fatalf("GET %s with expired access token: status %d, want 401 (body %v)", path, stCode, res)
		}
	}

	// Repair with only UID + RefreshToken (no new SRP login) and resume Drive calls.
	r1 := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": uid, "RefreshToken": refresh, "GrantType": "refresh_token"}, nil)
	if r1.status != http.StatusOK || r1.body["UID"] != uid {
		t.Fatalf("refresh after expiry: status %d body %s", r1.status, r1.raw)
	}
	resumed := &client{t: t, base: c.base, uid: uid, tok: r1.body["AccessToken"].(string)}
	resumed.ok("GET", "/core/v4/users", nil)
	if my := resumed.ok("GET", "/drive/v2/shares/my-files", nil); my["Volume"].(J)["VolumeID"] != v {
		t.Fatalf("my-files after resume: %v", my)
	}
	if kids := resumed.children(v, root); len(kids) != 1 || kids[0] != folderID {
		t.Fatalf("children after resume: %v", kids)
	}

	// A second expiry + refresh cycle continues working without re-login.
	authExpireAccess(t, st, uid)
	if stCode, _ := resumed.call("GET", "/core/v4/users", nil); stCode != http.StatusUnauthorized {
		t.Fatalf("second expiry: status %d, want 401", stCode)
	}
	r2 := authJSON(t, c.base, "POST", "/auth/v4/refresh", J{"UID": uid, "RefreshToken": r1.body["RefreshToken"], "GrantType": "refresh_token"}, nil)
	if r2.status != http.StatusOK || r2.body["UID"] != uid {
		t.Fatalf("second refresh after expiry: status %d body %s", r2.status, r2.raw)
	}
	resumed.as(uid, r2.body["AccessToken"].(string)).ok("GET", "/core/v4/users", nil)
}

// Rule 3.5: SRP login uses POST auth/v4/info (Version 4, signed Modulus,
// ServerEphemeral, Salt, SRPSession) then POST auth/v4 with a single-use SRP
// session and byte-for-byte checked ServerProof; unknown user or bad proof is 401.
func TestBehavior3_5_SRPLoginFlowAndProof(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")

	t.Run("info_shape_and_valid_handshake", func(t *testing.T) {
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK || code(info.body) != 1000 {
			t.Fatalf("POST /auth/v4/info: status %d body %s", info.status, info.raw)
		}
		if info.body["Version"] != float64(4) {
			t.Fatalf("Version = %v, want 4", info.body["Version"])
		}
		if mod, _ := info.body["Modulus"].(string); !strings.Contains(mod, "BEGIN PGP SIGNED MESSAGE") {
			t.Fatalf("Modulus is not PGP signed: %q", mod)
		}
		if saltStr, _ := info.body["Salt"].(string); saltStr == "" {
			t.Fatal("missing Salt")
		} else if raw, err := base64.StdEncoding.DecodeString(saltStr); err != nil || len(raw) == 0 {
			t.Fatalf("invalid base64 Salt %q: %v", saltStr, err)
		}
		if seStr, _ := info.body["ServerEphemeral"].(string); seStr == "" {
			t.Fatal("missing ServerEphemeral")
		} else if raw, err := base64.StdEncoding.DecodeString(seStr); err != nil || len(raw) == 0 {
			t.Fatalf("invalid base64 ServerEphemeral %q: %v", seStr, err)
		}
		sessID, _ := info.body["SRPSession"].(string)
		if sessID == "" {
			t.Fatal("missing SRPSession")
		}

		eph, proof, wantProof := authSRPProofs(t, info.body, "alice", "correct horse")
		res := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "alice", "SRPSession": sessID,
			"ClientEphemeral": eph, "ClientProof": proof,
		}, nil)
		if res.status != http.StatusOK || code(res.body) != 1000 {
			t.Fatalf("POST /auth/v4: status %d body %s", res.status, res.raw)
		}
		gotProof, _ := res.body["ServerProof"].(string)
		gotRaw, err1 := base64.StdEncoding.DecodeString(gotProof)
		wantRaw, err2 := base64.StdEncoding.DecodeString(wantProof)
		if err1 != nil || err2 != nil || gotProof != wantProof || !bytes.Equal(gotRaw, wantRaw) {
			t.Fatalf("ServerProof mismatch: got %q, want %q", gotProof, wantProof)
		}
		(&client{t: t, base: c.base, uid: res.body["UID"].(string), tok: res.body["AccessToken"].(string)}).ok("GET", "/core/v4/users", nil)

		// Email login via /core/v4/auth/info and /core/v4/auth also checks ServerProof.
		info2 := authSRPChallenge(t, c.base, "/core/v4/auth/info", "alice@example.test")
		if info2.status != http.StatusOK {
			t.Fatalf("POST /core/v4/auth/info: status %d body %s", info2.status, info2.raw)
		}
		eph2, proof2, want2 := authSRPProofs(t, info2.body, "alice@example.test", "correct horse")
		res2 := authJSON(t, c.base, "POST", "/core/v4/auth", J{
			"Username": "alice@example.test", "SRPSession": info2.body["SRPSession"],
			"ClientEphemeral": eph2, "ClientProof": proof2,
		}, nil)
		if res2.status != http.StatusOK || res2.body["ServerProof"] != want2 {
			t.Fatalf("email login via /core/v4/auth: status %d body %s", res2.status, res2.raw)
		}
	})

	t.Run("srp_session_single_use_after_success", func(t *testing.T) {
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK {
			t.Fatalf("info: %d %s", info.status, info.raw)
		}
		eph, proof, _ := authSRPProofs(t, info.body, "alice", "correct horse")
		payload := J{"Username": "alice", "SRPSession": info.body["SRPSession"], "ClientEphemeral": eph, "ClientProof": proof}
		if r1 := authJSON(t, c.base, "POST", "/auth/v4", payload, nil); r1.status != http.StatusOK {
			t.Fatalf("first use of SRPSession failed: %d %s", r1.status, r1.raw)
		}
		if r2 := authJSON(t, c.base, "POST", "/auth/v4", payload, nil); r2.status == http.StatusOK {
			t.Fatalf("replayed SRPSession succeeded: %d %s", r2.status, r2.raw)
		}
	})

	t.Run("srp_session_single_use_after_failure", func(t *testing.T) {
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK {
			t.Fatalf("info: %d %s", info.status, info.raw)
		}
		goodEph, goodProof, _ := authSRPProofs(t, info.body, "alice", "correct horse")
		badEph, badProof, _ := authSRPProofs(t, info.body, "alice", "wrong password")
		if r1 := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "alice", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": badEph, "ClientProof": badProof,
		}, nil); r1.status == http.StatusOK {
			t.Fatal("bad proof succeeded")
		}
		if r2 := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "alice", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": goodEph, "ClientProof": goodProof,
		}, nil); r2.status == http.StatusOK {
			t.Fatalf("SRPSession survived a failed proof attempt: %d %s", r2.status, r2.raw)
		}
	})

	t.Run("srp_session_bound_to_username", func(t *testing.T) {
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK {
			t.Fatalf("info: %d %s", info.status, info.raw)
		}
		eph, proof, _ := authSRPProofs(t, info.body, "alice", "correct horse")
		if r := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "other", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": eph, "ClientProof": proof,
		}, nil); r.status == http.StatusOK {
			t.Fatalf("SRPSession accepted for another username: %d %s", r.status, r.raw)
		}
	})

	t.Run("bad_proof_is_wrong_credentials", func(t *testing.T) {
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK {
			t.Fatalf("info: %d %s", info.status, info.raw)
		}
		eph, proof, _ := authSRPProofs(t, info.body, "alice", "wrong password")
		r := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "alice", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": eph, "ClientProof": proof,
		}, nil)
		// Rule 3.5 says 401 (from the go-proton-api mock); the real service and
		// the server answer 422 with 8002, which every client treats as wrong credentials.
		if r.status != http.StatusUnprocessableEntity || code(r.body) != 8002 {
			t.Fatalf("bad SRP proof: status %d (body %s), want 422 / 8002", r.status, r.raw)
		}
	})

	t.Run("unknown_user_is_wrong_credentials", func(t *testing.T) {
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "nobody")
		if info.status != http.StatusOK || info.body["Version"] != float64(4) {
			t.Fatalf("info for unknown user: %d %s", info.status, info.raw)
		}
		eph, proof, _ := authSRPProofs(t, info.body, "nobody", "whatever")
		r := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "nobody", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": eph, "ClientProof": proof,
		}, nil)
		// Rule 3.5 says 401 (from the go-proton-api mock); the real service and
		// the server answer 422 with 8002, which every client treats as wrong credentials.
		if r.status != http.StatusUnprocessableEntity || code(r.body) != 8002 {
			t.Fatalf("unknown user login: status %d (body %s), want 422 / 8002", r.status, r.raw)
		}
	})
}

// Rule 3.6: Login returns PasswordMode 1, 2FA.Enabled 0 (bitmask: 1 TOTP,
// 2 FIDO2), session scopes contain "drive", and User.Delinquent is 0.
func TestBehavior3_6_PasswordMode2FAScopesAndDelinquent(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")
	stLogin, loginRes := c.login("alice", "correct horse")
	if stLogin != http.StatusOK {
		t.Fatalf("login: %d %v", stLogin, loginRes)
	}

	t.Run("default_login_fields", func(t *testing.T) {
		if loginRes["PasswordMode"] != float64(1) {
			t.Errorf("PasswordMode = %v, want 1", loginRes["PasswordMode"])
		}
		tf, ok := loginRes["2FA"].(J)
		if !ok || tf["Enabled"] != float64(0) {
			t.Errorf("2FA = %v, want object with Enabled=0", loginRes["2FA"])
		}
		if _, ok := loginRes["Scopes"].([]any); !ok || !hasScope(loginRes, "drive") {
			t.Errorf("Scopes = %v, want slice containing \"drive\"", loginRes["Scopes"])
		}
		if scopeStr, _ := loginRes["Scope"].(string); !slices.Contains(strings.Fields(scopeStr), "drive") {
			t.Errorf("Scope = %q, want \"drive\" token", scopeStr)
		}
	})

	t.Run("scopes_endpoint_and_refresh_include_drive", func(t *testing.T) {
		a := authWithT(t, c)
		for _, path := range []string{"/auth/v4/scopes", "/core/v4/auth/scopes"} {
			s := a.ok("GET", path, nil)
			if _, ok := s["Scopes"].([]any); !ok || !hasScope(s, "drive") {
				t.Errorf("GET %s: Scopes = %v, want \"drive\"", path, s["Scopes"])
			}
		}
		fresh := a.as("", "")
		st2, l2 := fresh.login("alice", "correct horse")
		if st2 != http.StatusOK {
			t.Fatalf("fresh login: %d %v", st2, l2)
		}
		ref := fresh.as("", "").ok("POST", "/auth/v4/refresh", J{"UID": fresh.uid, "RefreshToken": l2["RefreshToken"], "GrantType": "refresh_token"})
		if _, ok := ref["Scopes"].([]any); !ok || !hasScope(ref, "drive") {
			t.Errorf("refresh Scopes = %v, want \"drive\"", ref["Scopes"])
		}
		if scopeStr, _ := ref["Scope"].(string); !slices.Contains(strings.Fields(scopeStr), "drive") {
			t.Errorf("refresh Scope = %q, want \"drive\" token", scopeStr)
		}
	})

	t.Run("user_delinquent_and_settings_defaults", func(t *testing.T) {
		a := authWithT(t, c)
		user := a.ok("GET", "/core/v4/users", nil)["User"].(J)
		if user["Delinquent"] != float64(0) {
			t.Errorf("User.Delinquent = %v, want 0 (3 and 4 block Windows)", user["Delinquent"])
		}
		settings := a.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)
		if settings["Password"].(J)["Mode"] != float64(1) {
			t.Errorf("UserSettings.Password.Mode = %v, want 1", settings["Password"].(J)["Mode"])
		}
		if settings["2FA"].(J)["Enabled"] != float64(0) {
			t.Errorf("UserSettings.2FA.Enabled = %v, want 0", settings["2FA"].(J)["Enabled"])
		}
	})

	t.Run("twofa_bitmask_totp", func(t *testing.T) {
		a := authWithT(t, c)
		step := totpStep()
		secret, _ := enableTOTP(t, a, step-1)
		if v := a.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)["TOTP"]; v != float64(1) {
			t.Errorf("UserSettings.TOTP with TOTP on = %v, want 1", v)
		}
		l := a.as("", "")
		st2, res := l.login("alice", "correct horse")
		if st2 != http.StatusOK {
			t.Fatalf("login with TOTP: %d %v", st2, res)
		}
		if tf, ok := res["2FA"].(J); !ok || tf["Enabled"] != float64(1) {
			t.Fatalf("2FA.Enabled with TOTP = %v, want 1", res["2FA"])
		}
		if _, ok := res["Scopes"].([]any); !ok || !hasScope(res, "twofactor") || hasScope(res, "drive") {
			t.Fatalf("Scopes before completing 2FA = %v, want only twofactor", res["Scopes"])
		}
		after := l.ok("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step)})
		if _, ok := after["Scopes"].([]any); !ok || !hasScope(after, "drive") {
			t.Fatalf("Scopes after completing 2FA = %v, want \"drive\"", after["Scopes"])
		}
	})
}

// Rule 3.7: GET core/v4/keys/salts must work right after password login so
// clients can derive the key passphrase immediately.
func TestBehavior3_7_KeySaltsAfterPasswordLogin(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")

	t.Run("unauthenticated_rejected", func(t *testing.T) {
		if r := authJSON(t, c.base, "GET", "/core/v4/keys/salts", nil, nil); r.status != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET /core/v4/keys/salts: status %d, want 401", r.status)
		}
	})

	t.Run("immediate_after_login_and_unlocks_key", func(t *testing.T) {
		a := authWithT(t, c).as("", "")
		stLogin, loginRes := a.login("alice", "correct horse")
		if stLogin != http.StatusOK {
			t.Fatalf("login: %d %v", stLogin, loginRes)
		}

		// Very first authenticated call after login: fetch key salts.
		res := a.ok("GET", "/core/v4/keys/salts", nil)
		salts, ok := res["KeySalts"].([]any)
		if !ok || len(salts) == 0 {
			t.Fatalf("KeySalts = %v, want non-empty array", res["KeySalts"])
		}
		entry, ok := salts[0].(J)
		if !ok {
			t.Fatalf("KeySalts[0] = %T, want object", salts[0])
		}
		saltID, _ := entry["ID"].(string)
		saltB64, _ := entry["KeySalt"].(string)
		if saltID == "" || saltB64 == "" {
			t.Fatalf("incomplete KeySalts[0]: %v", entry)
		}
		rawSalt, err := base64.StdEncoding.DecodeString(saltB64)
		if err != nil || len(rawSalt) != 16 {
			t.Fatalf("KeySalt %q: err=%v len=%d, want 16 decoded bytes", saltB64, err, len(rawSalt))
		}

		// The returned salt must match the user key ID and unlock the user key.
		pass, err := account.KeyPassphrase([]byte("correct horse"), rawSalt)
		if err != nil {
			t.Fatal(err)
		}
		user := a.ok("GET", "/core/v4/users", nil)["User"].(J)
		keyObj := user["Keys"].([]any)[0].(J)
		if keyObj["ID"] != saltID {
			t.Fatalf("KeySalts[0].ID = %q, want user key ID %v", saltID, keyObj["ID"])
		}
		userKey, err := crypto.NewKeyFromArmored(keyObj["PrivateKey"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := userKey.Unlock(pass); err != nil {
			t.Fatalf("unlock user key with returned salt: %v", err)
		}

		// Salts stay stable after a token refresh.
		ref := a.as("", "").ok("POST", "/auth/v4/refresh", J{"UID": a.uid, "RefreshToken": loginRes["RefreshToken"], "GrantType": "refresh_token"})
		salts2 := a.as(a.uid, ref["AccessToken"].(string)).ok("GET", "/core/v4/keys/salts", nil)["KeySalts"].([]any)
		if len(salts2) != len(salts) || salts2[0].(J)["ID"] != saltID || salts2[0].(J)["KeySalt"] != saltB64 {
			t.Fatalf("KeySalts changed after refresh: %v", salts2)
		}
	})
}

// Rule 4.1: Rate limit with HTTP 429 and Retry-After in whole seconds (never
// the HTTP-date form), with a JSON envelope.
func TestBehavior4_1_RateLimit429AndRetryAfter(t *testing.T) {
	t.Run("login_throttle_format", func(t *testing.T) {
		c, st := newServer(t)
		authCreateUser(t, st, "alice", "correct horse")
		for range 10 {
			if status, _ := c.login("alice", "wrong password"); status == http.StatusOK {
				t.Fatal("wrong password succeeded")
			}
		}
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK {
			t.Fatalf("info: %d %s", info.status, info.raw)
		}
		eph, proof, _ := authSRPProofs(t, info.body, "alice", "correct horse")
		r := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "alice", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": eph, "ClientProof": proof,
		}, nil)
		if r.status != http.StatusTooManyRequests && r.status != http.StatusUnprocessableEntity {
			t.Fatalf("11th login attempt: status %d (body %s), want 429 (rule 4.1) or 422 (section 12 note)", r.status, r.raw)
		}
		authCheckErrorEnvelope(t, r)
		if r.status == http.StatusTooManyRequests || r.header.Get("Retry-After") != "" {
			authCheckRetryAfterInt(t, r)
		}
	})
}

// Rule 4.2: Keep Retry-After short (strictly under 10 seconds, since the web
// client fails without retrying when Retry-After >= 10 and Windows blocks the
// whole host for the delay).
func TestBehavior4_2_ShortRetryAfter(t *testing.T) {
	t.Run("login_lockout_never_sends_long_retry_after", func(t *testing.T) {
		c, st := newServer(t)
		authCreateUser(t, st, "alice", "correct horse")
		authCreateUser(t, st, "bob", "password bob")
		for range 10 {
			if status, _ := c.login("alice", "wrong password"); status == http.StatusOK {
				t.Fatal("wrong password succeeded")
			}
		}
		info := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		if info.status != http.StatusOK {
			t.Fatalf("info: %d %s", info.status, info.raw)
		}
		eph, proof, _ := authSRPProofs(t, info.body, "alice", "correct horse")
		r := authJSON(t, c.base, "POST", "/auth/v4", J{
			"Username": "alice", "SRPSession": info.body["SRPSession"],
			"ClientEphemeral": eph, "ClientProof": proof,
		}, nil)
		if r.status == http.StatusOK {
			t.Fatal("locked-out account logged in")
		}
		if r.status == http.StatusTooManyRequests || r.header.Get("Retry-After") != "" {
			if secs := authCheckRetryAfterInt(t, r); secs >= 10 {
				t.Fatalf("login throttle Retry-After = %d, want < 10 (or 422 without Retry-After) per rule 4.2", secs)
			}
		}
		// Locking out one account must not throttle another account.
		if status, res := (&client{t: t, base: c.base}).login("bob", "password bob"); status != http.StatusOK {
			t.Fatalf("bob login while alice locked out: %d %v", status, res)
		}
	})

	t.Run("success_before_limit_resets_counter", func(t *testing.T) {
		c, st := newServer(t)
		authCreateUser(t, st, "carol", "correct horse")
		for range 9 {
			if status, _ := c.login("carol", "wrong password"); status == http.StatusOK {
				t.Fatal("wrong password succeeded")
			}
		}
		if status, res := c.login("carol", "correct horse"); status != http.StatusOK {
			t.Fatalf("login after 9 failures: %d %v", status, res)
		}
		for range 5 {
			if status, _ := c.as("", "").login("carol", "wrong password"); status == http.StatusOK {
				t.Fatal("wrong password succeeded")
			}
		}
		if status, res := c.as("", "").login("carol", "correct horse"); status != http.StatusOK {
			t.Fatalf("login after reset + 5 failures: %d %v", status, res)
		}
	})
}

// Rule 4.3: 5xx is retried by clients, so writes must tolerate replays: creates
// must be idempotent or fail cleanly with 2500 (and commit replays with 2511
// per rule 2.9).
func TestBehavior4_3_WriteReplayTolerance(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("login: %d %v", status, res)
	}
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	addrKeyID := addr["Keys"].([]any)[0].(J)["ID"].(string)
	volReq := J{
		"AddressID": addrID, "AddressKeyID": addrKeyID,
		"ShareKey": "sk", "SharePassphrase": "sp", "SharePassphraseSignature": "sps",
		"FolderName": "root", "FolderKey": "rk", "FolderPassphrase": "rp",
		"FolderPassphraseSignature": "rps", "FolderHashKey": "rhk",
	}
	vol := c.ok("POST", "/drive/volumes", volReq)["Volume"].(J)
	v := vol["ID"].(string)
	root := vol["Share"].(J)["LinkID"].(string)
	vp := "/drive/v2/volumes/" + v

	t.Run("create_volume_replay", func(t *testing.T) {
		a := authWithT(t, c)
		stCode, res := a.call("POST", "/drive/volumes", volReq)
		if stCode != http.StatusUnprocessableEntity || code(res) != 2500 {
			t.Fatalf("replayed volume create: %d %v, want 422 / 2500", stCode, res)
		}
		if vols := a.ok("GET", "/drive/volumes", nil)["Volumes"].([]any); len(vols) != 1 {
			t.Fatalf("volumes after replay: %d, want 1", len(vols))
		}
	})

	t.Run("create_folder_replay", func(t *testing.T) {
		a := authWithT(t, c)
		req := J{
			"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk",
			"NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "Name": "enc:f1", "Hash": "hash:f1",
		}
		id := a.ok("POST", vp+"/folders", req)["Folder"].(J)["ID"].(string)
		stCode, res := a.call("POST", vp+"/folders", req)
		if stCode != http.StatusUnprocessableEntity || code(res) != 2500 {
			t.Fatalf("replayed folder create: %d %v, want 422 / 2500", stCode, res)
		}
		if det, ok := res["Details"].(J); !ok || det["ConflictLinkID"] != id {
			t.Fatalf("replayed folder conflict details: %v, want ConflictLinkID=%s", res["Details"], id)
		}
	})

	t.Run("create_draft_file_replay", func(t *testing.T) {
		a := authWithT(t, c)
		ckp := randBytes(96)
		req := J{
			"ParentLinkID": root, "Name": "enc:draft", "Hash": "hash:draft", "MIMEType": "text/plain",
			"ClientUID": "client-replay", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "SignatureAddress": "alice@example.test",
		}
		f := a.ok("POST", vp+"/files", req)["File"].(J)
		linkID, revID := f["ID"].(string), f["RevisionID"].(string)
		stCode, res := a.call("POST", vp+"/files", req)
		if stCode != http.StatusUnprocessableEntity || code(res) != 2500 {
			t.Fatalf("replayed draft file create: %d %v, want 422 / 2500", stCode, res)
		}
		det, ok := res["Details"].(J)
		if !ok || det["ConflictLinkID"] != linkID || det["ConflictDraftRevisionID"] != revID ||
			det["ConflictDraftClientUID"] != "client-replay" || det["ConflictRevisionID"] != nil {
			t.Fatalf("replayed draft file conflict details: %v", res["Details"])
		}
	})

	t.Run("block_declare_and_upload_replay", func(t *testing.T) {
		a := authWithT(t, c)
		before := a.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64)
		linkID, revID, vcode := a.draftFile(v, root, "blk")
		block := randBytes(2048)
		decl := J{
			"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList":     []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(vcode, block)}}},
			"ThumbnailList": []J{},
		}
		a.ok("POST", "/drive/blocks", decl)
		up := a.ok("POST", "/drive/blocks", decl)
		ul := up["UploadLinks"].([]any)[0].(J)
		if st1, body := a.storage("POST", ul["BareURL"].(string), ul["Token"].(string), block); st1 != http.StatusOK {
			t.Fatalf("first block upload: %d %s", st1, body)
		}
		if st2, body := a.storage("POST", ul["BareURL"].(string), ul["Token"].(string), block); st2 != http.StatusOK {
			t.Fatalf("replayed block upload: %d %s", st2, body)
		}
		a.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"})
		after := a.ok("GET", "/core/v4/users", nil)["User"].(J)["UsedSpace"].(float64)
		if after-before != float64(len(block)) {
			t.Fatalf("UsedSpace delta after replayed block upload = %v, want %d", after-before, len(block))
		}
	})

	t.Run("commit_revision_replay", func(t *testing.T) {
		a := authWithT(t, c)
		linkID, revID, vcode := a.draftFile(v, root, "commit")
		block := randBytes(512)
		up := a.ok("POST", "/drive/blocks", J{
			"AddressID": addrID, "VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(vcode, block)}}},
		})
		ul := up["UploadLinks"].([]any)[0].(J)
		if stUp, body := a.storage("POST", ul["BareURL"].(string), ul["Token"].(string), block); stUp != http.StatusOK {
			t.Fatalf("block upload: %d %s", stUp, body)
		}
		commitBody := J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test", "ChecksumVerified": true}
		a.ok("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commitBody)

		// Per rules 4.3 and 2.9, replaying commit on an active revision must return 2511.
		stCode, res := a.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID, commitBody)
		if stCode != http.StatusUnprocessableEntity || code(res) != 2511 {
			t.Fatalf("replayed commit: %d %v, want 422 / 2511 per rules 4.3 and 2.9", stCode, res)
		}
		active := a.links(v, linkID)[0].(J)["File"].(J)["ActiveRevision"].(J)
		if active["RevisionID"] != revID {
			t.Fatalf("active revision changed after commit replay: %v", active)
		}
	})

	t.Run("create_draft_revision_replay", func(t *testing.T) {
		a := authWithT(t, c)
		fileID, activeRev, _ := a.smallFile(v, root, "rev")
		req := J{"CurrentRevisionID": activeRev, "ClientUID": "client-rev"}
		rev2 := a.ok("POST", vp+"/files/"+fileID+"/revisions", req)["Revision"].(J)["ID"].(string)
		stCode, res := a.call("POST", vp+"/files/"+fileID+"/revisions", req)
		if stCode != http.StatusUnprocessableEntity || code(res) != 2500 {
			t.Fatalf("replayed draft revision create: %d %v, want 422 / 2500", stCode, res)
		}
		det, ok := res["Details"].(J)
		if !ok || det["ConflictLinkID"] != fileID || det["ConflictDraftRevisionID"] != rev2 || det["ConflictDraftClientUID"] != "client-rev" {
			t.Fatalf("replayed draft revision conflict details: %v", res["Details"])
		}
	})

	t.Run("small_file_upload_replay", func(t *testing.T) {
		a := authWithT(t, c)
		ckp := randBytes(64)
		block := randBytes(600)
		meta := J{
			"ParentLinkID": root, "Name": "enc:small", "NameHash": "hash:small",
			"NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "text/plain",
			"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp), "ContentKeyPacketSignature": "cks",
			"ManifestSignature": "m", "ContentBlockEncSignature": "es",
			"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "x", "ChecksumVerified": true,
		}
		st1, res1 := a.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": block})
		if st1 != http.StatusOK {
			t.Fatalf("first small upload: %d %v", st1, res1)
		}
		st2, res2 := a.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": block})
		if st2 != http.StatusUnprocessableEntity || code(res2) != 2500 {
			t.Fatalf("replayed small upload: %d %v, want 422 / 2500", st2, res2)
		}
		det, ok := res2["Details"].(J)
		if !ok || det["ConflictLinkID"] != res1["LinkID"] || det["ConflictRevisionID"] != res1["RevisionID"] {
			t.Fatalf("replayed small upload conflict details: %v", res2["Details"])
		}
	})

	t.Run("empty_trash_replay", func(t *testing.T) {
		a := authWithT(t, c)
		tmp := a.folder(v, root, "trashme")
		a.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{tmp}})
		a.ok("DELETE", "/drive/volumes/"+v+"/trash", nil)
		a.ok("DELETE", "/drive/volumes/"+v+"/trash", nil)
	})
}

// Rule 4.4: 4xx is final (never retried by Go; C# SDK drops the upload draft on
// any 4xx). Use 5xx or 429, not 4xx, for anything temporary.
func TestBehavior4_4_4xxIsFinal(t *testing.T) {
	t.Run("permanent_errors_are_422_without_retry_after", func(t *testing.T) {
		c, st := newServer(t)
		authCreateUser(t, st, "alice", "correct horse")
		if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
			t.Fatalf("login: %d %v", status, res)
		}
		v, root := c.bootstrap()
		vp := "/drive/v2/volumes/" + v
		existing := c.folder(v, root, "existing")
		fileID, _, _ := c.smallFile(v, root, "plain")
		draftLink, draftRev, _ := c.draftFile(v, root, "unfinished")
		c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": draftLink, "RevisionID": draftRev, "BlockList": []J{{"Index": 1}}})

		hdrs := authHeaders(c)
		cases := []struct {
			name     string
			method   string
			path     string
			body     any
			wantCode float64
		}{
			{"missing_volume", "GET", "/drive/volumes/no-such-volume", nil, 2501},
			{"missing_folder", "GET", vp + "/folders/no-such-link/children", nil, 2501},
			{"children_of_file", "GET", vp + "/folders/" + fileID + "/children", nil, 2001},
			{"duplicate_folder", "POST", vp + "/folders", J{
				"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk",
				"NodePassphrase": "p", "NodePassphraseSignature": "s", "Name": "enc:existing", "Hash": "hash:existing",
			}, 2500},
			{"stale_rename_hash", "PUT", vp + "/links/" + existing + "/rename", J{
				"Name": "enc:renamed", "Hash": "hash:renamed", "OriginalHash": "stale",
			}, 2000},
			{"commit_missing_blocks", "PUT", vp + "/files/" + draftLink + "/revisions/" + draftRev, J{
				"ManifestSignature": "m",
			}, 2000},
			{"unknown_public_key", "GET", "/core/v4/keys/all?Email=nobody@example.test", nil, 33102},
		}
		for _, tc := range cases {
			r := authJSON(t, c.base, tc.method, tc.path, tc.body, hdrs)
			if r.status != http.StatusUnprocessableEntity || code(r.body) != tc.wantCode {
				t.Errorf("%s: status %d code %v, want 422 / %v (body %s)", tc.name, r.status, r.body["Code"], tc.wantCode, r.raw)
			}
			authCheckErrorEnvelope(t, r)
			if ra := r.header.Get("Retry-After"); ra != "" {
				t.Errorf("%s: permanent 422 sent Retry-After %q", tc.name, ra)
			}
		}
	})

	t.Run("block_upload_4xx_errors_are_final", func(t *testing.T) {
		c, st := newServer(t)
		if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 4096}); err != nil {
			t.Fatal(err)
		}
		if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
			t.Fatalf("login: %d %v", status, res)
		}
		v, root := c.bootstrap()
		linkID, revID, vcode := c.draftFile(v, root, "blk")

		good := randBytes(200)
		bad := append([]byte(nil), good...)
		bad[0] ^= 0xff
		up1 := c.ok("POST", "/drive/blocks", J{
			"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(vcode, good)}}},
		})
		ul1 := up1["UploadLinks"].([]any)[0].(J)
		rBad := authUploadBlock(t, ul1["BareURL"].(string), ul1["Token"].(string), bad)
		if rBad.status != http.StatusUnprocessableEntity || code(rBad.body) != 200501 {
			t.Fatalf("bad verifier upload: status %d body %s, want 422 / 200501", rBad.status, rBad.raw)
		}
		authCheckErrorEnvelope(t, rBad)
		if ra := rBad.header.Get("Retry-After"); ra != "" {
			t.Errorf("bad verifier upload sent Retry-After %q", ra)
		}

		big := randBytes(5000)
		up2 := c.ok("POST", "/drive/blocks", J{
			"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(vcode, big)}}},
		})
		ul2 := up2["UploadLinks"].([]any)[0].(J)
		rQuota := authUploadBlock(t, ul2["BareURL"].(string), ul2["Token"].(string), big)
		if rQuota.status != http.StatusUnprocessableEntity || code(rQuota.body) != 200002 {
			t.Fatalf("over-quota upload: status %d body %s, want 422 / 200002", rQuota.status, rQuota.raw)
		}
		authCheckErrorEnvelope(t, rQuota)
		if ra := rQuota.header.Get("Retry-After"); ra != "" {
			t.Errorf("over-quota upload sent Retry-After %q", ra)
		}
	})

}

// Rule 4.5: HTTP 500 and 503 put the web app into "servers unreachable" even
// with a JSON body; never return them for application errors.
func TestBehavior4_5_No500Or503ForApplicationErrors(t *testing.T) {
	c, st := newServer(t)
	authCreateUser(t, st, "alice", "correct horse")
	if status, res := c.login("alice", "correct horse"); status != http.StatusOK {
		t.Fatalf("login: %d %v", status, res)
	}
	v, root := c.bootstrap()
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "dir")
	fileID, _, _ := c.smallFile(v, root, "file")
	hdrs := authHeaders(c)

	assertClientError := func(t *testing.T, name string, r authResp) {
		t.Helper()
		if r.status == http.StatusInternalServerError || r.status == http.StatusServiceUnavailable {
			t.Errorf("%s: got HTTP %d (body %s); rule 4.5 forbids 500/503 for application errors", name, r.status, r.raw)
			return
		}
		if r.status < 400 || r.status >= 500 {
			t.Errorf("%s: want 4xx application error, got HTTP %d (body %s)", name, r.status, r.raw)
			return
		}
		authCheckErrorEnvelope(t, r)
	}

	t.Run("auth_application_errors", func(t *testing.T) {
		info1 := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		info2 := authSRPChallenge(t, c.base, "/auth/v4/info", "alice")
		zeroEph := base64.StdEncoding.EncodeToString(make([]byte, 256))
		zeroProof := base64.StdEncoding.EncodeToString(make([]byte, 32))

		cases := []struct {
			name    string
			method  string
			path    string
			raw     []byte
			body    any
			headers map[string]string
		}{
			{"malformed_json_auth_info", "POST", "/core/v4/auth/info", []byte("{not-json"), nil, nil},
			{"malformed_json_auth", "POST", "/core/v4/auth", []byte("{not-json"), nil, nil},
			{"malformed_json_refresh", "POST", "/auth/v4/refresh", []byte("{not-json"), nil, nil},
			{"empty_auth_info_unauth", "POST", "/core/v4/auth/info", nil, J{}, nil},
			{"empty_auth", "POST", "/core/v4/auth", nil, J{}, nil},
			{"empty_refresh", "POST", "/auth/v4/refresh", nil, J{}, nil},
			{"invalid_base64_srp", "POST", "/auth/v4", nil, J{
				"Username": "alice", "SRPSession": info1.body["SRPSession"],
				"ClientEphemeral": "!!!not-base64", "ClientProof": "!!!not-base64",
			}, nil},
			{"zero_client_ephemeral_srp", "POST", "/auth/v4", nil, J{
				"Username": "alice", "SRPSession": info2.body["SRPSession"],
				"ClientEphemeral": zeroEph, "ClientProof": zeroProof,
			}, nil},
			{"bad_session_headers", "GET", "/core/v4/users", nil, nil, map[string]string{"x-pm-uid": "bad", "Authorization": "Bearer bad"}},
		}
		for _, tc := range cases {
			var r authResp
			if tc.raw != nil {
				r = authRaw(t, c.base, tc.method, tc.path, tc.raw, tc.headers)
			} else {
				r = authJSON(t, c.base, tc.method, tc.path, tc.body, tc.headers)
			}
			assertClientError(t, tc.name, r)
		}
	})

	t.Run("drive_application_errors", func(t *testing.T) {
		a := authWithT(t, c)
		draftLink, draftRev, _ := a.draftFile(v, root, "badblk")

		cases := []struct {
			name    string
			method  string
			path    string
			raw     []byte
			body    any
			headers map[string]string
		}{
			{"malformed_json_volumes", "POST", "/drive/volumes", []byte("{not-json"), nil, hdrs},
			{"malformed_json_folders", "POST", vp + "/folders", []byte("{not-json"), nil, hdrs},
			{"malformed_json_files", "POST", vp + "/files", []byte("{not-json"), nil, hdrs},
			{"malformed_json_blocks", "POST", "/drive/blocks", []byte("{not-json"), nil, hdrs},
			{"malformed_json_links", "POST", vp + "/links", []byte("{not-json"), nil, hdrs},
			{"empty_volumes", "POST", "/drive/volumes", nil, J{}, hdrs},
			{"empty_folders", "POST", vp + "/folders", nil, J{}, hdrs},
			{"empty_files", "POST", vp + "/files", nil, J{}, hdrs},
			{"empty_link_ids", "POST", vp + "/links", nil, J{"LinkIDs": []string{}}, hdrs},
			{"bad_base64_ckp", "POST", vp + "/files", nil, J{
				"ParentLinkID": root, "Name": "enc:b1", "Hash": "hash:b1",
				"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
				"ContentKeyPacket": "!!!",
			}, hdrs},
			{"short_ckp", "POST", vp + "/files", nil, J{
				"ParentLinkID": root, "Name": "enc:b2", "Hash": "hash:b2",
				"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
				"ContentKeyPacket": base64.StdEncoding.EncodeToString(make([]byte, 10)),
			}, hdrs},
			{"file_as_folder_parent", "POST", vp + "/folders", nil, J{
				"ParentLinkID": fileID, "NodeKey": "k", "NodeHashKey": "hk",
				"NodePassphrase": "p", "NodePassphraseSignature": "s", "Name": "enc:underfile", "Hash": "hash:underfile",
			}, hdrs},
			{"bad_anchor_id", "GET", vp + "/folders/" + root + "/children?AnchorID=bogus", nil, nil, hdrs},
			{"revisions_of_folder", "GET", vp + "/files/" + dir + "/revisions", nil, nil, hdrs},
			{"create_revision_on_folder", "POST", vp + "/files/" + dir + "/revisions", nil, J{}, hdrs},
			{"move_root", "PUT", vp + "/links/" + root + "/move", nil, J{
				"ParentLinkID": dir, "NodePassphrase": "p", "Name": "n", "Hash": "h",
			}, hdrs},
			{"move_into_self", "PUT", vp + "/links/" + dir + "/move", nil, J{
				"ParentLinkID": dir, "NodePassphrase": "p", "Name": "enc:dir", "Hash": "hash:dir", "OriginalHash": "hash:dir",
			}, hdrs},
			{"block_index_zero", "POST", "/drive/blocks", nil, J{
				"VolumeID": v, "LinkID": draftLink, "RevisionID": draftRev, "BlockList": []J{{"Index": 0}},
			}, hdrs},
			{"block_index_negative", "POST", "/drive/blocks", nil, J{
				"VolumeID": v, "LinkID": draftLink, "RevisionID": draftRev, "BlockList": []J{{"Index": -1}},
			}, hdrs},
			{"thumbnail_type_invalid", "POST", "/drive/blocks", nil, J{
				"VolumeID": v, "LinkID": draftLink, "RevisionID": draftRev, "ThumbnailList": []J{{"Type": 99}},
			}, hdrs},
			{"unknown_endpoint", "GET", "/drive/v2/does-not-exist", nil, nil, hdrs},
		}
		for _, tc := range cases {
			var r authResp
			if tc.raw != nil {
				r = authRaw(t, c.base, tc.method, tc.path, tc.raw, tc.headers)
			} else {
				r = authJSON(t, c.base, tc.method, tc.path, tc.body, tc.headers)
			}
			assertClientError(t, tc.name, r)
		}
	})

	t.Run("duplicate_block_index_in_single_request", func(t *testing.T) {
		a := authWithT(t, c)
		linkID, revID, _ := a.draftFile(v, root, "dupidx")
		r := authJSON(t, c.base, "POST", "/drive/blocks", J{
			"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
			"BlockList": []J{{"Index": 1}, {"Index": 1}, {"Index": 1}},
		}, hdrs)
		if r.status == http.StatusInternalServerError || r.status == http.StatusServiceUnavailable {
			t.Fatalf("duplicate block index in BlockList returned HTTP %d (body %s); rule 4.5 forbids 500/503 for application errors", r.status, r.raw)
		}
	})
}
