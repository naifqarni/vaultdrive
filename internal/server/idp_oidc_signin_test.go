package server_test

import (
	gocrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// fakeIdP is an OpenID Connect provider as far as sign-in needs one:
// metadata, keys, and a token endpoint. The test plays the person at its
// sign-in page: it reads the authorization request and decides what the
// provider answers.
type fakeIdP struct {
	*httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	codes map[string]idpGrant
	// issuer overrides the iss claim, to play another provider's token.
	issuer string
}

type idpGrant struct {
	challenge, nonce, redirect string
	claims                     J
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeIdP{key: key, codes: map[string]idpGrant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(J{"issuer": p.URL, "authorization_endpoint": p.URL + "/auth", "token_endpoint": p.URL + "/token", "jwks_uri": p.URL + "/keys"})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(J{"keys": []J{{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		p.mu.Lock()
		g, ok := p.codes[r.Form.Get("code")]
		delete(p.codes, r.Form.Get("code"))
		iss := p.issuer
		p.mu.Unlock()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || r.Form.Get("client_id") != "vaultdrive" || r.Form.Get("client_secret") != "idp-secret" ||
			r.Form.Get("redirect_uri") != g.redirect || b64(sum[:]) != g.challenge || r.Form.Get("grant_type") != "authorization_code" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(J{"error": "invalid_grant"})
			return
		}
		if iss == "" {
			iss = p.URL
		}
		claims := J{"iss": iss, "aud": "vaultdrive", "exp": time.Now().Add(time.Minute).Unix(), "nonce": g.nonce, "sub": "subject-1"}
		for k, v := range g.claims {
			claims[k] = v
		}
		hb, _ := json.Marshal(J{"alg": "RS256", "kid": "k1", "typ": "JWT"})
		cb, _ := json.Marshal(claims)
		signed := b64(hb) + "." + b64(cb)
		digest := sha256.Sum256([]byte(signed))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, gocrypto.SHA256, digest[:])
		json.NewEncoder(w).Encode(J{"id_token": signed + "." + b64(sig), "token_type": "Bearer", "access_token": "unused"})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func getNoRedirect(t *testing.T, u string) (int, *url.URL) {
	t.Helper()
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		t.Fatal(err)
	}
	ssoBrowserSend(req, "")
	res, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	ssoBrowserSaw(req, res)
	loc, _ := url.Parse(res.Header.Get("Location"))
	return res.StatusCode, loc
}

// signInAt walks a browser from a challenge token to the provider and
// back, with the provider vouching for claims. It returns the status of
// the callback and where it sent the browser.
func (p *fakeIdP) signInAt(t *testing.T, base, challenge string, claims J, tamper func(*idpGrant)) (int, *url.URL) {
	t.Helper()
	status, loc := getNoRedirect(t, base+"/api/auth/sso/"+challenge)
	if status != 302 || !strings.HasPrefix(loc.String(), p.URL+"/auth?") {
		t.Fatalf("start: %d %v", status, loc)
	}
	q := loc.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "vaultdrive" || q.Get("code_challenge_method") != "S256" ||
		!strings.Contains(q.Get("scope"), "openid") || q.Get("redirect_uri") != base+"/api/auth/sso/callback" {
		t.Fatalf("authorization request: %v", q)
	}
	g := idpGrant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"), claims: claims}
	if tamper != nil {
		tamper(&g)
	}
	code := randomToken()
	p.mu.Lock()
	p.codes[string(code)] = g
	p.mu.Unlock()
	return getNoRedirect(t, base+"/api/auth/sso/callback?code="+url.QueryEscape(string(code))+"&state="+url.QueryEscape(q.Get("state")))
}

func ssoChallenge(t *testing.T, anon *client, email string) string {
	t.Helper()
	res := anon.ok("POST", "/auth/v4/info", J{"Username": email, "Intent": "Auto"})
	token, _ := res["SSOChallengeToken"].(string)
	if token == "" || res["Modulus"] != nil {
		t.Fatalf("info for %s: %v", email, res)
	}
	return token
}

func TestSingleSignOn(t *testing.T) {
	idp := newFakeIdP(t)
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	alice := c
	if status, _ := alice.login("alice", "correct horse"); status != 200 {
		t.Fatal("alice login")
	}
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	orgID := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	anon := alice.as("", "")

	// Nothing set up: everyone signs in with a password.
	anon.refused("POST", "/auth/v4/info", J{"Username": "bob@acme.test", "Intent": "SSO"}, 422, 8100)
	if res := anon.ok("POST", "/auth/v4/info", J{"Username": "bob@acme.test", "Intent": "Auto"}); res["Modulus"] == nil {
		t.Fatalf("info without a provider: %v", res)
	}

	// The operator sets the provider.
	provider := J{"Domain": "Acme.Test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"}
	admin.want(404, "PUT", "/api/organizations/nope/sso", provider)
	admin.want(400, "PUT", "/api/organizations/"+orgID+"/sso", merge(provider, J{"Domain": "not a domain"}))
	admin.want(400, "PUT", "/api/organizations/"+orgID+"/sso", merge(provider, J{"Issuer": "http://idp.example.com"}))
	admin.want(502, "PUT", "/api/organizations/"+orgID+"/sso", merge(provider, J{"Issuer": idp.URL + "/nowhere"}))
	admin.want(400, "PUT", "/api/organizations/"+orgID+"/sso", merge(provider, J{"ClientSecret": ""}))
	if got := admin.ok("GET", "/api/organizations/"+orgID+"/sso", nil); got["SSO"] != nil || got["Ready"] != false {
		t.Fatalf("before: %v", got)
	}
	set := admin.ok("PUT", "/api/organizations/"+orgID+"/sso", provider)
	if sso := set["SSO"].(J); sso["Domain"] != "acme.test" || sso["Issuer"] != idp.URL || sso["Enabled"] != true || sso["ClientSecret"] != nil {
		t.Fatalf("provider: %v", set)
	}
	// Without a new secret the stored one is kept.
	admin.ok("PUT", "/api/organizations/"+orgID+"/sso", merge(provider, J{"ClientSecret": ""}))

	// Alice has a password and keeps it; a new address goes to the provider.
	if res := anon.ok("POST", "/auth/v4/info", J{"Username": "alice@acme.test", "Intent": "Auto"}); res["Modulus"] == nil {
		t.Fatalf("info for the administrator: %v", res)
	}
	anon.refused("POST", "/auth/v4/info", J{"Username": "bob@elsewhere.test", "Intent": "SSO"}, 422, 8100)
	bobClaims := J{"email": "Bob@acme.test", "email_verified": true, "name": "Bob Builder"}

	// The organization has no key yet, so a new member cannot get keys.
	if status, _ := idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), bobClaims, nil); status != 403 {
		t.Fatalf("sign-in before the organization has a key: %d", status)
	}
	aliceKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	aliceKR, _ := crypto.NewKeyRing(aliceKey)
	orgToken := randomToken()
	_, orgArm := lockedKey(t, "org", orgToken)
	tokenArm, tokenSig := encryptSigned(t, aliceKR, aliceKR, orgToken)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("POST", "/core/v4/organizations/keys", J{"PrivateKey": orgArm, "Signature": tokenSig, "Token": tokenArm, "Members": []J{},
		"AdminInvitations": []J{}, "AdminActivations": []J{}, "GroupAddressKeyTokens": []J{}, "IsKeyReset": false})
	alice.ok("PUT", "/core/v4/organizations/keys/signature", J{"AddressID": alice.primaryAddressID(), "Signature": "fp-signature"})
	if got := admin.ok("GET", "/api/organizations/"+orgID+"/sso", nil); got["Ready"] != true {
		t.Fatalf("ready: %v", got)
	}

	// What the provider says is checked.
	for name, tc := range map[string]struct {
		claims J
		tamper func(*idpGrant)
	}{
		"an address on another domain": {J{"email": "bob@elsewhere.test", "email_verified": true}, nil},
		"an unverified address":        {J{"email": "bob@acme.test", "email_verified": false}, nil},
		"no address":                   {J{}, nil},
		"a token for another sign-in":  {bobClaims, func(g *idpGrant) { g.nonce = "someone-else" }},
		"a token for another client":   {merge(bobClaims, J{"aud": "another-app"}), nil},
		"an expired token":             {merge(bobClaims, J{"exp": time.Now().Add(-time.Hour).Unix()}), nil},
		"a code the provider refuses":  {bobClaims, func(g *idpGrant) { g.redirect = "https://evil.example/cb" }},
	} {
		if status, loc := idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), tc.claims, tc.tamper); status != 403 || loc.String() != "" {
			t.Fatalf("%s: %d %v", name, status, loc)
		}
	}
	idp.mu.Lock()
	idp.issuer = "https://another-issuer.example"
	idp.mu.Unlock()
	if status, _ := idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), bobClaims, nil); status != 403 {
		t.Fatalf("a token from another issuer: %d", status)
	}
	idp.mu.Lock()
	idp.issuer = ""
	idp.mu.Unlock()
	if n := countUsers(t, st); n != 1 {
		t.Fatalf("rejected sign-ins made %d accounts", n-1)
	}

	// Bob signs in for the first time.
	challenge := ssoChallenge(t, anon, "bob@acme.test")
	status, loc := idp.signInAt(t, c.base, challenge, bobClaims, nil)
	if status != 302 || !strings.HasPrefix(loc.String(), c.base+"/sso/login#") {
		t.Fatalf("callback: %d %v", status, loc)
	}
	frag, _ := url.ParseQuery(loc.Fragment)
	if frag.Get("token") == "" || frag.Get("uid") == "" {
		t.Fatalf("fragment: %v", frag)
	}
	// The provider's subject is remembered, for back-channel logout.
	var subjects int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM sso_subjects WHERE org_id=? AND subject='subject-1'`, orgID).Scan(&subjects); err != nil || subjects != 1 {
		t.Fatalf("subject recorded: %d %v", subjects, err)
	}
	// The challenge and the provider's answer work once.
	if status, _ := getNoRedirect(t, c.base+"/api/auth/sso/"+challenge); status != 400 {
		t.Fatalf("challenge used twice: %d", status)
	}
	anon.refused("POST", "/core/v4/auth", J{"SSOResponseToken": "made-up"}, 422, 8002)
	sess := anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token"), "PersistentCookies": 0})
	if sess["2FA"].(J)["Enabled"] != float64(0) || sess["SSOBackupPasswordDisabled"] != false || sess["UID"] == "" {
		t.Fatalf("session: %v", sess)
	}
	anon.refused("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")}, 422, 8002)
	bob := anon.as(sess["UID"].(string), sess["AccessToken"].(string))
	u := bob.ok("GET", "/core/v4/users", nil)["User"].(J)
	if u["Flags"].(J)["sso"] != true || len(u["Keys"].([]any)) != 0 || u["Email"] != "bob@acme.test" || u["DisplayName"] != "Bob Builder" || u["MaxSpace"] != float64(1<<20) {
		t.Fatalf("new member: %v", u)
	}

	// His browser checks the organization and makes his keys, with a copy
	// for the organization and the passphrase under the device secret.
	un := bob.ok("GET", "/core/v4/members/me/unprivatize", nil)
	if un["InvitationData"] != nil || un["PrivateIntent"] != false || un["OrgPublicKey"] == nil || un["OrgKeyFingerprintSignature"] != "fp-signature" || un["AdminEmail"] != "alice@acme.test" {
		t.Fatalf("unprivatization: %v", un)
	}
	dev := bob.ok("POST", "/auth/v4/devices", J{"Name": "Firefox, Linux", "ConfirmationCodeVersion": 1})["AuthDevice"].(J)
	if dev["State"] != float64(0) {
		t.Fatalf("first device: %v", dev)
	}
	addr := bob.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	salt := make([]byte, 16)
	rand.Read(salt)
	pass, _ := account.KeyPassphrase([]byte("backup password"), salt)
	userKey, userArm := lockedKey(t, "bob@acme.test", pass)
	userKR, _ := crypto.NewKeyRing(userKey)
	// The copy for the organization: the same key under another passphrase.
	orgLocked, _ := userKey.Lock(randomToken())
	orgCopy, _ := orgLocked.Armor()
	_, otherKey := lockedKey(t, "bob@acme.test", randomToken())
	setup := J{"KeySalt": base64.StdEncoding.EncodeToString(salt), "PrimaryKey": userArm,
		"AddressKeys": []J{addressKey(t, userKR, addr["ID"].(string), "bob@acme.test", 1)},
		"Auth":        verifierFor(t, bob, "backup password")}
	bob.refused("POST", "/core/v4/keys/setup", setup, 422, 2000)                                            // no ciphertext for the device
	bob.refused("POST", "/core/v4/keys/setup", merge(setup, J{"EncryptedSecret": "ciphertext"}), 422, 2000) // no copy for the organization
	bob.refused("POST", "/core/v4/keys/setup", merge(setup, J{"EncryptedSecret": "ciphertext", "OrgActivationToken": "activation", "OrgPrimaryUserKey": otherKey}), 422, 2001)
	bob.ok("POST", "/core/v4/keys/setup", merge(setup, J{"EncryptedSecret": "ciphertext", "OrgActivationToken": "activation", "OrgPrimaryUserKey": orgCopy}))
	if got := bob.ok("POST", "/auth/v4/devices/"+dev["ID"].(string)+"/associate", J{"DeviceToken": dev["DeviceToken"]})["AuthDevice"].(J); got["EncryptedSecret"] != "ciphertext" {
		t.Fatalf("associate: %v", got)
	}
	// The administrator's browser finds the copy waiting.
	var waiting int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_unprivatizations WHERE state=2 AND activation_token='activation'`).Scan(&waiting)
	if waiting != 1 {
		t.Fatal("the organization's copy of the key was not kept")
	}
	// An administrator's browser takes it ("Confirm" on the Users page): the
	// member is not private, and their copy is still taken, once.
	var takeMember string
	st.SystemQ("test").QueryRow(`SELECT id FROM org_members WHERE user_id=?`, sess["UserID"]).Scan(&takeMember)
	orgLocked, lerr := userKey.Lock([]byte("organization token"))
	if lerr != nil {
		t.Fatal(lerr)
	}
	takeArm, _ := orgLocked.Armor()
	take := J{"UserKeys": []J{{"OrgPrivateKey": takeArm, "OrgToken": "org token"}}}
	alice.ok("POST", "/core/v4/members/"+takeMember+"/keys/unprivatize", take)
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_unprivatizations WHERE member_id=?`, takeMember).Scan(&waiting)
	if waiting != 0 {
		t.Fatal("the member still waits for confirmation")
	}
	alice.refused("POST", "/core/v4/members/"+takeMember+"/keys/unprivatize", take, 422, 2011)

	// The backup password is not a sign-in password.
	if status, _ := anon.login("bob@acme.test", "backup password"); status == 200 {
		t.Fatal("signed in with the backup password")
	}

	// The second time, the same account.
	_, loc = idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), bobClaims, nil)
	frag, _ = url.ParseQuery(loc.Fragment)
	again := anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})
	if again["UserID"] != sess["UserID"] || countUsers(t, st) != 2 {
		t.Fatalf("second sign-in: %v", again["UserID"])
	}
	if got := admin.ok("GET", "/api/organizations/"+orgID+"/sso", nil)["SSO"].(J); got["Members"] != float64(1) {
		t.Fatalf("members through the provider: %v", got)
	}

	// The provider cannot sign in as an account with a password.
	if status, _ := idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), J{"email": "alice@acme.test", "email_verified": true}, nil); status != 403 {
		t.Fatalf("the provider signed in as a password account: %d", status)
	}

	// Another organization cannot take the domain, and a suspended member stays out.
	if _, err := account.Create(st, account.Params{Name: "carol", Email: "carol@other.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	carol := alice.as("", "")
	carol.login("carol", "correct horse")
	carol.ok("GET", "/core/v4/organizations", nil)
	var carolOrg string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='carol'`).Scan(&carolOrg)
	admin.want(409, "PUT", "/api/organizations/"+carolOrg+"/sso", provider)
	admin.ok("POST", "/api/users/"+sess["UserID"].(string)+"/suspend", nil)
	_, loc = idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), bobClaims, nil)
	frag, _ = url.ParseQuery(loc.Fragment)
	if status, _ := anon.call("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")}); status == 200 {
		t.Fatal("a suspended member signed in")
	}
	admin.ok("POST", "/api/users/"+sess["UserID"].(string)+"/unsuspend", nil)

	// A member the organization's administrator disabled stays out too,
	// with an answer that says so, until enabled again.
	var bobMember string
	st.DB.QueryRow(`SELECT id FROM org_members WHERE user_id=?`, sess["UserID"]).Scan(&bobMember)
	alice.ok("PUT", "/core/v4/members/"+bobMember+"/disable", nil)
	if status, loc := idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), bobClaims, nil); status != 403 || loc.String() != "" {
		t.Fatalf("a disabled member signed in through the provider: %d %v", status, loc)
	}
	alice.ok("PUT", "/core/v4/members/"+bobMember+"/enable", nil)
	_, loc = idp.signInAt(t, c.base, ssoChallenge(t, anon, "bob@acme.test"), bobClaims, nil)
	frag, _ = url.ParseQuery(loc.Fragment)
	anon.ok("POST", "/core/v4/auth", J{"SSOResponseToken": frag.Get("token")})

	// Turned off, then removed.
	admin.ok("PUT", "/api/organizations/"+orgID+"/sso", merge(provider, J{"Enabled": false}))
	anon.refused("POST", "/auth/v4/info", J{"Username": "bob@acme.test", "Intent": "SSO"}, 422, 8100)
	admin.ok("DELETE", "/api/organizations/"+orgID+"/sso", nil)
	admin.want(404, "DELETE", "/api/organizations/"+orgID+"/sso", nil)
	var audited int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND action IN ('operator.org_sso','operator.org_sso_removed','sso.member_created')`, orgID).Scan(&audited)
	if audited != 5 {
		t.Fatalf("audit events: %d", audited)
	}
}

func countUsers(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
