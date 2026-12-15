package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ProtonMail/go-srp"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// joinOrg makes the account name a plain member of the organization that
// admin's account belongs to, as an administrator adding them would.
func joinOrg(t *testing.T, st *store.Store, admin, name string) {
	t.Helper()
	var org, uid string
	if err := st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name=?`, admin).Scan(&org); err != nil {
		t.Fatal(err)
	}
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name=?`, name).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`DELETE FROM org_members WHERE user_id=?`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,created) VALUES(?,?,?,1,1,1,0,1)`,
		store.NewID(), org, uid); err != nil {
		t.Fatal(err)
	}
}

// makeGuest makes an account called name the guest of the organization of
// the account admin, as an external sign-up would, and signs it in.
func makeGuest(t *testing.T, st *store.Store, base *client, admin, name, email string) (*client, string) {
	t.Helper()
	newPerson(t, st, base, name, email)
	var org, id string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name=?`, admin).Scan(&org)
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name=?`, name).Scan(&id)
	scoped := "guest:" + org + ":" + email
	// Each statement gets only the arguments it uses: Postgres cannot type a
	// parameter that a statement never mentions.
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM org_members WHERE user_id=?`, []any{id}},
		{`UPDATE users SET guest_of=?, tenant_id=?, name=? WHERE id=?`, []any{org, org, scoped, id}},
		{`UPDATE addresses SET email=? WHERE user_id=?`, []any{scoped, id}},
	} {
		if _, err := st.SystemQ("test").Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	guest := base.as("", "")
	if status, res := guest.login(email, "password "+name); status != 200 {
		t.Fatalf("guest sign-in: %v", res)
	}
	return guest, id
}

// A guest has no storage to move Nextcloud files into: Drive neither asks
// at first sign-in nor offers the page.
func TestGuestIsNotOfferedNextcloudMigration(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{NextcloudURL: "http://127.0.0.1:9/cloud/"})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	if m := alice.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J); m["Available"] != true || m["Prompt"] != true {
		t.Fatalf("member: %v", m)
	}
	gina, _ := makeGuest(t, st, base, "alice", "gina", "gina@outside.test")
	if m := gina.ok("GET", "/drive/v2/migration/nextcloud", nil)["Migration"].(J); m["Available"] != false || m["Prompt"] != false {
		t.Fatalf("guest: %v", m)
	}
}

// linkOrgs links the organizations of two administrators.
func linkOrgs(a, b *client) string {
	code := a.ok("POST", "/core/v4/organizations/links", nil)["LinkCode"].(string)
	return b.ok("POST", "/core/v4/organizations/links/accept", J{"LinkCode": code})["Link"].(J)["LinkID"].(string)
}

// publicLinkAs makes a public link to shareID as creator.
func publicLinkAs(c *client, shareID, creator string) (status int, res J) {
	c.t.Helper()
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte("link password"), srpmod.Signed, salt)
	if err != nil {
		c.t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.call("POST", "/drive/shares/"+shareID+"/urls", J{"CreatorEmail": creator, "Permissions": 4, "Flags": 2, "MaxAccesses": 0,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password", "ExpirationDuration": 0})
}

func acceptAll(c *client) {
	c.t.Helper()
	for _, inv := range c.ok("GET", "/drive/v2/shares/invitations", nil)["Invitations"].([]any) {
		c.ok("POST", "/drive/v2/shares/invitations/"+inv.(J)["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
	}
}

// The rules of the organization a shared item belongs to hold whoever
// manages the share: a member of a linked organization who manages it
// cannot take it to people, guests or public links that organization does
// not allow.
func TestSharingFollowsTheItemsOrganization(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	mike := newPerson(t, st, base, "mike", "mike@rival.test")
	carl := newPerson(t, st, base, "carl", "carl@cosmo.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	giveOrgKey(t, carl, "password carl", "Cosmo")
	joinOrg(t, st, "mallory", "mike")
	linkOrgs(alice, mallory) // Acme and Rival
	linkOrgs(mallory, carl)  // Rival and Cosmo; Acme and Cosmo are not linked

	share := sharedFolder(alice, "plans")
	alice.ok("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 22))
	acceptAll(mallory)

	// Mallory manages Acme's share. Her own colleague is fine (Acme reaches
	// Rival); Cosmo, which only Rival is linked with, is not.
	mallory.ok("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("mallory@rival.test", "mike@rival.test", 4))
	mallory.refused("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("mallory@rival.test", "carl@cosmo.test", 4), 422, 2011)
	if ev := orgEventTypes(alice); ev["drive.share_outside_refused"] != 1 {
		t.Fatalf("the refusal is not in Acme's audit log: %v", ev)
	}

	// Acme allows linked organizations only: no guests, even through Rival,
	// whose own policy would allow them.
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 1})
	addr := mallory.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	mallory.refused("POST", "/drive/v2/shares/"+share+"/external-invitations", J{"ExternalInvitation": J{"InviterAddressID": addr,
		"InviteeEmail": "gina@outside.test", "Permissions": 4, "ExternalInvitationSignature": "sig"}}, 422, 2011)
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 0})

	// Public links: Acme turns them off. Neither its members nor Rival's
	// manager can make one, and the link made before stops opening.
	token, _ := func() (string, string) {
		status, res := publicLinkAs(alice, share, "alice@acme.test")
		if status != 200 {
			t.Fatalf("public link: %d %v", status, res)
		}
		u := res["ShareURL"].(J)
		return u["Token"].(string), u["ShareURLID"].(string)
	}()
	anon := base.as("", "")
	if status, _ := anon.call("GET", "/drive/urls/"+token+"/info", nil); status != 200 {
		t.Fatalf("public link info: %d", status)
	}
	policy := alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"PublicLinks": 0})
	if policy["PublicLinks"] != float64(0) || policy["ExternalSharing"] != float64(0) {
		t.Fatalf("policy after turning links off: %v", policy)
	}
	if p := alice.ok("GET", "/core/v4/organizations/sharing-policy", nil); p["PublicLinks"] != float64(0) {
		t.Fatalf("policy: %v", p)
	}
	if status, _ := anon.call("GET", "/drive/urls/"+token+"/info", nil); status == 200 {
		t.Fatal("a public link opened with public links turned off")
	}
	other := sharedFolder(alice, "other")
	if status, res := publicLinkAs(alice, other, "alice@acme.test"); status != 422 || res["Code"] != float64(2011) {
		t.Fatalf("public link with links off: %d %v", status, res)
	}
	if status, res := publicLinkAs(mallory, share, "mallory@rival.test"); status != 422 || res["Code"] != float64(2011) {
		t.Fatalf("Rival's manager made a public link to Acme's item: %d %v", status, res)
	}
	if ev := orgEventTypes(alice); ev["drive.public_link_refused"] != 2 {
		t.Fatalf("public link refusals in Acme's log: %v", ev)
	}
	// Rival's own items are not Acme's business.
	if status, res := publicLinkAs(mallory, sharedFolder(mallory, "rival's"), "mallory@rival.test"); status != 200 {
		t.Fatalf("Rival's own public link: %d %v", status, res)
	}
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"PublicLinks": 1})
	if status, _ := anon.call("GET", "/drive/urls/"+token+"/info", nil); status != 200 {
		t.Fatalf("public link after turning links back on: %d", status)
	}
	alice.refused("PUT", "/core/v4/organizations/sharing-policy", J{"PublicLinks": 2}, 422, 2001)
	alice.refused("PUT", "/core/v4/organizations/sharing-policy", J{}, 422, 2001)

	// A member who is not an administrator changes nothing.
	mike.refused("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 0}, 403, 2011)
	mike.refused("PUT", "/core/v4/organizations/sharing-policy", J{"PublicLinks": 0}, 403, 2011)
	mike.refused("GET", "/core/v4/organizations/sharing-policy", nil, 403, 2011)
	mike.refused("POST", "/core/v4/organizations/links", nil, 403, 2011)
}

// Unlinking two organizations ends what the link allowed: each side's
// accounts lose their memberships of and invitations to the other's shares.
// Shares inside each organization, and guests, stay.
func TestUnlinkRevokesAccessAcross(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	ann := newPerson(t, st, base, "ann", "ann@acme.test")
	mallory := newPerson(t, st, base, "mallory", "mallory@rival.test")
	mike := newPerson(t, st, base, "mike", "mike@rival.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	joinOrg(t, st, "alice", "ann")
	joinOrg(t, st, "mallory", "mike")
	link := linkOrgs(alice, mallory)

	acme := sharedFolder(alice, "acme plans")
	alice.ok("POST", "/drive/v2/shares/"+acme+"/invitations", inviteBody("alice@acme.test", "ann@acme.test", 4))
	alice.ok("POST", "/drive/v2/shares/"+acme+"/invitations", inviteBody("alice@acme.test", "mallory@rival.test", 6))
	alice.ok("POST", "/drive/v2/shares/"+acme+"/invitations", inviteBody("alice@acme.test", "mike@rival.test", 4))
	rival := sharedFolder(mallory, "rival plans")
	mallory.ok("POST", "/drive/v2/shares/"+rival+"/invitations", inviteBody("mallory@rival.test", "alice@acme.test", 4))
	mallory.ok("POST", "/drive/v2/shares/"+rival+"/invitations", inviteBody("mallory@rival.test", "mike@rival.test", 4))
	acceptAll(ann)
	acceptAll(mallory)
	acceptAll(alice)
	// Mike leaves his invitation to Acme's share pending, and accepts Rival's.
	for _, inv := range mike.ok("GET", "/drive/v2/shares/invitations", nil)["Invitations"].([]any) {
		if inv.(J)["ShareID"] == rival {
			mike.ok("POST", "/drive/v2/shares/invitations/"+inv.(J)["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
		}
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM invitations WHERE share_id=?`, acme); n != 1 {
		t.Fatalf("pending invitations to Acme's share: %d", n)
	}

	mallory.ok("DELETE", "/core/v4/organizations/links/"+link, nil)

	var annID, malloryID, aliceID, mikeID string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='ann'`).Scan(&annID)
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='mallory'`).Scan(&malloryID)
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&aliceID)
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='mike'`).Scan(&mikeID)
	members := func(share string) map[string]bool {
		out := map[string]bool{}
		rows, err := st.SystemQ("test").Query(`SELECT user_id FROM members WHERE share_id=?`, share)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var u string
			rows.Scan(&u)
			out[u] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if m := members(acme); m[malloryID] || !m[annID] {
		t.Fatalf("Acme's share after unlinking: %v (ann %s, mallory %s)", m, annID, malloryID)
	}
	if m := members(rival); m[aliceID] || !m[mikeID] {
		t.Fatalf("Rival's share after unlinking: %v (alice %s, mike %s)", m, aliceID, mikeID)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM invitations WHERE share_id=?`, acme); n != 0 {
		t.Fatalf("Mike's invitation to Acme's share survived the unlink: %d", n)
	}
	if got := mallory.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any); len(got) != 0 {
		t.Fatalf("Mallory still sees Acme's share: %v", got)
	}
	if got := alice.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any); len(got) != 0 {
		t.Fatalf("Alice still sees Rival's share: %v", got)
	}
	for _, c := range []*client{alice, mallory} {
		if ev := orgEventTypes(c); ev["organization.link_access_revoked"] != 1 {
			t.Fatalf("revocation not in the audit log: %v", ev)
		}
	}
	// Withdrawing a pending request revokes nothing.
	pending := alice.ok("POST", "/core/v4/organizations/links", nil)["Link"].(J)["LinkID"].(string)
	alice.ok("DELETE", "/core/v4/organizations/links/"+pending, nil)
	if m := members(acme); !m[annID] {
		t.Fatalf("Acme's own member lost access: %v", m)
	}
}

// A guest only ever views: an invitation waiting for them cannot be raised
// to editor, and one that says otherwise makes them a viewer anyway.
func TestGuestInvitationStaysViewOnly(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@acme.test")
	giveOrgKey(t, alice, "password alice", "Acme")
	gina, ginaID := makeGuest(t, st, base, "alice", "gina", "gina@outside.test")

	share := sharedFolder(alice, "plans")
	inv := alice.ok("POST", "/drive/v2/shares/"+share+"/invitations", inviteBody("alice@acme.test", "gina@outside.test", 6))["Invitation"].(J)
	if inv["Permissions"] != float64(4) {
		t.Fatalf("guest invited with %v", inv["Permissions"])
	}
	id := inv["InvitationID"].(string)
	alice.refused("PUT", "/drive/v2/shares/"+share+"/invitations/"+id, J{"Permissions": 6}, 422, 2011)
	alice.refused("PUT", "/drive/v2/shares/"+share+"/invitations/"+id, J{"Permissions": 22}, 422, 2011)
	alice.ok("PUT", "/drive/v2/shares/"+share+"/invitations/"+id, J{"Permissions": 4})

	// An invitation stored with more (written before guests were checked)
	// still makes a viewer.
	if _, err := st.SystemQ("test").Exec(`UPDATE invitations SET permissions=22 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	acceptAll(gina)
	if p := countRows(t, st, `SELECT permissions FROM members WHERE share_id=? AND user_id=?`, share, ginaID); p != 4 {
		t.Fatalf("guest member with permissions %d", p)
	}
	// Nothing the guest's clients see carries the scoped login
	// ("guest:<org>:<email>"): the watermark naming the viewer, the
	// organization of one's member list, and the shares of a photos volume.
	link := gina.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any)[0].(J)
	if _, viewer, _, _ := wmEffective(gina, link["VolumeID"].(string), link["LinkID"].(string)); viewer["Email"] != "gina@outside.test" ||
		strings.Contains(viewer["DisplayName"].(string), "guest:") {
		t.Fatalf("watermark viewer of a guest: %v", viewer)
	}
	members := gina.ok("GET", "/core/v4/members?IncludeAddresses=1", nil)["Members"].([]any)
	if raw, _ := json.Marshal(members); len(members) != 1 || strings.Contains(string(raw), "guest:") ||
		members[0].(J)["Addresses"].([]any)[0].(J)["Email"] != "gina@outside.test" {
		t.Fatalf("guest's member list: %v", members)
	}
	addrID, addrKeyID := quotaPrimaryAddr(gina)
	vol := gina.ok("POST", "/drive/photos/volumes", J{
		"Share": J{"AddressID": addrID, "AddressKeyID": addrKeyID, "Key": "psk", "Passphrase": "psp", "PassphraseSignature": "psig"},
		"Link":  J{"Name": "photo-root", "NodeKey": "pk", "NodePassphrase": "pp", "NodePassphraseSignature": "ps", "NodeHashKey": "phk"},
	})["Volume"].(J)
	photoShare := vol["Share"].(J)["ShareID"].(string)
	if got := gina.ok("GET", "/drive/shares/"+photoShare, nil)["Creator"]; got != "gina@outside.test" {
		t.Fatalf("guest's photos share creator: %v", got)
	}
	var stored string
	st.SystemQ("test").QueryRow(`SELECT creator FROM shares WHERE id=?`, photoShare).Scan(&stored)
	if stored != "gina@outside.test" {
		t.Fatalf("stored photos share creator: %q", stored)
	}

	// And the guest cannot make public links or share it on.
	if status, res := publicLinkAs(gina, share, "gina@outside.test"); status != 422 {
		t.Fatalf("guest public link: %d %v", status, res)
	}
}
