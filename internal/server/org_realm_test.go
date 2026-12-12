package server_test

import (
	"context"
	gocrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// fakeKeycloak is the part of Keycloak's admin API and OpenID Connect
// endpoints that our single sign-on uses, in memory.
type fakeKeycloak struct {
	*httptest.Server
	key *rsa.PrivateKey

	mu     sync.Mutex
	realms map[string]*fakeRealm
	n      int
	// fail makes the next request to a path containing it answer 500.
	fail string
}

type fakeRealm struct {
	rep       J
	twoFactor bool
	clients   map[string]J // by UUID
	secrets   map[string]string
	users     map[string]*fakeKCUser
	order     []string
	smtp      J
	// profile is the realm's user profile (GET/PUT users/profile).
	profile J
	// emails are the "choose your password" emails sent, by user ID.
	emails []fakeKCEmail
	// groups are the realm's groups: their members' user IDs. A subgroup's
	// key is its parent's, "~" and its own name.
	groups map[string][]string
}

type fakeKCEmail struct {
	user, email string
	query       url.Values
}

type fakeKCUser struct {
	keycloak.User
	password  string
	temporary bool
	roles     []string
}

func newFakeKeycloak(t *testing.T) *fakeKeycloak {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	k := &fakeKeycloak{key: key, realms: map[string]*fakeRealm{}}
	k.Server = httptest.NewServer(http.HandlerFunc(k.serve))
	t.Cleanup(k.Close)
	return k
}

func (k *fakeKeycloak) id() string { k.n++; return fmt.Sprintf("id-%d", k.n) }

func (k *fakeKeycloak) client() *keycloak.Client {
	return &keycloak.Client{URL: k.URL, ClientID: "vaultdrive-admin", Secret: "kc-secret"}
}

func (k *fakeKeycloak) serve(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	send := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if v != nil {
			json.NewEncoder(w).Encode(v)
		}
	}
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if k.fail != "" && strings.Contains(r.URL.Path, k.fail) {
		k.fail = ""
		send(500, J{"errorMessage": "boom"})
		return
	}
	// OpenID Connect, per realm.
	if len(p) >= 3 && p[0] == "realms" {
		realm := p[1]
		switch strings.Join(p[2:], "/") {
		case "protocol/openid-connect/token":
			r.ParseForm()
			if realm != "master" || r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "vaultdrive-admin" || r.Form.Get("client_secret") != "kc-secret" {
				send(401, J{"error": "unauthorized_client"})
				return
			}
			send(200, J{"access_token": "admin-token", "expires_in": 60})
		case ".well-known/openid-configuration":
			iss := k.URL + "/realms/" + realm
			send(200, J{"issuer": iss, "authorization_endpoint": iss + "/auth", "token_endpoint": iss + "/token", "jwks_uri": iss + "/keys"})
		case "keys":
			send(200, J{"keys": []J{{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
				"n": b64(k.key.N.Bytes()), "e": b64(big.NewInt(int64(k.key.E)).Bytes())}}})
		default:
			send(404, nil)
		}
		return
	}
	if len(p) < 2 || p[0] != "admin" || p[1] != "realms" {
		send(404, nil)
		return
	}
	if r.Header.Get("Authorization") != "Bearer admin-token" {
		send(401, nil)
		return
	}
	var body J
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&body)
	}
	if len(p) == 2 && r.Method == "POST" {
		name := body["realm"].(string)
		if _, ok := k.realms[name]; ok {
			send(409, J{"errorMessage": "Conflict detected"})
			return
		}
		rm := &fakeRealm{rep: body, clients: map[string]J{}, secrets: map[string]string{}, users: map[string]*fakeKCUser{},
			// Keycloak's default: first and last name required.
			profile: J{"attributes": []any{J{"name": "username"}, J{"name": "email"},
				J{"name": "firstName", "required": J{"roles": []any{"user"}}}, J{"name": "lastName", "required": J{"roles": []any{"user"}}}}}}
		rm.clients["mgmt"] = J{"id": "mgmt", "clientId": "realm-management"}
		k.realms[name] = rm
		send(201, nil)
		return
	}
	rm, ok := k.realms[p[2]]
	if !ok {
		send(404, nil)
		return
	}
	rest := p[3:]
	switch {
	case len(rest) == 0 && r.Method == "GET":
		send(200, J{"realm": p[2], "enabled": true})
	case len(rest) == 2 && rest[0] == "clients" && r.Method == "DELETE":
		if _, ok := rm.clients[rest[1]]; !ok {
			send(404, nil)
			return
		}
		delete(rm.clients, rest[1])
		send(204, nil)
	case len(rest) == 1 && rest[0] == "groups" && r.Method == "GET":
		var list []J
		for name := range rm.groups {
			if name == r.URL.Query().Get("search") {
				list = append(list, J{"id": "group-" + name, "name": name})
			}
		}
		send(200, list)
	case len(rest) == 3 && rest[0] == "groups" && rest[2] == "children":
		parent := strings.TrimPrefix(rest[1], "group-")
		if _, ok := rm.groups[parent]; !ok {
			send(404, nil)
			return
		}
		var names []string
		for key := range rm.groups {
			if name, ok := strings.CutPrefix(key, parent+"~"); ok {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		list := []J{}
		for _, n := range names {
			list = append(list, J{"id": "group-" + parent + "~" + n, "name": n})
		}
		send(200, list)
	case len(rest) == 3 && rest[0] == "groups" && rest[2] == "members":
		ids, ok := rm.groups[strings.TrimPrefix(rest[1], "group-")]
		if !ok {
			send(404, nil)
			return
		}
		var list []keycloak.User
		for _, id := range ids {
			if u, ok := rm.users[id]; ok {
				list = append(list, u.User)
			}
		}
		send(200, list)
	case len(rest) == 0 && r.Method == "DELETE":
		delete(k.realms, p[2])
		send(204, nil)
	case len(rest) == 0 && r.Method == "PUT":
		if m, ok := body["smtpServer"].(J); ok {
			rm.smtp = m
		}
		send(204, nil)
	case len(rest) == 2 && rest[0] == "users" && rest[1] == "profile":
		if r.Method == "PUT" {
			rm.profile = body
			send(200, body)
		} else {
			send(200, rm.profile)
		}
	case len(rest) == 2 && rest[0] == "users" && (r.Method == "PUT" || r.Method == "DELETE"):
		u, ok := rm.users[rest[1]]
		if !ok {
			send(404, nil)
			return
		}
		if r.Method == "DELETE" {
			delete(rm.users, rest[1])
		} else if on, ok := body["enabled"].(bool); ok {
			u.Enabled = on
		}
		send(204, nil)
	case len(rest) == 3 && rest[0] == "users" && rest[2] == "execute-actions-email" && r.Method == "PUT":
		u, ok := rm.users[rest[1]]
		if !ok {
			send(404, nil)
			return
		}
		if rm.smtp == nil {
			send(500, J{"errorMessage": "Failed to send execute actions email"})
			return
		}
		rm.emails = append(rm.emails, fakeKCEmail{user: u.ID, email: u.Email, query: r.URL.Query()})
		send(204, nil)
	case len(rest) == 3 && rest[0] == "authentication" && rest[2] == "CONFIGURE_TOTP":
		if r.Method == "PUT" {
			rm.twoFactor = body["defaultAction"] == true
			send(204, nil)
		} else {
			send(200, J{"alias": "CONFIGURE_TOTP", "defaultAction": rm.twoFactor})
		}
	case len(rest) == 1 && rest[0] == "clients" && r.Method == "POST":
		for _, c := range rm.clients {
			if c["clientId"] == body["clientId"] {
				send(409, J{"errorMessage": "Client vaultdrive already exists"})
				return
			}
		}
		id := k.id()
		body["id"] = id
		rm.clients[id] = body
		rm.secrets[id] = "secret-" + id
		send(201, nil)
	case len(rest) == 1 && rest[0] == "clients":
		var list []J
		for _, c := range rm.clients {
			if c["clientId"] == r.URL.Query().Get("clientId") {
				list = append(list, J{"id": c["id"], "clientId": c["clientId"]})
			}
		}
		send(200, list)
	case len(rest) == 2 && rest[0] == "clients" && r.Method == "PUT":
		if _, ok := rm.clients[rest[1]]; !ok {
			send(404, nil)
			return
		}
		rm.clients[rest[1]] = body
		send(204, nil)
	case len(rest) == 3 && rest[0] == "clients" && rest[2] == "client-secret":
		send(200, J{"type": "secret", "value": rm.secrets[rest[1]]})
	case len(rest) == 3 && rest[0] == "clients" && rest[2] == "roles":
		var roles []J
		for _, n := range []string{"manage-users", "view-users", "query-users", "query-groups", "view-realm", "view-events", "manage-realm", "manage-clients"} {
			roles = append(roles, J{"id": "role-" + n, "name": n})
		}
		send(200, roles)
	case len(rest) == 1 && rest[0] == "users" && r.Method == "POST":
		email := body["email"].(string)
		for _, u := range rm.users {
			if u.Email == email {
				send(409, J{"errorMessage": "User exists with same email"})
				return
			}
		}
		u := &fakeKCUser{User: keycloak.User{ID: k.id(), Username: body["username"].(string), Email: email, Enabled: true, EmailVerified: body["emailVerified"] == true}}
		if creds, ok := body["credentials"].([]any); ok && len(creds) == 1 {
			u.password = creds[0].(J)["value"].(string)
			u.temporary = creds[0].(J)["temporary"] == true
		}
		rm.users[u.ID] = u
		rm.order = append(rm.order, u.ID)
		w.Header().Set("Location", k.URL+"/admin/realms/"+p[2]+"/users/"+u.ID)
		send(201, nil)
	case len(rest) == 1 && rest[0] == "users":
		q := r.URL.Query()
		var list []keycloak.User
		for _, id := range rm.order {
			u, ok := rm.users[id]
			if !ok || (q.Get("email") != "" && !strings.EqualFold(u.Email, q.Get("email"))) {
				continue
			}
			list = append(list, u.User)
		}
		first, limit := 0, len(list)
		fmt.Sscan(q.Get("first"), &first)
		fmt.Sscan(q.Get("max"), &limit)
		if first > len(list) {
			first = len(list)
		}
		end := min(len(list), first+limit)
		send(200, list[first:end])
	case len(rest) == 3 && rest[0] == "users" && rest[2] == "reset-password":
		u, ok := rm.users[rest[1]]
		if !ok {
			send(404, nil)
			return
		}
		u.password, u.temporary = body["value"].(string), body["temporary"] == true
		send(204, nil)
	case len(rest) == 5 && rest[0] == "users" && rest[2] == "role-mappings":
		u := rm.users[rest[1]]
		if u == nil {
			send(404, nil)
			return
		}
		u.roles = append(u.roles, "realm-admin")
		send(204, nil)
	default:
		send(404, J{"errorMessage": "not in the fake: " + r.Method + " " + r.URL.Path})
	}
}

// logoutToken signs a back-channel logout token for a realm.
func (k *fakeKeycloak) logoutToken(realm string, claims J) string {
	base := J{"iss": k.URL + "/realms/" + realm, "aud": "vaultdrive", "iat": time.Now().Unix(), "jti": "j1",
		"events": J{"http://schemas.openid.net/event/backchannel-logout": J{}}}
	for key, v := range claims {
		if v == nil {
			delete(base, key)
		} else {
			base[key] = v
		}
	}
	hb, _ := json.Marshal(J{"alg": "RS256", "kid": "k1", "typ": "logout+jwt"})
	cb, _ := json.Marshal(base)
	signed := b64(hb) + "." + b64(cb)
	digest := sha256.Sum256([]byte(signed))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, k.key, gocrypto.SHA256, digest[:])
	return signed + "." + b64(sig)
}

func postLogout(t *testing.T, base, token string) int {
	t.Helper()
	res, err := http.PostForm(base+"/api/auth/sso/backchannel-logout", url.Values{"logout_token": {token}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// addSSOMember makes a single sign-on member of an organization with a
// session, as a first sign-in through the provider would.
func addSSOMember(t *testing.T, c *client, st *store.Store, orgID, email, subject string) *client {
	t.Helper()
	userID, err := account.Create(st, account.Params{Name: email, Email: email, Password: []byte("pw " + email), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	m := c.as("", "")
	if status, _ := m.login(email, "pw "+email); status != 200 {
		t.Fatalf("%s login", email)
	}
	now := time.Now().Unix()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE users SET sso=1 WHERE id=?`, []any{userID}},
		{`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,1,0,1,0,0,?)`, []any{store.NewID(), orgID, userID, now}},
		{`INSERT INTO sso_subjects(org_id,subject,user_id,seen) VALUES(?,?,?,?)`, []any{orgID, subject, userID, now}},
	} {
		if _, err := st.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func realmSignedIn(c *client) bool {
	status, _ := c.call("GET", "/core/v4/users", nil)
	return status == 200
}

func TestOurSingleSignOn(t *testing.T) {
	kc := newFakeKeycloak(t)

	// Without the service, the panel says so and makes nothing.
	_, _, _, plain := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	orgID := plain.ok("POST", "/api/organizations", J{"Name": "Plain", "AdminEmail": "a@plain.test", "Invite": false})["ID"].(string)
	if got := plain.ok("GET", "/api/organizations/"+orgID+"/realm", nil); got["Available"] != false || got["Realm"] != nil {
		t.Fatalf("realm without the service: %v", got)
	}
	plain.want(409, "POST", "/api/organizations/"+orgID+"/realm", J{"EmailDomain": "plain.test"})

	c, st, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Keycloak: kc.client()})
	created := admin.ok("POST", "/api/organizations", J{"Name": "Acme Holding", "AdminEmail": "dana@acme.test", "Invite": false})
	orgID = created["ID"].(string)
	path := "/api/organizations/" + orgID + "/realm"
	admin.want(404, "GET", "/api/organizations/nope/realm", nil)
	if got := admin.ok("GET", path, nil); got["Available"] != true || got["Realm"] != nil {
		t.Fatalf("before: %v", got)
	}

	for name, bad := range map[string]J{
		"no domain":           {},
		"not a domain":        {"EmailDomain": "acme"},
		"a reserved realm":    {"EmailDomain": "acme.test", "Realm": "master"},
		"a bad realm name":    {"EmailDomain": "acme.test", "Realm": "Acme Holding"},
		"an admin elsewhere":  {"EmailDomain": "acme.test", "AdminEmail": "dana@other.test"},
		"an owner off-domain": {"EmailDomain": "other.test"},
	} {
		if status, res := admin.call("POST", path, bad); status != 400 {
			t.Fatalf("%s: %d %v", name, status, res)
		}
	}
	if len(kc.realms) != 0 {
		t.Fatalf("realms after refused requests: %v", kc.realms)
	}

	// A failure half way leaves no realm behind.
	kc.fail = "/client-secret"
	admin.want(502, "POST", path, J{"EmailDomain": "acme.test"})
	if len(kc.realms) != 0 {
		t.Fatal("a half-made realm was left behind")
	}

	// One click: the realm, its client, its administrator, and single sign-on.
	res := admin.ok("POST", path, J{"EmailDomain": "Acme.Test", "AdminName": "Dana Scully"})
	pw, _ := res["TemporaryPassword"].(string)
	if res["Realm"] != "acme-holding" || res["Issuer"] != kc.URL+"/realms/acme-holding" || res["AdminEmail"] != "dana@acme.test" ||
		len(pw) < 12 || res["TwoFactor"] != true || res["RequireSingleSignOn"] != true ||
		res["ConsoleURL"] != nil {
		t.Fatalf("created: %v", res)
	}
	rm := kc.realms["acme-holding"]
	if rm == nil || rm.rep["displayName"] != "Acme Holding" || rm.rep["registrationAllowed"] != false || !rm.twoFactor ||
		rm.rep["attributes"].(J)["frontendUrl"] != kc.URL {
		t.Fatalf("realm: %+v", rm)
	}
	// Names are optional, so a person made with a one-word name or none is
	// not stopped by Keycloak's "Update your profile" page.
	for _, a := range rm.profile["attributes"].([]any) {
		if a.(J)["required"] != nil {
			t.Fatalf("the realm still requires %v", a.(J)["name"])
		}
	}
	var cl J
	for _, x := range rm.clients {
		if x["clientId"] == "vaultdrive" {
			cl = x
		}
	}
	if cl == nil || cl["publicClient"] != false || fmt.Sprint(cl["redirectUris"]) != "[https://account.vault.test/api/auth/sso/callback https://drive.vault.test/]" ||
		cl["attributes"].(J)["backchannel.logout.url"] != "https://account.vault.test/api/auth/sso/backchannel-logout" ||
		cl["attributes"].(J)["pkce.code.challenge.method"] != "S256" {
		t.Fatalf("client: %v", cl)
	}
	if len(rm.users) != 1 {
		t.Fatalf("users: %v", rm.users)
	}
	for _, u := range rm.users {
		// A user of the realm, not its administrator: the operator's team
		// runs the realm.
		if u.Email != "dana@acme.test" || u.password != pw || !u.temporary || !u.EmailVerified || len(u.roles) != 0 {
			t.Fatalf("realm's first user: %+v", u)
		}
	}
	sso := admin.ok("GET", "/api/organizations/"+orgID+"/sso", nil)["SSO"].(J)
	if sso["Domain"] != "acme.test" || sso["Issuer"] != kc.URL+"/realms/acme-holding" || sso["ClientID"] != "vaultdrive" || sso["Enabled"] != true || sso["Required"] != true {
		t.Fatalf("single sign-on: %v", sso)
	}
	info := admin.ok("GET", path, nil)["Realm"].(J)
	if info["Name"] != "acme-holding" || info["TwoFactor"] != true || info["ConsoleURL"] == nil {
		t.Fatalf("status: %v", info)
	}
	admin.want(409, "POST", path, J{"EmailDomain": "acme.test"}) // already set up

	// Another organization cannot take the realm name or the domain.
	other := admin.ok("POST", "/api/organizations", J{"Name": "Other", "AdminEmail": "olga@acme2.test", "Invite": false})["ID"].(string)
	admin.want(409, "POST", "/api/organizations/"+other+"/realm", J{"EmailDomain": "acme2.test", "Realm": "acme-holding"})
	// Two-factor for new users can be turned off and on.
	if got := admin.ok("PUT", path, J{"TwoFactor": false})["Realm"].(J); got["TwoFactor"] != false || rm.twoFactor {
		t.Fatalf("two-factor off: %v", got)
	}
	admin.want(400, "PUT", path, J{})
	admin.ok("PUT", path, J{"TwoFactor": true})

	// A lost realm password: a new temporary one. A new address: a new administrator.
	again := admin.ok("POST", path+"/admin", J{"Email": "dana@acme.test"})
	if again["Created"] != false || again["TemporaryPassword"] == pw {
		t.Fatalf("reset: %v", again)
	}
	if added := admin.ok("POST", path+"/admin", J{"Email": "it@acme.test", "Name": "IT Desk"}); added["Created"] != true || len(rm.users) != 2 {
		t.Fatalf("new user: %v", added)
	}
	// No customer is ever made an administrator of the realm.
	for _, u := range rm.users {
		if len(u.roles) != 0 {
			t.Fatalf("a realm administrator: %+v", u)
		}
	}
	admin.want(400, "POST", path+"/admin", J{"Email": "it@elsewhere.test"})

	// Members follow the realm: disabled there, suspended here at the next sync.
	bob := addSSOMember(t, c, st, orgID, "bob@acme.test", "sub-bob")
	carol := addSSOMember(t, c, st, orgID, "carol@acme.test", "sub-carol")
	kc.mu.Lock()
	bobKC := &fakeKCUser{User: keycloak.User{ID: "kc-bob", Username: "bob@acme.test", Email: "bob@acme.test", Enabled: true}}
	rm.users["kc-bob"], rm.order = bobKC, append(rm.order, "kc-bob")
	rm.users["kc-carol"] = &fakeKCUser{User: keycloak.User{ID: "kc-carol", Username: "carol@acme.test", Email: "carol@acme.test", Enabled: true}}
	rm.order = append(rm.order, "kc-carol")
	kc.mu.Unlock()
	if got := admin.ok("POST", path+"/sync", nil); got["Deactivated"] != float64(0) || !realmSignedIn(bob) || !realmSignedIn(carol) {
		t.Fatalf("sync with everyone enabled: %v", got)
	}
	kc.mu.Lock()
	bobKC.Enabled = false
	delete(rm.users, "kc-carol") // deleted in the realm
	kc.mu.Unlock()
	if got := admin.ok("POST", path+"/sync", nil); got["Deactivated"] != float64(2) {
		t.Fatalf("sync after disabling: %v", got)
	}
	if realmSignedIn(bob) || realmSignedIn(carol) {
		t.Fatal("disabled members are still signed in")
	}
	if got := admin.ok("GET", path, nil)["Realm"].(J); got["Deactivated"] != float64(2) || got["SyncTime"] == float64(0) || got["SyncError"] != "" {
		t.Fatalf("status after sync: %v", got)
	}
	// Enabled again, Bob can sign in again; the owner is never touched.
	kc.mu.Lock()
	bobKC.Enabled = true
	kc.mu.Unlock()
	if got := admin.ok("POST", path+"/sync", nil); got["Reactivated"] != float64(1) {
		t.Fatalf("sync after enabling: %v", got)
	}
	var bobSuspended int
	st.DB.QueryRow(`SELECT suspended FROM users WHERE name='bob@acme.test'`).Scan(&bobSuspended)
	if bobSuspended != 0 {
		t.Fatal("bob is still suspended after being enabled again")
	}
	// He signs in again (through the realm; here with a session made directly).
	st.DB.Exec(`UPDATE users SET sso=0 WHERE name='bob@acme.test'`)
	st.DB.Exec(`UPDATE sso_providers SET required=0`)
	bob = bob.as("", "")
	if status, _ := bob.login("bob@acme.test", "pw bob@acme.test"); status != 200 {
		t.Fatal("bob cannot sign in after being enabled again")
	}
	st.DB.Exec(`UPDATE users SET sso=1 WHERE name='bob@acme.test'`)
	st.DB.Exec(`UPDATE sso_providers SET required=1`)
	var dana int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE name='dana@acme.test' AND suspended=0`).Scan(&dana)
	if dana != 1 {
		t.Fatal("the owner was suspended")
	}
	// A realm that answers with nobody changes nothing.
	kc.mu.Lock()
	saved := rm.users
	rm.users = map[string]*fakeKCUser{}
	kc.mu.Unlock()
	admin.want(502, "POST", path+"/sync", nil)
	if !realmSignedIn(bob) {
		t.Fatal("an empty realm answer suspended members")
	}
	kc.mu.Lock()
	rm.users = saved
	kc.mu.Unlock()

	// Back-channel logout: signing out at the realm signs out here.
	for name, tok := range map[string]string{
		"not a token":     "nope",
		"unknown issuer":  kc.logoutToken("acme-holding", J{"iss": "https://elsewhere.test/realms/x", "sub": "sub-bob"}),
		"another client":  kc.logoutToken("acme-holding", J{"aud": "other", "sub": "sub-bob"}),
		"no event":        kc.logoutToken("acme-holding", J{"events": J{}, "sub": "sub-bob"}),
		"a nonce":         kc.logoutToken("acme-holding", J{"nonce": "n", "sub": "sub-bob"}),
		"old":             kc.logoutToken("acme-holding", J{"iat": time.Now().Add(-time.Hour).Unix(), "sub": "sub-bob"}),
		"no subject":      kc.logoutToken("acme-holding", J{"sid": "s1"}),
		"a bad signature": kc.logoutToken("acme-holding", J{"sub": "sub-bob"}) + "x",
	} {
		if status := postLogout(t, c.base, tok); status != 400 {
			t.Fatalf("%s: %d", name, status)
		}
	}
	if !realmSignedIn(bob) {
		t.Fatal("a refused logout token signed bob out")
	}
	if status := postLogout(t, c.base, kc.logoutToken("acme-holding", J{"sub": "sub-unknown"})); status != 200 {
		t.Fatalf("logout for someone who never signed in: %d", status)
	}
	if status := postLogout(t, c.base, kc.logoutToken("acme-holding", J{"sub": "sub-bob", "sid": "s1"})); status != 200 {
		t.Fatalf("logout: %d", status)
	}
	if realmSignedIn(bob) {
		t.Fatal("bob is still signed in after signing out at the realm")
	}
	found := map[string]bool{}
	for _, e := range admin.ok("GET", "/api/audit", nil)["Events"].([]any) {
		found[e.(J)["Action"].(string)] = true
	}
	for _, want := range []string{"operator.org_realm_created", "operator.org_realm_admin", "operator.org_realm_synced",
		"sso.member_deactivated", "sso.member_reactivated", "sso.backchannel_logout"} {
		if !found[want] {
			t.Fatalf("%s is not in the audit log", want)
		}
	}

	// Removing it: the realm and the organization's single sign-on go.
	admin.want(400, "DELETE", path+"?confirm=wrong", nil)
	admin.ok("DELETE", path+"?confirm=acme-holding", nil)
	if _, ok := kc.realms["acme-holding"]; ok {
		t.Fatal("the realm is still there")
	}
	if got := admin.ok("GET", "/api/organizations/"+orgID+"/sso", nil); got["SSO"] != nil {
		t.Fatalf("single sign-on after removal: %v", got)
	}
	admin.want(404, "DELETE", path+"?confirm=acme-holding", nil)
	admin.want(404, "POST", path+"/sync", nil)

	// Deleting an organization deletes its realm too.
	admin.ok("POST", "/api/organizations/"+other+"/realm", J{"EmailDomain": "acme2.test"})
	if _, ok := kc.realms["other"]; !ok {
		t.Fatalf("realms: %v", kc.realms)
	}
	admin.ok("DELETE", "/api/organizations/"+other+"?confirm=Other", nil)
	if _, ok := kc.realms["other"]; ok {
		t.Fatal("the deleted organization's realm is still there")
	}
}

func TestAdminOrganizationWatermark(t *testing.T) {
	_, _, _, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20})
	orgID := admin.ok("POST", "/api/organizations", J{"Name": "Acme", "AdminEmail": "dana@acme.test", "Invite": false})["ID"].(string)
	path := "/api/organizations/" + orgID + "/watermark"
	admin.want(404, "GET", "/api/organizations/nope/watermark", nil)
	got := admin.ok("GET", path, nil)
	if got["Set"] != false || got["Policy"].(J)["Enabled"] != false || got["Default"].(J)["Template"] == "" {
		t.Fatalf("before: %v", got)
	}
	policy := got["Default"].(J)
	policy["Enabled"], policy["Locked"], policy["Template"] = true, true, "{email} · CONFIDENTIAL"
	admin.want(400, "PUT", path, J{"Policy": merge(policy, J{"Opacity": 5})})
	admin.want(400, "PUT", path, J{"Policy": merge(policy, J{"Color": "red"})})
	set := admin.ok("PUT", path, J{"Policy": policy})
	if set["Set"] != true || set["Policy"].(J)["Locked"] != true || set["Policy"].(J)["Template"] != "{email} · CONFIDENTIAL" {
		t.Fatalf("set: %v", set)
	}
	found := false
	for _, e := range admin.ok("GET", "/api/audit", nil)["Events"].([]any) {
		found = found || e.(J)["Action"] == "operator.org_watermark" && e.(J)["TenantID"] == orgID
	}
	if !found {
		t.Fatal("the change is not in the audit log")
	}
}

// A customer gets a web address under ours (drive.acme.vault.test). Once its
// DNS points here, on the operator's check or on its own a few minutes
// later, the realm's sign-in addresses follow.
func TestCustomerSubdomain(t *testing.T) {
	kc := newFakeKeycloak(t)
	dns := &fakeDNS{addrs: map[string][]string{"drive.vault.test": {"203.0.113.5"}}, cname: map[string]string{}}
	_, st, srv, admin := newAdminServer(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.vault.test", Resolver: dns, Keycloak: kc.client(), CertCheck: (&fakeCerts{noCert: map[string]bool{}}).check})
	if got := admin.ok("GET", "/api/overview", nil); got["CustomerDomain"] != "vault.test" {
		t.Fatalf("overview: %v", got)
	}
	orgID := admin.ok("POST", "/api/organizations", J{"Name": "Acme", "AdminEmail": "dana@acme.test", "Invite": false})["ID"].(string)
	domainPath := "/api/organizations/" + orgID + "/domain"
	for _, bad := range []string{"drive.vault.test", "sso.vault.test", "www.vault.test", "master.vault.test"} {
		admin.want(400, "PUT", domainPath, J{"Domain": bad})
	}
	admin.ok("PUT", domainPath, J{"Domain": "acme.vault.test"})
	admin.ok("POST", "/api/organizations/"+orgID+"/realm", J{"EmailDomain": "acme.test"})
	redirects := func() string {
		kc.mu.Lock()
		defer kc.mu.Unlock()
		for _, c := range kc.realms["acme"].clients {
			if c["clientId"] == "vaultdrive" {
				return fmt.Sprint(c["redirectUris"])
			}
		}
		return ""
	}
	// Not pointing here yet: only the server's own sign-in address.
	if d := admin.ok("POST", domainPath+"/check", nil)["Domain"].(J); d["Verified"] != false || redirects() != "[https://account.vault.test/api/auth/sso/callback https://drive.vault.test/]" {
		t.Fatalf("before DNS: %v %s", d, redirects())
	}
	// The wildcard record takes effect; the automatic check finds it.
	dns.mu.Lock()
	dns.cname["drive.acme.vault.test"], dns.cname["account.acme.vault.test"] = "drive.vault.test", "drive.vault.test"
	dns.mu.Unlock()
	srv.CheckPendingDomains(context.Background()) // checked less than five minutes ago: not yet
	if d := admin.ok("GET", domainPath, nil)["Domain"].(J); d["Verified"] != false {
		t.Fatalf("checked again too soon: %v", d)
	}
	if _, err := st.DB.Exec(`UPDATE org_domains SET checked=checked-600`); err != nil {
		t.Fatal(err)
	}
	srv.CheckPendingDomains(context.Background())
	if d := admin.ok("GET", domainPath, nil)["Domain"].(J); d["Verified"] != true {
		t.Fatalf("after DNS: %v", d)
	}
	if got := redirects(); got != "[https://account.vault.test/api/auth/sso/callback https://account.acme.vault.test/api/auth/sso/callback https://drive.vault.test/ https://drive.acme.vault.test/]" {
		t.Fatalf("redirects after verification: %s", got)
	}
	// Removing the address takes it out of the realm again.
	admin.ok("DELETE", domainPath, nil)
	if got := redirects(); got != "[https://account.vault.test/api/auth/sso/callback https://drive.vault.test/]" {
		t.Fatalf("redirects after removal: %s", got)
	}
}
