package server_test

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// newPerson creates an account and signs it in on a client of its own.
func newPerson(t *testing.T, st *store.Store, base *client, name, email string) *client {
	t.Helper()
	if _, err := account.Create(st, account.Params{Name: name, Email: email, Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	c := base.as("", "")
	if status, res := c.login(name, "password "+name); status != 200 {
		t.Fatalf("login %s: %v", name, res)
	}
	return c
}

var drives = map[*client][2]string{}

// sharedFolder makes a folder in the caller's drive and shares it.
func sharedFolder(c *client, name string) string {
	c.t.Helper()
	d, ok := drives[c]
	if !ok {
		v, root := c.bootstrap()
		d = [2]string{v, root}
		drives[c] = d
	}
	return c.newShare(d[0], c.folder(d[0], d[1], name))
}

func inviteBody(from, to string, perms int) J {
	return J{"Invitation": J{"InviterEmail": from, "InviteeEmail": to, "Permissions": perms,
		"KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}}
}

func orgEventTypes(c *client) map[string]int {
	c.t.Helper()
	out := map[string]int{}
	for _, it := range c.ok("GET", "/account/organization/events/organization", nil)["Items"].([]any) {
		out[it.(J)["EventType"].(string)]++
	}
	return out
}

// Organizations are isolated by default; their administrators link them by
// agreement, and choose how far members may share outside.
func TestOrganizationLinksAndSharingPolicy(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	carol := newPerson(t, st, base, "carol", "carol@home.test")
	dave := newPerson(t, st, base, "dave", "dave@home.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")

	// Personal accounts find each other and share as before.
	carol.ok("GET", "/core/v4/keys/all?Email=dave@home.test", nil)
	carolShare := sharedFolder(carol, "family")
	carol.ok("POST", "/drive/v2/shares/"+carolShare+"/invitations", inviteBody("carol@home.test", "dave@home.test", 4))
	_ = dave

	// Two organizations do not see each other's accounts, nor a personal one.
	alice.refused("GET", "/core/v4/keys/all?Email=mallory@rival.test", nil, 422, 33102)
	alice.refused("GET", "/core/v4/keys?Email=mallory@rival.test", nil, 422, 33102)
	alice.refused("GET", "/core/v4/keys/all?Email=carol@home.test", nil, 422, 33102)
	carol.refused("GET", "/core/v4/keys/all?Email=alice@acme.test", nil, 422, 33102)
	mallory.refused("GET", "/core/v4/keys/all?Email=alice@acme.test", nil, 422, 33102)
	alice.ok("GET", "/core/v4/keys/all?Email=alice@acme.test", nil)
	share := sharedFolder(alice, "plans")
	alice.refused("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 4), 422, 2501)
	if orgEventTypes(alice)["drive.share_outside_refused"] != 1 {
		t.Fatalf("the refused share is not in Acme's audit log: %v", orgEventTypes(alice))
	}

	// Only administrators of real organizations link.
	carol.refused("POST", "/core/v4/organizations/links", nil, 422, 2011)
	links := "/core/v4/organizations/links"
	req := alice.ok("POST", links, nil)
	code := req["LinkCode"].(string)
	if req["Link"].(J)["State"] != float64(1) || code == "" {
		t.Fatalf("link request: %v", req)
	}
	alice.refused("POST", links+"/accept", J{"LinkCode": code}, 422, 2011)
	mallory.refused("POST", links+"/accept", J{"LinkCode": "vdlink-wrong"}, 422, 2001)
	carol.refused("POST", links+"/accept", J{"LinkCode": code}, 422, 2011)
	acc := mallory.ok("POST", links+"/accept", J{"LinkCode": code})["Link"].(J)
	if acc["State"] != float64(2) || acc["PeerOrganizationName"] != "Acme" {
		t.Fatalf("accepted link: %v", acc)
	}
	mallory.refused("POST", links+"/accept", J{"LinkCode": code}, 422, 2001) // one use
	list := alice.ok("GET", links, nil)["Links"].([]any)
	if len(list) != 1 || list[0].(J)["PeerOrganizationName"] != "Rival" || list[0].(J)["RequestedByUs"] != true {
		t.Fatalf("Acme's links: %v", list)
	}
	linkID := list[0].(J)["LinkID"].(string)
	if ev := orgEventTypes(alice); ev["organization.link_request"] != 1 || ev["organization.link_accepted"] != 1 {
		t.Fatalf("link events in Acme's log: %v", ev)
	}
	if ev := orgEventTypes(mallory); ev["organization.link_accept"] != 1 {
		t.Fatalf("link events in Rival's log: %v", ev)
	}

	// Linked: members find and share with each other; others still don't.
	alice.ok("GET", "/core/v4/keys/all?Email=mallory@rival.test", nil)
	mallory.ok("GET", "/core/v4/keys/all?Email=alice@acme.test", nil)
	alice.refused("GET", "/core/v4/keys/all?Email=carol@home.test", nil, 422, 33102)
	alice.ok("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 4))
	// The share dialog suggests them, outside the organization's own group.
	found := alice.ok("GET", "/contacts/v4/contacts/emails?Email=mallory@rival.test", nil)["ContactEmails"].([]any)
	if len(found) != 1 || len(found[0].(J)["LabelIDs"].([]any)) != 0 {
		t.Fatalf("linked member in contacts: %v", found)
	}
	if g := alice.ok("GET", "/core/v4/labels?Type=2", nil)["Labels"].([]any); len(g) != 0 {
		t.Fatalf("a linked member made an organization group: %v", g)
	}
	if got := carol.ok("GET", "/contacts/v4/contacts/emails?Email=mallory@rival.test", nil)["ContactEmails"].([]any); len(got) != 0 {
		t.Fatalf("an unlinked account sees Rival's member: %v", got)
	}

	// The sharing policy.
	policy := "/core/v4/organizations/sharing-policy"
	if p := alice.ok("GET", policy, nil); p["ExternalSharing"] != float64(0) {
		t.Fatalf("default policy: %v", p)
	}
	alice.refused("PUT", policy, J{"ExternalSharing": 3}, 422, 2001)
	// Closing up removes the invitation to Mallory, once confirmed
	// (org_sharing_policy_cut.go; TestTighteningSharingPolicyRemovesOutsideAccess).
	alice.refused("PUT", policy, J{"ExternalSharing": 2}, 409, 2000)
	alice.ok("PUT", policy, J{"ExternalSharing": 2, "RemoveOutsideAccess": 1})
	other := sharedFolder(alice, "budget")
	alice.refused("POST", "/drive/v2/shares/"+other+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 4), 422, 2011)
	ext := "/drive/v2/shares/" + other + "/external-invitations"
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	extBody := J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": "gina@outside.test", "Permissions": 4, "ExternalInvitationSignature": "sig"}}
	alice.refused("POST", ext, extBody, 422, 2011)
	alice.ok("PUT", policy, J{"ExternalSharing": 1})
	alice.ok("POST", "/drive/v2/shares/"+other+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 4))
	alice.refused("POST", ext, extBody, 422, 2011) // no guests with linked-only
	// The receiving organization's policy counts too.
	alice.ok("PUT", policy, J{"ExternalSharing": 0})
	// Mallory's own invitation to Acme's "budget" goes when Rival closes up.
	mallory.ok("PUT", policy, J{"ExternalSharing": 2, "RemoveOutsideAccess": 1})
	third := sharedFolder(alice, "third")
	alice.refused("POST", "/drive/v2/shares/"+third+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 4), 422, 2011)
	mallory.ok("PUT", policy, J{"ExternalSharing": 0})
	if ev := orgEventTypes(alice); ev["organization.sharing_policy"] != 3 || ev["drive.share_outside_refused"] < 4 {
		t.Fatalf("policy events: %v", ev)
	}

	// Either side unlinks; isolation is back.
	mallory.ok("DELETE", links+"/"+linkID, nil)
	alice.refused("DELETE", links+"/"+linkID, nil, 422, 2501)
	if ev := orgEventTypes(alice); ev["organization.link_removed"] != 1 {
		t.Fatalf("unlink in Acme's log: %v", ev)
	}
	alice.refused("GET", "/core/v4/keys/all?Email=mallory@rival.test", nil, 422, 33102)
	if got := alice.ok("GET", "/contacts/v4/contacts/emails?Email=mallory@rival.test", nil)["ContactEmails"].([]any); len(got) != 0 {
		t.Fatalf("contacts after unlinking: %v", got)
	}
	if got := alice.ok("GET", links, nil)["Links"].([]any); len(got) != 0 {
		t.Fatalf("links after unlinking: %v", got)
	}
	// A pending request can be withdrawn.
	pending := alice.ok("POST", links, nil)["Link"].(J)["LinkID"].(string)
	mallory.refused("DELETE", links+"/"+pending, nil, 422, 2501)
	alice.ok("DELETE", links+"/"+pending, nil)
}

// codeFor asks for a sign-up code for addr and returns it from the mail,
// skipping other mail (invitations) on the way.
func codeFor(t *testing.T, c *client, mails fakeMailer, addr string) string {
	t.Helper()
	c.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": addr}})
	for i := 0; i < 10; i++ {
		m := mails.next(t)
		if m.to == addr {
			if code := sixDigits.FindString(m.subject); code != "" {
				return code
			}
		}
	}
	t.Fatalf("no code mailed to %s", addr)
	return ""
}

// signupAs signs up an external address on a browser session (a session
// before sign-in, as the web apps use) and returns that browser.
func signupAs(t *testing.T, base *client, mails fakeMailer, email, password string) (*client, J) {
	t.Helper()
	s := base.ok("POST", "/auth/v4/sessions", nil)
	b := base.as(s["UID"].(string), s["AccessToken"].(string))
	b.ok("GET", "/core/v4/users/availableExternal?Name="+email, nil)
	code := codeFor(t, b, mails, email)
	status, _, res, _ := b.callJSON("POST", "/core/v4/users/external", J{"Email": email, "Type": 1, "Auth": verifierFor(t, b, password)},
		map[string]string{"x-pm-human-verification-token": email + ":" + code, "x-pm-human-verification-token-type": "email"})
	if status != 200 {
		t.Fatalf("sign-up of %s: %d %v", email, status, res)
	}
	return b, res["User"].(J)
}

// Sharing outside an organization makes a view-only guest account inside it,
// even for someone who has an account in another organization here.
func TestGuestAccounts(t *testing.T) {
	mails := make(fakeMailer, 64)
	base, st, _ := newServerWith(t, server.Config{Mailer: mails, Domain: "drive.test"}) // sign-up closed
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	var malloryID string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='mallory'`).Scan(&malloryID)

	share := sharedFolder(alice, "plans")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	ext := "/drive/v2/shares/" + share + "/external-invitations"
	invite := func(email string) string {
		return alice.ok("POST", ext, J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": email, "Permissions": 6,
			"ExternalInvitationSignature": "sig"}})["ExternalInvitation"].(J)["ExternalInvitationID"].(string)
	}
	ginaInv := invite("gina@outside.test")
	// Mallory has an account, but not one Acme can reach: an external
	// invitation it is.
	invite("mallory@rival.test")

	// Sign-up is closed, yet the invited address may sign up, as a guest.
	// Until an address is proven, nobody learns whether it was invited: an
	// address nobody invited gets the same answers, but no mail, and a
	// guessed code is refused as a wrong one is.
	stranger := base.ok("POST", "/auth/v4/sessions", nil)
	sb := base.as(stranger["UID"].(string), stranger["AccessToken"].(string))
	refusal := map[string]string{}
	for _, a := range []string{"nobody@outside.test", "gina@outside.test"} {
		sb.ok("GET", "/core/v4/users/availableExternal?Name="+a, nil)
		sb.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": a}})
		status, _, res, _ := sb.callJSON("POST", "/core/v4/users/external", J{"Email": a, "Type": 1, "Auth": verifierFor(t, sb, "x")},
			map[string]string{"x-pm-human-verification-token": a + ":000000", "x-pm-human-verification-token-type": "email"})
		refusal[a] = fmt.Sprint(status, " ", res["Code"], " ", res["Error"])
	}
	for {
		m := mails.next(t) // the invitations' mail, then the code
		if m.to == "nobody@outside.test" {
			t.Fatalf("mail to an address nobody invited: %s", m.subject)
		}
		if m.to == "gina@outside.test" && sixDigits.MatchString(m.subject) {
			break
		}
	}
	if refusal["nobody@outside.test"] != refusal["gina@outside.test"] || strings.HasPrefix(refusal["gina@outside.test"], "200") {
		t.Fatalf("a wrong code: %v", refusal)
	}
	// Nor whether an address has an account.
	for _, a := range []string{"nobody@outside.test", "alice@acme.test"} {
		status, res := sb.call("PUT", "/core/v4/users/check", J{"Token": a + ":000000", "TokenType": "email"})
		refusal[a] = fmt.Sprint(status, " ", res["Code"], " ", res["Error"])
	}
	if refusal["nobody@outside.test"] != refusal["alice@acme.test"] {
		t.Fatalf("checking a wrong code: %v", refusal)
	}
	_, gUser := signupAs(t, base, mails, "gina@outside.test", "gina's password")
	if gUser["Name"] != "gina@outside.test" || gUser["MaxSpace"] != float64(0) {
		t.Fatalf("guest user: %v", gUser)
	}
	var host, tenant string
	st.SystemQ("test").QueryRow(`SELECT guest_of, tenant_id FROM users WHERE id=?`, gUser["ID"]).Scan(&host, &tenant)
	var acme string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='alice'`).Scan(&acme)
	if host != acme || tenant != acme {
		t.Fatalf("guest of %q in tenant %q, want Acme %q", host, tenant, acme)
	}

	// Gina signs in with her address anywhere: nobody else has it.
	gina := base.as("", "")
	if status, res := gina.login("gina@outside.test", "gina's password"); status != 200 {
		t.Fatalf("guest sign-in: %v", res)
	}
	if a := gina.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any); len(a) != 1 || a[0].(J)["Email"] != "gina@outside.test" {
		t.Fatalf("guest addresses: %v", a)
	}
	if u := gina.ok("GET", "/core/v4/users", nil)["User"].(J); u["Name"] != "gina@outside.test" || u["Email"] != "gina@outside.test" {
		t.Fatalf("guest user: %v", u)
	}

	// Acme sees her as registered and invites her; she only ever views.
	if st := alice.ok("GET", ext, nil)["ExternalInvitations"].([]any); len(st) != 2 {
		t.Fatalf("external invitations: %v", st)
	}
	conv := alice.ok("GET", "/drive/v2/shares/external-invitations", nil)["ExternalInvitations"].([]any)
	if len(conv) != 1 || conv[0].(J)["ExternalInvitationID"] != ginaInv {
		t.Fatalf("convertible invitations: %v", conv)
	}
	body := inviteBody("alice@acme.test", "gina@outside.test", 6)
	body["Invitation"].(J)["ExternalInvitationID"] = ginaInv
	alice.ok("POST", "/drive/v2/shares/"+share+"/invitations", body)
	var perms int
	st.SystemQ("test").QueryRow(`SELECT permissions FROM invitations WHERE invitee_user_id=?`, gUser["ID"]).Scan(&perms)
	if perms != 4 {
		t.Fatalf("a guest was invited with permissions %d", perms)
	}
	if inv := gina.ok("GET", "/drive/v2/shares/invitations", nil)["Invitations"].([]any); len(inv) != 1 {
		t.Fatalf("guest's invitations: %v", inv)
	}
	// Guests share nothing, administer nothing, and Rival cannot find them.
	gina.refused("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("gina@outside.test", "alice@acme.test", 4), 422, 2011)
	gina.refused("GET", "/core/v4/organizations/guests", nil, 422, 2011)
	gina.refused("POST", "/core/v4/organizations/links", nil, 422, 2011)
	mallory.refused("GET", "/core/v4/keys/all?Email=gina@outside.test", nil, 422, 33102)

	// Mallory becomes Acme's guest too, under the address of her Rival
	// account. Signing in right after sign-up, the browser gets the guest.
	browser, mUser := signupAs(t, base, mails, "mallory@rival.test", "guest password")
	if mUser["ID"] == malloryID || mUser["Name"] != "mallory@rival.test" {
		t.Fatalf("guest for an address that has an account: %v", mUser)
	}
	if status, res := browser.login("mallory@rival.test", "guest password"); status != 200 || res["UserID"] != mUser["ID"] {
		t.Fatalf("first sign-in of the guest: %d %v", status, res)
	}
	// Elsewhere the address still signs in to her own account.
	if status, res := base.as("", "").login("mallory@rival.test", "password mallory"); status != 200 || res["UserID"] != malloryID {
		t.Fatalf("Rival account sign-in: %d %v", status, res)
	}
	if status, _ := base.as("", "").login("mallory@rival.test", "guest password"); status != 422 {
		t.Fatal("the guest's password opened the Rival account")
	}
	// Her Rival colleagues still don't see Acme's guest, and Acme does.
	mallory.refused("GET", "/core/v4/keys/all?Email=gina@outside.test", nil, 422, 33102)
	if conv := alice.ok("GET", "/drive/v2/shares/external-invitations", nil)["ExternalInvitations"].([]any); len(conv) != 1 {
		t.Fatalf("convertible after Mallory's guest sign-up: %v", conv)
	}

	// Acme's administrator lists and removes guests; Rival's cannot.
	guests := alice.ok("GET", "/core/v4/organizations/guests", nil)["Guests"].([]any)
	if len(guests) != 2 || guests[0].(J)["Email"] != "gina@outside.test" || guests[0].(J)["PendingInvitations"] != float64(1) {
		t.Fatalf("guests: %v", guests)
	}
	if g := mallory.ok("GET", "/core/v4/organizations/guests", nil)["Guests"].([]any); len(g) != 0 {
		t.Fatalf("Rival sees guests: %v", g)
	}
	// The web client makes a photos volume the first time a guest opens
	// Drive: removing the guest takes it too.
	for _, q := range []string{
		`INSERT INTO volumes(id,user_id,state,share_id,created,modified,tenant_id) SELECT 'gina-photos', id, 1, '', 0, 0, tenant_id FROM users WHERE id=?`,
		`INSERT INTO photo_volumes(volume_id,user_id) VALUES('gina-photos', ?)`,
		// The organization's copy of a key of hers, which goes with her.
		`INSERT INTO user_keys(id,user_id,private_key,is_primary) VALUES('gina-key', ?, 'k', 1)`,
		`INSERT INTO org_member_keys(key_id,org_private_key,org_token) SELECT 'gina-key', 'ok', 'ot' WHERE ? <> ''`,
		`INSERT INTO address_keys(id,address_id,private_key,public_key,token,signature,is_primary) SELECT 'gina-akey', id, 'k', 'p', 't', 's', 1 FROM addresses WHERE user_id=?`,
		`INSERT INTO org_address_keys(key_id,org_signature) SELECT 'gina-akey', 'sig' WHERE ? <> ''`,
	} {
		if _, err := st.SystemQ("test").Exec(q, gUser["ID"]); err != nil {
			t.Fatal(err)
		}
	}
	mallory.refused("DELETE", "/core/v4/organizations/guests/"+gUser["ID"].(string), nil, 422, 2501)
	alice.ok("DELETE", "/core/v4/organizations/guests/"+gUser["ID"].(string), nil)
	var left int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM volumes WHERE user_id=?`, gUser["ID"]).Scan(&left)
	if left != 0 {
		t.Fatalf("the removed guest's volumes are still there: %d", left)
	}
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_member_keys WHERE key_id='gina-key'`).Scan(&left)
	if left != 0 {
		t.Fatal("the organization's copy of the removed guest's key is still there")
	}
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_address_keys WHERE key_id='gina-akey'`).Scan(&left)
	if left != 0 {
		t.Fatal("the organization's signature on the removed guest's address key is still there")
	}
	if status, _ := gina.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("a removed guest still signed in: %d", status)
	}
	alice.refused("DELETE", "/core/v4/organizations/guests/"+malloryID, nil, 422, 2501)
	if ev := orgEventTypes(alice); ev["organization.guest_create"] != 2 || ev["organization.guest_remove"] != 1 {
		t.Fatalf("guest events: %v", ev)
	}

	// With guests turned off, an outside address signs up as anyone else
	// would (here: not at all, sign-up being closed).
	// (This also removes the pending invitation by email.)
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 1, "RemoveOutsideAccess": 1})
	s := base.ok("POST", "/auth/v4/sessions", nil)
	sb = base.as(s["UID"].(string), s["AccessToken"].(string))
	mailed := func() (n int) {
		st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM mail_outbox WHERE recipient='gina@outside.test' AND kind='signup_code'`).Scan(&n)
		return n
	}
	before := mailed()
	sb.ok("GET", "/core/v4/users/availableExternal?Name=gina@outside.test", nil)
	sb.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "gina@outside.test"}})
	time.Sleep(300 * time.Millisecond)
	if n := mailed(); n != before {
		t.Fatalf("a code mailed to an address no longer invited (%d → %d)", before, n)
	}
}

// Two link codes between the same two organizations accepted at once leave
// one active link: removing it must cut them off (removeOrgLink).
func TestConcurrentOrgLinkAccepts(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	links := "/core/v4/organizations/links"
	var codes []string
	for range 6 {
		codes = append(codes, alice.ok("POST", links, nil)["LinkCode"].(string))
	}
	won, _ := split(t, "accept", race(mallory, len(codes), func(i int) (string, string, any) {
		return "POST", links + "/accept", J{"LinkCode": codes[i]}
	}))
	if len(won) != 1 {
		t.Fatalf("%d of %d accepts succeeded", len(won), len(codes))
	}
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_links WHERE state=2`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d active links: %v", n, err)
	}
}
