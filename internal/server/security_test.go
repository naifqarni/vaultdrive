package server_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Regression tests for the findings in docs/security-review.md.

// draftFile creates a draft file in a folder and returns its link and revision IDs and its verification code.
func (c *client) draftFile(v, parent, name string) (linkID, revID string, code []byte) {
	c.t.Helper()
	ckp := randBytes(96)
	file := c.ok("POST", "/drive/v2/volumes/"+v+"/files", J{"ParentLinkID": parent, "Name": "enc:" + name, "Hash": "hash:" + name,
		"MIMEType": "text/plain", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp)})["File"].(J)
	return file["ID"].(string), file["RevisionID"].(string), ckp[len(ckp)-32:]
}

// twoUsers starts a server with alice and bob signed in.
func twoUsers(t *testing.T) (alice, bob *client) {
	alice, st := newServer(t)
	bob = &client{t: t, base: alice.base}
	for _, u := range []*struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password " + u.name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, res := u.c.login(u.name, "password "+u.name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	return alice, bob
}

// A volume owner must not be able to request upload URLs for a revision
// that lives in someone else's volume by naming their own volume.
func TestBlockUploadStaysInVolume(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	linkID, revID, _ := alice.draftFile(v, root, "secret")
	bv, _ := bob.bootstrap()
	status, res := bob.call("POST", "/drive/blocks", J{"VolumeID": bv, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1}}})
	if status != 422 || code(res) != 2501 {
		t.Fatalf("bob got upload URLs for alice's draft: %d %v", status, res)
	}
	// Nor through his own volume with a link ID from another volume elsewhere.
	if status, res := bob.call("GET", "/drive/v2/volumes/"+bv+"/links/"+linkID+"/revisions/"+revID+"/verification", nil); status != 422 || code(res) != 2501 {
		t.Fatalf("verification of a foreign link: %d %v", status, res)
	}
}

// After a revision is committed, its blocks cannot be replaced with an
// upload token that has not expired yet.
func TestCommittedBlocksAreImmutable(t *testing.T) {
	c, v, root := setup(t)
	linkID, revID, vcode := c.draftFile(v, root, "file")
	block := randBytes(1000)
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "Verifier": J{"Token": xor32(vcode, block)}}}})
	l := up["UploadLinks"].([]any)[0].(J)
	if status, body := c.storage("POST", l["BareURL"].(string), l["Token"].(string), block); status != 200 {
		t.Fatalf("upload: %d %s", status, body)
	}
	c.ok("PUT", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m"})

	other := randBytes(1000)
	copy(other, block[:32]) // passes the verifier check
	if status, body := c.storage("POST", l["BareURL"].(string), l["Token"].(string), other); status != 422 {
		t.Fatalf("overwrite of a committed block: %d %s", status, body)
	}
	rev := c.ok("GET", "/drive/v2/volumes/"+v+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)
	b := rev["Blocks"].([]any)[0].(J)
	if status, data := c.storage("GET", b["BareURL"].(string), b["Token"].(string), nil); status != 200 || string(data) != string(block) {
		t.Fatal("committed block content changed")
	}
}

// Failed logins count against the account, not against the exact text
// typed: changing case, adding spaces or using the address instead of the
// username must not reset the limit.
func TestLoginLimitPerAccount(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	variants := []string{"alice", "Alice", " alice", "alice ", "ALICE", "alice@example.test", "Alice@Example.test", "  alice", "alice  ", " alice "}
	for _, name := range variants {
		if status, res := c.login(name, "wrong guess"); status != 422 || code(res) != 8002 {
			t.Fatalf("wrong password as %q: %d %v", name, status, res)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != 422 || code(res) != 2028 {
		t.Fatalf("login after 10 failures under other spellings: %d %v", status, res)
	}
	// Another account is not affected.
	if _, err := account.Create(st, account.Params{Name: "bob", Email: "bob@example.test", Password: []byte("password bob"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := (&client{t: t, base: c.base}).login("bob", "password bob"); status != 200 {
		t.Fatalf("bob login: %d %v", status, res)
	}
}

// Unauthenticated SRP challenges are bounded, so a flood of /auth/info
// requests cannot grow memory without limit.
func TestPendingSRPChallengesAreBounded(t *testing.T) {
	defer server.SetMaxPendingSRP(3)()
	c, _ := newServer(t)
	for i := 0; i < 3; i++ {
		c.ok("POST", "/core/v4/auth/info", J{"Username": "nobody"})
	}
	if status, res := c.call("POST", "/core/v4/auth/info", J{"Username": "nobody"}); status != 422 || code(res) != 2028 {
		t.Fatalf("challenge past the cap: %d %v", status, res)
	}
}

// With sign-up disabled, the availability checks must not reveal which
// usernames and addresses have accounts (POST /auth/info hides this too).
func TestAvailabilityChecksNeedSignup(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/core/v4/users/available?Name=alice", "/core/v4/users/available?Name=nobody",
		"/core/v4/users/availableExternal?Name=alice@example.test", "/core/v4/users/availableExternal?Name=nobody@example.test"} {
		c.refused("GET", path, nil, 422, 12087)
	}
}

// failLogin sends a sign-in with a wrong proof without computing one.
func (c *client) failLogin(name string) (int, J) {
	c.t.Helper()
	info := c.ok("POST", "/core/v4/auth/info", J{"Username": name, "Intent": "Proton"})
	return c.call("POST", "/core/v4/auth", J{
		"Username": name, "SRPSession": info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(randBytes(256)),
		"ClientProof":     base64.StdEncoding.EncodeToString(randBytes(256)),
	})
}

// Finding 6: requests without a session are limited per client address, and
// the refusal is 422 with code 2028 and no Retry-After.
func TestAnonymousRateLimit(t *testing.T) {
	c, _, _ := newServerWith(t, server.Config{AnonRateLimit: 5})
	for i := 0; i < 5; i++ {
		c.ok("GET", "/core/v4/auth/modulus", nil)
	}
	req, _ := http.NewRequest("GET", c.base+"/core/v4/auth/modulus", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 422 || resp.Header.Get("Retry-After") != "" {
		t.Fatalf("over the limit: %d, Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	c.refused("POST", "/core/v4/auth/info", J{"Username": "alice"}, 422, 2028)
	c.refused("GET", "/drive/urls/abcdefghij/info", nil, 422, 2028)

	// Another client behind the (trusted, loopback) proxy has its own allowance.
	other := &client{t: t, base: c.base, xff: "198.51.100.7"}
	other.ok("GET", "/core/v4/auth/modulus", nil)
	// A client that names itself in X-Forwarded-For through the proxy is
	// still known by the address the proxy saw.
	spoof := &client{t: t, base: c.base, xff: "203.0.113.9, 198.51.100.7"}
	for i := 0; i < 4; i++ {
		spoof.ok("GET", "/core/v4/auth/modulus", nil)
	}
	spoof.refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
}

// Without trusted proxies, X-Forwarded-For is ignored.
func TestForwardedForNeedsTrustedProxy(t *testing.T) {
	c, _, _ := newServerWith(t, server.Config{AnonRateLimit: 2, TrustedProxies: []netip.Prefix{}})
	for i := 0; i < 2; i++ {
		(&client{t: t, base: c.base, xff: "198.51.100." + strconv.Itoa(i)}).ok("GET", "/core/v4/auth/modulus", nil)
	}
	(&client{t: t, base: c.base, xff: "198.51.100.99"}).refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
}

// An address many people share (an office's NAT) has their allowances
// together: requests without a session and failed sign-ins scale with the
// people behind it; other addresses and the per-account limits do not.
func TestSharedAddressAllowances(t *testing.T) {
	office := netip.MustParsePrefix("203.0.113.0/28")
	c, st, _ := newServerWith(t, server.Config{AnonRateLimit: 3, SharedAddresses: []server.SharedAddress{
		{Prefix: office, People: 4},
		{Prefix: netip.MustParsePrefix("203.0.113.9/32"), People: 2}, // the more specific entry wins
	}})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	nat := &client{t: t, base: c.base, xff: "203.0.113.5"}
	for i := 0; i < 12; i++ {
		nat.ok("GET", "/core/v4/auth/modulus", nil)
	}
	nat.refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
	small := &client{t: t, base: c.base, xff: "203.0.113.9"}
	for i := 0; i < 6; i++ {
		small.ok("GET", "/core/v4/auth/modulus", nil)
	}
	small.refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
	alone := &client{t: t, base: c.base, xff: "198.51.100.20"}
	for i := 0; i < 3; i++ {
		alone.ok("GET", "/core/v4/auth/modulus", nil)
	}
	alone.refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
}

// IPv6 clients are counted by /64, so a listed IPv6 address raises the
// allowance of its /64, whichever address of it the request comes from.
func TestSharedAddressIPv6By64(t *testing.T) {
	c, _, _ := newServerWith(t, server.Config{AnonRateLimit: 2, SharedAddresses: []server.SharedAddress{
		{Prefix: netip.MustParsePrefix("2001:db8:1:2::7/128"), People: 3},
	}})
	for i := 0; i < 6; i++ { // two other addresses of the /64, taking turns
		(&client{t: t, base: c.base, xff: "2001:db8:1:2::" + strconv.Itoa(100+i%2)}).ok("GET", "/core/v4/auth/modulus", nil)
	}
	(&client{t: t, base: c.base, xff: "2001:db8:1:2::7"}).refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
	other := &client{t: t, base: c.base, xff: "2001:db8:1:3::7"}
	other.ok("GET", "/core/v4/auth/modulus", nil)
	other.ok("GET", "/core/v4/auth/modulus", nil)
	other.refused("GET", "/core/v4/auth/modulus", nil, 422, 2028)
}

// Failed sign-ins from a shared address: the address takes its people's
// failures, but one account still locks after its own ten.
func TestSharedAddressLoginFailures(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{SharedAddresses: []server.SharedAddress{{Prefix: netip.MustParsePrefix("203.0.113.7/32"), People: 3}}})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	nat := &client{t: t, base: c.base, xff: "203.0.113.7"}
	for i := 0; i < 10; i++ {
		nat.failLogin("alice")
	}
	if status, res := nat.failLogin("alice"); status != 422 || code(res) != 2028 {
		t.Fatalf("one account behind a shared address not throttled: %d %v", status, res)
	}
	// 30 failures lock a single address; this one stands for three people.
	for i := 0; i < 80; i++ {
		if status, res := nat.failLogin("user" + strconv.Itoa(i)); status != 422 || code(res) != 8002 {
			t.Fatalf("failure %d from the office refused early: %d %v", i, status, res)
		}
	}
	if status, res := nat.failLogin("someone-new"); status != 422 || code(res) != 2028 {
		t.Fatalf("office address not throttled at 90 failures: %d %v", status, res)
	}
}

// Finding 6: failing sign-ins from one address locks out that address, not
// the account; the account locks only after failures from many addresses.
func TestLoginLockoutNeedsManyAddresses(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	attacker := &client{t: t, base: c.base, xff: "203.0.113.1"}
	for i := 0; i < 10; i++ {
		if status, res := attacker.failLogin("alice"); status != 422 || code(res) != 8002 {
			t.Fatalf("failed login %d: %d %v", i, status, res)
		}
	}
	if status, res := attacker.failLogin("alice"); status != 422 || code(res) != 2028 {
		t.Fatalf("attacker not throttled: %d %v", status, res)
	}
	alice := &client{t: t, base: c.base, xff: "198.51.100.1"}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("alice locked out by someone else's failures: %d %v", status, res)
	}

	// Spraying many names from one address stops at the address limit.
	sprayer := &client{t: t, base: c.base, xff: "203.0.113.2"}
	for i := 0; i < 30; i++ {
		sprayer.failLogin("user" + strconv.Itoa(i))
	}
	if status, res := sprayer.failLogin("someone-new"); status != 422 || code(res) != 2028 {
		t.Fatalf("sprayer not throttled: %d %v", status, res)
	}

	// Ten addresses with ten failures each lock the account everywhere.
	for a := 10; a < 20; a++ {
		bot := &client{t: t, base: c.base, xff: "192.0.2." + strconv.Itoa(a)}
		for i := 0; i < 10; i++ {
			bot.failLogin("alice")
		}
	}
	late := &client{t: t, base: c.base, xff: "198.51.100.2"}
	if status, res := late.login("alice", "correct horse"); status != 422 || code(res) != 2028 {
		t.Fatalf("account not locked after distributed failures: %d %v", status, res)
	}
}

// Finding 7: a new login password ends every other session, and refreshing
// cannot keep a session alive past its absolute lifetime.
func TestPasswordChangeEndsOtherSessions(t *testing.T) {
	c, st := newAlice(t)
	other := &client{t: t, base: c.base}
	if status, res := other.login("alice", "correct horse"); status != 200 {
		t.Fatalf("second login: %v", res)
	}
	other.ok("GET", "/core/v4/users", nil)
	c.ok("PUT", "/core/v4/settings/password", merge(J{"Auth": verifierFor(t, c, "new horse")}, c.proof("correct horse")))
	if status, _ := other.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("other session survived the password change: %d", status)
	}
	c.ok("GET", "/core/v4/users", nil)

	_, res := c.login("alice", "new horse")
	if _, err := st.SystemQ("test").Exec(`UPDATE sessions SET created=created-200*86400 WHERE uid=?`, c.uid); err != nil {
		t.Fatal(err)
	}
	c.refused("POST", "/auth/v4/refresh", J{"UID": c.uid, "RefreshToken": res["RefreshToken"]}, 422, 10013)
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("expired session still works: %d", status)
	}
}

// Finding 8: the first key of an address needs no password, any further key
// (which could replace the key people encrypt to) does.
func TestExtraAddressKeyNeedsPassword(t *testing.T) {
	c, st := newAlice(t)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	id := addr["ID"].(string)
	uk, err := c.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	kr, _ := crypto.NewKeyRing(uk)
	if _, err := st.SystemQ("test").Exec(`DELETE FROM address_keys WHERE address_id=?`, id); err != nil {
		t.Fatal(err)
	}
	c.ok("POST", "/core/v4/keys/address", addressKey(t, kr, id, "alice@example.test", 1))
	c.refused("POST", "/core/v4/keys/address", addressKey(t, kr, id, "alice@example.test", 1), 403, 9101)
	c.refused("POST", "/core/v4/keys", addressKey(t, kr, id, "alice@example.test", 0), 403, 9101)
	c.refused("POST", "/core/v4/keys/address", merge(addressKey(t, kr, id, "alice@example.test", 1), c.proof("wrong")), 422, 8002)
	c.ok("PUT", "/core/v4/users/unlock", c.proof("correct horse"))
	c.ok("POST", "/core/v4/keys/address", addressKey(t, kr, id, "alice@example.test", 1))
}

// Finding 9: string fields have size limits and links are capped per user.
func TestMetadataLimits(t *testing.T) {
	c, st, _ := newServerWith(t, server.Config{MaxLinks: 4})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	folder := func(name string, extra J) (int, J) {
		return c.call("POST", "/drive/v2/volumes/"+v+"/folders", merge(J{
			"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"Name": "enc:" + name, "Hash": "hash:" + name}, extra))
	}
	if status, res := folder(strings.Repeat("n", 70<<10), nil); status != 422 || code(res) != 2001 {
		t.Fatalf("oversized name: %d %v", status, res)
	}
	if status, res := folder("big-xattr", J{"XAttr": strings.Repeat("x", 2<<20)}); status != 422 || code(res) != 2001 {
		t.Fatalf("oversized xattr: %d %v", status, res)
	}
	if status, res := folder("xattr", J{"XAttr": strings.Repeat("x", 200<<10)}); status != 200 {
		t.Fatalf("large xattr: %d %v", status, res)
	}
	// The root and that folder make 2 of 4 links.
	c.folder(v, root, "three")
	c.draftFile(v, root, "four") // drafts count too
	if status, res := folder("five", nil); status != 422 || code(res) != 200002 {
		t.Fatalf("link cap: %d %v", status, res)
	}
	if status, res := c.call("POST", "/drive/v2/volumes/"+v+"/files", J{"ParentLinkID": root, "Name": "enc:six", "Hash": "hash:six",
		"MIMEType": "text/plain", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(96))}); status != 422 || code(res) != 200002 {
		t.Fatalf("link cap for files: %d %v", status, res)
	}
}

// F5 (security review 2026-12-25): a client flooding the anonymous limiter
// from many addresses, such as the /64s of one IPv6 allocation, used to fill
// its table and then have every new client refused. The oldest buckets now
// make room, so a fresh client is still served, and a client that used up
// its allowance is still limited.
func TestAnonLimiterFloodDoesNotLockOutNewClients(t *testing.T) {
	defer server.SetMaxBuckets(256)()
	_, _, srv := newServerWith(t, server.Config{AnonRateLimit: 2})
	get := func(xff string) int {
		r := httptest.NewRequest("GET", "/core/v4/auth/modulus", nil)
		r.RemoteAddr = "127.0.0.1:4000" // the proxy
		r.Header.Set("X-Forwarded-For", xff)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code
	}
	// One /64 after another, each using its whole allowance.
	for i := range 4000 {
		ip := fmt.Sprintf("2001:db8:%x:%x::1", i>>16, i&0xffff)
		get(ip)
		get(ip)
	}
	if code := get("2001:db8:ffff:1::1"); code != 200 {
		t.Fatalf("a new client after the flood: %d", code)
	}
	if code := get("198.51.100.20"); code != 200 {
		t.Fatalf("a new IPv4 client after the flood: %d", code)
	}
	// The limit itself still holds.
	get("198.51.100.20")
	if code := get("198.51.100.20"); code != 422 {
		t.Fatalf("over the limit: %d", code)
	}
}

// The browser routes of single sign-on and the back-channel logout need no
// session, and used to skip the per-address limit (security review
// 2026-12-25, F3): every request looked up providers or challenges and could
// make the server call an identity provider.
func TestSSORawRoutesRateLimited(t *testing.T) {
	_, _, srv := newServerWith(t, server.Config{AnonRateLimit: 2})
	do := func(method, path, ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = "127.0.0.1:4000"
		r.Header.Set("X-Forwarded-For", ip)
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/auth/sso/org", "/auth/sso/callback?state=x&code=y", "/auth/sso/abcdefghijklmnop"} {
		ip := "198.51.100." + strconv.Itoa(len(path))
		for i := range 2 {
			if w := do("GET", path, ip); w.Code == 422 {
				t.Fatalf("%s: request %d refused: %s", path, i, w.Body)
			}
		}
		if w := do("GET", path, ip); w.Code != 422 || !strings.Contains(w.Body.String(), "2028") {
			t.Fatalf("%s over the limit: %d %s", path, w.Code, w.Body)
		}
		// Another address is not affected.
		if w := do("GET", path, "203.0.113.1"+strconv.Itoa(len(path))); w.Code == 422 {
			t.Fatalf("%s: another address refused", path)
		}
	}
	// The sign-in page's question whether to show its single sign-on button
	// is answered over the limit too, so the button does not disappear.
	if w := do("GET", "/auth/sso/org?check=1", "198.51.100.13"); w.Code != 200 {
		t.Fatalf("check over the limit: %d %s", w.Code, w.Body)
	}

	// Back-channel logouts have a larger allowance of their own, and are
	// then refused with 429 and Retry-After.
	refused := 0
	for range 700 {
		if w := do("POST", "/auth/sso/backchannel-logout", "198.51.100.200"); w.Code == 429 {
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("no Retry-After")
			}
			refused++
		}
	}
	if refused == 0 || refused > 150 {
		t.Fatalf("%d of 700 back-channel logouts refused", refused)
	}
	if w := do("POST", "/auth/sso/backchannel-logout", "198.51.100.201"); w.Code == 429 {
		t.Fatal("another provider was refused")
	}
}
