package server_test

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/license"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// licensed is a server that trusts a license key, with a clock the test
// moves, an operator, and alice owning the organization "Acme" with its key.
type licensed struct {
	t      *testing.T
	c      *client
	st     *store.Store
	a      *adminClient
	alice  *client
	orgID  string
	key    ed25519.PrivateKey
	clock  *atomic.Int64
	mails  fakeMailer
	serial int
}

func newLicensed(t *testing.T, cfg server.Config) *licensed {
	t.Helper()
	pub, priv, _ := license.GenerateKey()
	clock := &atomic.Int64{}
	clock.Store(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC).Unix())
	mails := make(fakeMailer, 16)
	cfg.LicenseKeys = []ed25519.PublicKey{pub}
	cfg.Now = func() time.Time { return time.Unix(clock.Load(), 0) }
	cfg.Mailer = mails
	c, st, _, a := newAdminServer(t, cfg)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	alice := c.as("", "")
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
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
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	l := &licensed{t: t, c: c, st: st, a: a, alice: alice, key: priv, clock: clock, mails: mails}
	if err := st.DB.QueryRow(`SELECT m.org_id FROM org_members m JOIN users u ON u.id=m.user_id WHERE u.name='alice'`).Scan(&l.orgID); err != nil {
		t.Fatal(err)
	}
	return l
}

func (l *licensed) now() time.Time { return time.Unix(l.clock.Load(), 0) }

// sign makes a license file with the trusted key.
func (l *licensed) sign(lic license.License) string {
	l.t.Helper()
	l.serial++
	if lic.ID == "" {
		lic.ID = "lic-" + string(rune('a'+l.serial))
	}
	if lic.Customer == "" {
		lic.Customer = "Acme Corp"
	}
	if lic.Issued == 0 {
		lic.Issued = l.now().Add(-time.Hour).Unix()
	}
	tok, err := license.Sign(lic, l.key)
	if err != nil {
		l.t.Fatal(err)
	}
	return license.File(lic, tok)
}

func (l *licensed) install(lic license.License) J {
	l.t.Helper()
	return l.a.ok("PUT", "/api/license", J{"License": l.sign(lic)})
}

// invite asks alice's organization to invite someone by email.
func (l *licensed) invite(email string, maxSpace int64) (int, J) {
	return l.alice.call("POST", "/core/v4/members", J{"Name": email, "MaxSpace": maxSpace, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false,
		"Invitation": J{"Email": email, "Data": `{"Address":"` + email + `","Revision":1}`, "Signature": "sig", "PrivateIntent": false}})
}

func wantRefused(t *testing.T, what string, status int, res J, wantStatus int, wantCode float64, msg string) {
	t.Helper()
	if status != wantStatus || res["Code"] != wantCode || !strings.Contains(res["Error"].(string), msg) {
		t.Fatalf("%s: %d %v, want %d %v %q", what, status, res, wantStatus, wantCode, msg)
	}
}

// The operator installs, lists and removes licenses; only licenses signed
// with a trusted key, for an organization on this server, are taken.
func TestLicenseOperatorRoutes(t *testing.T) {
	// Without a trusted key licensing is off.
	_, _, _, plain := newAdminServer(t, server.Config{})
	if got := plain.ok("GET", "/api/license", nil); got["Enabled"] != false || got["Server"] != nil {
		t.Fatalf("off: %v", got)
	}
	plain.want(409, "PUT", "/api/license", J{"License": "VDL1.x.y"})

	l := newLicensed(t, server.Config{})
	if got := l.a.ok("GET", "/api/license", nil); got["Enabled"] != true || got["Server"] != nil || len(got["Organizations"].([]any)) != 0 {
		t.Fatalf("none installed: %v", got)
	}
	// Refused: not a license, another vendor's key, an unknown organization.
	l.a.want(400, "PUT", "/api/license", J{"License": "hello"})
	_, otherKey, _ := license.GenerateKey()
	tok, _ := license.Sign(license.License{ID: "x", Customer: "x", Issued: 1}, otherKey)
	l.a.want(400, "PUT", "/api/license", J{"License": tok})
	l.a.want(400, "PUT", "/api/license", J{"License": l.sign(license.License{Org: "no-such-org"})})
	l.a.want(400, "PUT", "/api/license", "not an object")

	// A server license, for an on-premises customer.
	exp := l.now().Add(365 * 24 * time.Hour).Unix()
	got := l.install(license.License{ID: "onprem-1", Seats: 50, Storage: 10 << 40, Expires: exp, GraceDays: 30, Features: []string{"sso", "scim"}})
	if got["ID"] != "onprem-1" || got["OrganizationID"] != "" || got["Seats"].(float64) != 50 || got["SeatsUsed"].(float64) != 1 ||
		got["State"] != "active" || got["DaysLeft"].(float64) != 365 || got["Customer"] != "Acme Corp" {
		t.Fatalf("installed: %v", got)
	}
	// An organization's own license, for a hosted customer.
	got = l.install(license.License{ID: "acme-1", Org: l.orgID, Seats: 5, Expires: exp, GraceDays: 14})
	if got["OrganizationID"] != l.orgID || got["SeatsUsed"].(float64) != 1 || got["StorageUsed"].(float64) != 1<<30 {
		t.Fatalf("organization license: %v", got)
	}
	all := l.a.ok("GET", "/api/license", nil)
	if all["Server"].(J)["ID"] != "onprem-1" || len(all["Organizations"].([]any)) != 1 ||
		all["Organizations"].([]any)[0].(J)["OrganizationName"] != "Acme" {
		t.Fatalf("listed: %v", all)
	}
	orgs := l.a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)
	if lic, _ := orgs[0].(J)["License"].(J); lic == nil || lic["ID"] != "acme-1" || lic["State"] != "active" {
		t.Fatalf("the organization's license in the list: %v", orgs[0])
	}
	// The organization's members see the licensed seats.
	if org := l.alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); org["MaxMembers"].(float64) != 5 {
		t.Fatalf("seats as the organization sees them: %v", org)
	}
	// A renewal replaces the license in the same scope.
	l.install(license.License{ID: "acme-2", Org: l.orgID, Seats: 8, Expires: exp})
	if org := l.alice.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); org["MaxMembers"].(float64) != 8 {
		t.Fatalf("after renewal: %v", org)
	}

	// Removing.
	l.a.ok("DELETE", "/api/organizations/"+l.orgID+"/license", nil)
	l.a.want(404, "DELETE", "/api/organizations/"+l.orgID+"/license", nil)
	l.a.ok("DELETE", "/api/license", nil)
	l.a.want(404, "DELETE", "/api/license", nil)
	if all := l.a.ok("GET", "/api/license", nil); all["Server"] != nil || len(all["Organizations"].([]any)) != 0 {
		t.Fatalf("after removing: %v", all)
	}
	actions := map[string]int{}
	for _, e := range l.a.ok("GET", "/api/audit", nil)["Events"].([]any) {
		actions[e.(J)["Action"].(string)]++
	}
	if actions["operator.license_install"] != 3 || actions["operator.license_remove"] != 2 {
		t.Fatalf("audited: %v", actions)
	}
}

// An organization's license caps its seats and storage, whoever adds the
// user.
func TestLicenseOrganizationSeatsAndStorage(t *testing.T) {
	l := newLicensed(t, server.Config{})
	l.install(license.License{Org: l.orgID, Seats: 10, Storage: 1<<30 + 1<<20})
	status, res := l.invite("bo@corp.example", 2<<20)
	wantRefused(t, "more storage than licensed", status, res, 422, 2011, "storage")
	if _, res := l.invite("bo@corp.example", 1<<20); res["Code"] != float64(1000) {
		t.Fatalf("invite within the license: %v", res)
	}
	l.install(license.License{Org: l.orgID, Seats: 2})
	status, res = l.invite("cy@corp.example", 1<<20)
	wantRefused(t, "a third seat on two", status, res, 422, 2011, "seats")
	// The operator raising the organization's own limit does not beat the
	// license.
	l.a.ok("PUT", "/api/organizations/"+l.orgID+"/limits", J{"MaxMembers": 100, "MaxSpace": 0})
	status, res = l.invite("cy@corp.example", 1<<20)
	wantRefused(t, "after the operator's limit", status, res, 422, 2011, "seats")
	l.install(license.License{Org: l.orgID, Seats: 3})
	if _, res := l.invite("cy@corp.example", 1<<20); res["Code"] != float64(1000) {
		t.Fatalf("after more seats: %v", res)
	}
}

// A server license counts every account on the server: the operator
// creating an organization takes a seat.
func TestLicenseServerSeats(t *testing.T) {
	l := newLicensed(t, server.Config{SignupQuota: 1 << 20, PublicURL: "https://drive.test"})
	l.install(license.License{Seats: 2, Storage: 1<<30 + 3<<20})
	l.a.ok("POST", "/api/organizations", J{"Name": "Beta", "AdminEmail": "bea@beta.test", "MaxSpace": 1 << 30})
	got := l.a.want(409, "POST", "/api/organizations", J{"Name": "Gamma", "AdminEmail": "gil@gamma.test", "MaxSpace": 1 << 30})
	if !strings.Contains(got["Error"].(string), "seats") {
		t.Fatalf("no seat left: %v", got)
	}
	got = l.a.want(409, "POST", "/api/organizations", J{"Name": "Gamma", "AdminEmail": "gil@gamma.test", "MaxSpace": 1 << 30, "Invite": true})
	if !strings.Contains(got["Error"].(string), "seats") {
		t.Fatalf("no seat left, invited administrator: %v", got)
	}
	// The licensed storage bounds the quotas the operator hands out.
	var bea string
	l.st.DB.QueryRow(`SELECT id FROM users WHERE name='bea@beta.test'`).Scan(&bea)
	l.a.want(409, "PUT", "/api/users/"+bea+"/quota", J{"MaxSpace": 10 << 20})
	l.a.ok("PUT", "/api/users/"+bea+"/quota", J{"MaxSpace": 2 << 20})
	l.install(license.License{Seats: 3})
	l.a.ok("POST", "/api/organizations", J{"Name": "Gamma", "AdminEmail": "gil@gamma.test", "MaxSpace": 1 << 30})
	if st := l.a.ok("GET", "/api/license", nil)["Server"].(J); st["SeatsUsed"].(float64) != 3 {
		t.Fatalf("server seats used: %v", st)
	}
}

// After expiry the license keeps working through its grace period, then
// the organization is read-only: files can be read and deleted, not added.
func TestLicenseExpiryGraceAndReadOnly(t *testing.T) {
	l := newLicensed(t, server.Config{})
	v, root := l.alice.bootstrap()
	keep := l.alice.folder(v, root, "kept")
	day := int64(24 * 60 * 60)
	now := l.now().Unix()
	l.install(license.License{Org: l.orgID, Seats: 10, Issued: now - 400*day, Expires: now - 10*day, GraceDays: 30})
	if st := l.a.ok("GET", "/api/license", nil)["Organizations"].([]any)[0].(J); st["State"] != "grace" || st["DaysLeft"].(float64) != 20 {
		t.Fatalf("in grace: %v", st)
	}
	l.alice.folder(v, root, "in grace")
	if _, res := l.invite("bo@corp.example", 1<<20); res["Code"] != float64(1000) {
		t.Fatalf("invite in grace: %v", res)
	}

	l.clock.Add(21 * day)
	if st := l.a.ok("GET", "/api/license", nil)["Organizations"].([]any)[0].(J); st["State"] != "read_only" || st["DaysLeft"].(float64) != 0 {
		t.Fatalf("after grace: %v", st)
	}
	vp := "/drive/v2/volumes/" + v
	status, res := l.alice.call("POST", vp+"/folders", J{"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "Name": "enc:new", "Hash": "hash:new"})
	wantRefused(t, "a folder when read-only", status, res, 422, 2011, "license has expired")
	status, res = l.alice.call("POST", vp+"/files", quotaDraftBody(root, "f.bin", randBytes(96), "client-1"))
	wantRefused(t, "a file when read-only", status, res, 422, 2011, "license has expired")
	status, res = l.alice.call("POST", "/drive/blocks", J{"AddressID": "a", "VolumeID": v, "LinkID": root, "RevisionID": "r",
		"BlockList": []J{{"Index": 1, "Hash": "h", "EncSignature": "s", "Size": 10, "Verifier": J{"Token": "t"}}}})
	if status == 200 {
		t.Fatalf("block upload when read-only: %v", res)
	}
	status, res = l.invite("cy@corp.example", 1<<20)
	wantRefused(t, "an invitation when read-only", status, res, 422, 2011, "license has expired")
	// Reading goes on.
	if kids := l.alice.children(v, root); len(kids) != 2 {
		t.Fatalf("children when read-only: %v", kids)
	}
	l.alice.links(v, keep)
	// Another organization on the server is not affected.
	if _, err := account.Create(l.st, account.Params{Name: "zoe", Email: "zoe@other.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	zoe := l.c.as("", "")
	zoe.login("zoe", "correct horse")
	zv, zroot := zoe.bootstrap()
	zoe.folder(zv, zroot, "fine")

	// Renewing lifts it at once.
	l.install(license.License{Org: l.orgID, Seats: 10, Expires: l.now().Unix() + 365*day})
	l.alice.folder(v, root, "renewed")
}

// A license that leaves out a feature turns its set-up off.
func TestLicenseFeatures(t *testing.T) {
	idp := newFakeIdP(t)
	l := newLicensed(t, server.Config{})
	sso := J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"}
	l.install(license.License{Org: l.orgID, Features: []string{"scim"}})
	l.a.want(403, "PUT", "/api/organizations/"+l.orgID+"/sso", sso)
	l.install(license.License{Org: l.orgID, Features: []string{"sso"}})
	l.a.ok("PUT", "/api/organizations/"+l.orgID+"/sso", sso)
	l.alice.refused("POST", "/core/v4/organizations/scim", J{"Password": "acme-scim-token-0123456789abcdef"}, 403, 2011)
	l.alice.refused("PUT", "/core/v4/organizations/scim", J{"State": 1, "Password": "acme-scim-token-0123456789abcdef"}, 403, 2011)
	l.install(license.License{Org: l.orgID})
	l.alice.ok("POST", "/core/v4/organizations/scim", J{"Password": "acme-scim-token-0123456789abcdef"})
}

// A SCIM provider's users take seats when provisioned, before their first
// sign-in, and reactivating one needs a seat again.
func TestLicenseSCIMSeats(t *testing.T) {
	idp := newFakeIdP(t)
	l := newLicensed(t, server.Config{})
	l.a.ok("PUT", "/api/organizations/"+l.orgID+"/sso", J{"Domain": "acme.test", "Issuer": idp.URL, "ClientID": "vaultdrive", "ClientSecret": "idp-secret"})
	token := "acme-scim-token-0123456789abcdef"
	l.alice.ok("POST", "/core/v4/organizations/scim", J{"Password": token})
	l.install(license.License{Org: l.orgID, Seats: 2})
	scim := func(method, path string, body any) (int, J) {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		status, _, res := l.c.as("", "").callRaw(method, "/scim/v2"+path, raw, map[string]string{"Authorization": "Bearer " + token})
		out := J{}
		json.Unmarshal(res, &out)
		return status, out
	}
	status, res := scim("POST", "/Users", J{"userName": "bo@acme.test", "active": true})
	if status != 201 {
		t.Fatalf("first provisioned user: %d %v", status, res)
	}
	bo := res["id"].(string)
	status, res = scim("POST", "/Users", J{"userName": "cy@acme.test", "active": true})
	if status != 403 || !strings.Contains(res["detail"].(string), "seats") {
		t.Fatalf("over the seats: %d %v", status, res)
	}
	// An inactive entry takes no seat.
	if status, res = scim("POST", "/Users", J{"userName": "cy@acme.test", "active": false}); status != 201 {
		t.Fatalf("inactive entry: %d %v", status, res)
	}
	cy := res["id"].(string)
	if status, res = scim("PATCH", "/Users/"+cy, J{"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []J{{"op": "replace", "path": "active", "value": true}}}); status != 403 {
		t.Fatalf("reactivating without a seat: %d %v", status, res)
	}
	// Deactivating bo frees the seat bo held, before an account existed.
	if status, res = scim("PATCH", "/Users/"+bo, J{"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []J{{"op": "replace", "path": "active", "value": false}}}); status != 200 {
		t.Fatalf("deactivate: %d %v", status, res)
	}
	if status, res = scim("PATCH", "/Users/"+cy, J{"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []J{{"op": "replace", "path": "active", "value": true}}}); status != 200 {
		t.Fatalf("reactivating with a free seat: %d %v", status, res)
	}
}

// An organization's administrators see the license that covers them: their
// own in full, the server's without its usage.
func TestOrganizationSeesItsLicense(t *testing.T) {
	l := newLicensed(t, server.Config{})
	if got := l.alice.ok("GET", "/core/v4/organizations/license", nil); got["License"] != nil {
		t.Fatalf("no license: %v", got)
	}
	l.install(license.License{Seats: 100, Expires: l.now().Add(48 * time.Hour).Unix(), GraceDays: 30})
	got := l.alice.ok("GET", "/core/v4/organizations/license", nil)["License"].(J)
	if got["State"] != "active" || got["OrganizationID"] != "" || got["SeatsUsed"] != nil {
		t.Fatalf("server license: %v", got)
	}
	l.install(license.License{Org: l.orgID, Seats: 5, Features: []string{"sso"}})
	got = l.alice.ok("GET", "/core/v4/organizations/license", nil)["License"].(J)
	if got["OrganizationID"] != l.orgID || got["Seats"] != float64(5) || got["SeatsUsed"] != float64(1) {
		t.Fatalf("organization license: %v", got)
	}
	// The overview's Subscription card shows the same license.
	sub := l.alice.ok("GET", "/core/v4/organizations/overview", nil)["Overview"].(J)["Subscription"].(J)
	if lic, _ := sub["License"].(J); lic == nil || lic["ID"] != got["ID"] || lic["Seats"] != float64(5) {
		t.Fatalf("overview subscription: %v", sub)
	}
	l.c.as("", "").refused("GET", "/core/v4/organizations/license", nil, 401, 401)
}
