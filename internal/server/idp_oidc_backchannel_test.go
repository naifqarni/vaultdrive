package server_test

import (
	gocrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// signedLogoutToken is a back-channel logout token from the fake provider.
func (p *fakeIdP) signedLogoutToken(claims J) string {
	base := J{"iss": p.URL, "aud": "vaultdrive", "iat": time.Now().Unix(), "jti": "j1", "sub": "subject-1",
		"events": J{"http://schemas.openid.net/event/backchannel-logout": J{}}}
	for k, v := range claims {
		base[k] = v
	}
	hb, _ := json.Marshal(J{"alg": "RS256", "kid": "k1", "typ": "logout+jwt"})
	cb, _ := json.Marshal(base)
	signed := b64(hb) + "." + b64(cb)
	digest := sha256.Sum256([]byte(signed))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, p.key, gocrypto.SHA256, digest[:])
	return signed + "." + b64(sig)
}

// The back-channel logout endpoint takes requests from anyone. For a
// provider an organization's administrator set, it must reach the
// provider's metadata and keys at public addresses only, as sign-in does:
// otherwise anyone could have the server request addresses on its own
// network by posting a token that names that organization's issuer.
func TestBackchannelLogoutPrivateIssuerGuard(t *testing.T) {
	idp := newFakeIdP(t) // on 127.0.0.1
	var hits atomic.Int32
	inner := idp.Config.Handler
	idp.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		inner.ServeHTTP(w, r)
	})
	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@acme.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	c.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	acme := admin.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)["ID"].(string)
	admin.ok("PUT", "/api/organizations/"+acme+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})

	// The operator's provider: reached wherever it is.
	hits.Store(0)
	if status := postLogout(t, c.base, idp.signedLogoutToken(nil)); status != 200 {
		t.Fatalf("operator's provider: %d", status)
	}
	if hits.Load() == 0 {
		t.Fatal("the operator's provider was not asked for its keys")
	}

	// The same issuer, as if the organization's administrator had set it.
	if _, err := st.DB.Exec(`UPDATE sso_providers SET org_set=1 WHERE org_id=?`, acme); err != nil {
		t.Fatal(err)
	}
	hits.Store(0)
	if status := postLogout(t, c.base, idp.signedLogoutToken(nil)); status != 400 {
		t.Fatalf("administrator's provider at a private address: %d", status)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the server made %d requests to a private address for an administrator's provider", n)
	}
}
