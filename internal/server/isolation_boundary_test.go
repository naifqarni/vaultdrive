package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Isolation at the organization's edges (docs/isolation.md): what happens to
// access when someone leaves, what the invitation and address forms say
// about other organizations, whose log an action lands in, and open editor
// connections after access is taken away.

// newAcme is alice, who administers Acme, and carol, a member who joined with
// her own account; dave is an account outside it.
func newAcme(t *testing.T, cfg server.Config) (alice, carol, dave *client, st *store.Store, acme string) {
	t.Helper()
	alice, st = newAliceWith(t, cfg)
	alice.ok("GET", "/core/v4/organizations", nil)
	if err := st.SystemQ("test").QueryRow(`SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&acme); err != nil {
		t.Fatal(err)
	}
	login := func(name string) *client {
		c := alice.as("", "")
		if status, res := c.login(name, "correct horse"); status != 200 {
			t.Fatalf("login %s: %v", name, res)
		}
		return c
	}
	for _, name := range []string{"carol", "dave"} {
		id, err := account.Create(st, account.Params{Name: name, Email: name + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if name == "carol" {
			if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-carol',?,?,1,1,1)`, acme, id); err != nil {
				t.Fatal(err)
			}
			// She accepted an invitation: the account is hers, not Acme's.
			if _, err := st.SystemQ("test").Exec(`INSERT INTO org_invited_members(member_id) VALUES('m-carol')`); err != nil {
				t.Fatal(err)
			}
		}
	}
	return alice, login("carol"), login("dave"), st, acme
}

// shareFolderWith makes a folder in alice's files, shares it and lets to
// join it with the given permissions. It returns the volume, the folder, the
// share and the share member ID.
func shareFolderWith(t *testing.T, alice, to *client, toEmail string, perms int) (v, folder, shareID, memberID string) {
	t.Helper()
	v, root := alice.bootstrap()
	to.bootstrap()
	folder = alice.folder(v, root, "team")
	shareID = alice.newShare(v, folder)
	joinDrive(alice, "alice@example.test", shareID, to, toEmail, perms)
	for _, m := range alice.ok("GET", "/drive/v2/shares/"+shareID+"/members", nil)["Members"].([]any) {
		if m.(J)["Email"] == toEmail {
			memberID = m.(J)["MemberID"].(string)
		}
	}
	if memberID == "" {
		t.Fatal("no share member")
	}
	return v, folder, shareID, memberID
}

// Leaving an organization, or being removed from it, ends access to
// everything its members shared, not only its shared drives: offboarding
// leaves nothing behind, whatever the organization's sharing policy.
func TestLeavingOrganizationEndsAccessToItsShares(t *testing.T) {
	for _, how := range []string{"leave", "removed"} {
		t.Run(how, func(t *testing.T) {
			alice, carol, _, st, _ := newAcme(t, server.Config{})
			v, folder, shareID, _ := shareFolderWith(t, alice, carol, "carol@example.test", 6)
			carol.ok("GET", "/drive/shares/"+shareID, nil)
			// A pending invitation to another of Acme's shares goes too.
			other := alice.folder(v, folder, "more")
			pending := alice.newShare(v, other)
			alice.invite(pending, "carol@example.test", 4)
			// Carol's own files go with her.
			my := carol.ok("GET", "/drive/v2/shares/my-files", nil)
			mine, mineRoot := my["Volume"].(J)["VolumeID"].(string), my["Link"].(J)["Link"].(J)["LinkID"].(string)
			carol.folder(mine, mineRoot, "mine")

			if how == "leave" {
				carol.ok("DELETE", "/core/v4/organizations/membership", nil)
			} else {
				alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
				alice.ok("DELETE", "/core/v4/members/m-carol", nil)
				// Removal ends carol's sessions; she signs in again.
				if status, res := carol.login("carol", "correct horse"); status != 200 {
					t.Fatalf("login: %v", res)
				}
			}
			carol.refused("GET", "/drive/shares/"+shareID, nil, 422, 2501)
			if status, _ := carol.call("POST", "/drive/v2/volumes/"+v+"/links", J{"LinkIDs": []string{folder}}); status == 200 {
				t.Error("carol still reads Acme's folder after " + how)
			}
			var n int
			st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM invitations WHERE share_id=?`, pending).Scan(&n)
			if n != 0 {
				t.Errorf("an invitation to Acme's share is left after %s", how)
			}
			if got := carol.children(mine, mineRoot); len(got) != 1 {
				t.Errorf("carol's own files after %s: %v", how, got)
			}
		})
	}
}

// The public links someone made on what stays with the organization stop
// working when they leave or are removed: on a colleague's folder shared
// with them and on a shared drive, whichever case their address is
// recorded in. A link on their own files goes with those files, and a
// colleague's own link stays. The share activity records each removal under
// whoever caused it, and the leaver's clients are told what is shared with
// them changed.
func TestLeavingOrganizationEndsItsPublicLinks(t *testing.T) {
	for _, how := range []string{"leave", "removed"} {
		t.Run(how, func(t *testing.T) {
			alice, carol, _, st, _ := newAcme(t, server.Config{})
			v, folder, shared, _ := shareFolderWith(t, alice, carol, "carol@example.test", 22)
			vol := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000))["Volume"].(J)
			drive, driveShare := vol["VolumeID"].(string), vol["Share"].(J)["ShareID"].(string)
			joinDrive(alice, "alice@example.test", driveShare, carol, "carol@example.test", 22)
			my := carol.ok("GET", "/drive/v2/shares/my-files", nil)
			mine, mineRoot := my["Volume"].(J)["VolumeID"].(string), my["Link"].(J)["Link"].(J)["LinkID"].(string)
			own := carol.newShare(mine, carol.folder(mine, mineRoot, "mine"))

			token := func(shareID, creator string, by *client) string {
				t.Helper()
				status, res := publicLinkAs(by, shareID, creator)
				if status != 200 {
					t.Fatalf("public link on %s: %d %v", shareID, status, res)
				}
				return res["ShareURL"].(J)["Token"].(string)
			}
			onFolder := token(shared, "carol@example.test", carol)
			onDrive := token(driveShare, "carol@example.test", carol)
			onOwn := token(own, "carol@example.test", carol)
			alicesShare := alice.newShare(v, alice.folder(v, folder, "alice's"))
			alices := token(alicesShare, "alice@example.test", alice)
			// The address is compared regardless of case.
			if _, err := st.SystemQ("test").Exec(`UPDATE share_urls SET creator_email='Carol@Example.TEST' WHERE token=?`, onDrive); err != nil {
				t.Fatal(err)
			}
			anon := alice.as("", "")
			for _, tok := range []string{onFolder, onDrive, onOwn, alices} {
				anon.ok("GET", "/drive/urls/"+tok+"/info", nil)
			}
			var carolID, aliceID string
			st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='carol'`).Scan(&carolID)
			st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&aliceID)
			shareEvents := func() (n int) {
				st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM user_events WHERE user_id=? AND kind=2`, carolID).Scan(&n)
				return n
			}
			before := shareEvents()

			actor := carolID
			if how == "leave" {
				carol.ok("DELETE", "/core/v4/organizations/membership", nil)
			} else {
				actor = aliceID
				alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
				alice.ok("DELETE", "/core/v4/members/m-carol", nil)
			}

			for _, tok := range []string{onFolder, onDrive} {
				anon.refused("GET", "/drive/urls/"+tok+"/info", nil, 422, 2501)
			}
			for _, tok := range []string{onOwn, alices} {
				anon.ok("GET", "/drive/urls/"+tok+"/info", nil)
			}
			var leftovers int
			st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM share_urls WHERE share_id IN (?,?)`, shared, driveShare).Scan(&leftovers)
			if leftovers != 0 {
				t.Errorf("%d public links left on Acme's shares after %s", leftovers, how)
			}
			for _, volume := range []string{v, drive} {
				var stops, removals int
				st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM activity WHERE volume_id=? AND action='public_link.delete' AND actor_user=?`, volume, actor).Scan(&stops)
				st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM activity WHERE volume_id=? AND action='share.remove_member' AND actor_user=? AND target_user=? AND detail='carol@example.test'`,
					volume, actor, carolID).Scan(&removals)
				if stops != 1 || removals != 1 {
					t.Errorf("activity of %s after %s: %d link removals, %d membership removals; want 1 and 1", volume, how, stops, removals)
				}
			}
			if after := shareEvents(); after <= before {
				t.Errorf("carol got no share event when she was taken out of Acme's shares (%s)", how)
			}
		})
	}
}

// The invitation form answers alike for an address nobody has, an address
// of someone in another organization, and a guest of another organization,
// so an administrator cannot use it to map who works where. A guest of
// another organization cannot be pulled into this one either.
func TestInvitationDoesNotRevealOtherOrganizations(t *testing.T) {
	alice, _, dave, st, _ := newAcme(t, server.Config{})
	// Dave runs Rival with another user in it, and has a guest.
	dave.ok("GET", "/core/v4/organizations", nil)
	var rival string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='dave'`).Scan(&rival)
	erin, err := account.Create(st, account.Params{Name: "erin", Email: "erin@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,created) VALUES('m-erin',?,?,1,1,1)`, rival, erin); err != nil {
		t.Fatal(err)
	}
	guest, err := account.Create(st, account.Params{Name: "guest:" + rival + ":gus@outside.test", Email: "guest:" + rival + ":gus@outside.test",
		Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET guest_of=? WHERE id=?`, rival, guest); err != nil {
		t.Fatal(err)
	}

	answer := func(email string) string {
		status, res := alice.call("POST", "/core/v4/members/invitations", J{"Email": email, "MaxSpace": 1 << 20})
		return fmt.Sprintf("%d %v %v", status, res["Code"], res["Error"])
	}
	nobody := answer("nobody@example.test")
	if !strings.HasPrefix(nobody, "422 2501") {
		t.Fatalf("an unknown address: %s", nobody)
	}
	for _, email := range []string{"erin@example.test", "dave@example.test", "guest:" + rival + ":gus@outside.test"} {
		if got := answer(email); got != nobody {
			t.Errorf("inviting %s: %s; an unknown address gets %s", email, got, nobody)
		}
	}
	// None of it touched Rival or its guest.
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=?`, guest).Scan(&n)
	if n != 0 {
		t.Error("the invitation form made an organization for another organization's guest")
	}
}

// Addresses on a domain another organization claimed, through its identity
// provider or its custom domain, are not available to this organization's
// members, nor to anyone signing up alone.
func TestClaimedDomainsBelongToTheirOrganization(t *testing.T) {
	alice, _, dave, st, acme := newAcme(t, server.Config{})
	dave.ok("GET", "/core/v4/organizations", nil)
	var rival string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='dave'`).Scan(&rival)
	for _, q := range []string{
		`INSERT INTO sso_providers(org_id,domain,issuer,client_id,client_secret,created) VALUES('` + rival + `','rival.test','https://idp.rival.test','c','s',1)`,
		`INSERT INTO org_domains(org_id,domain,verified,created) VALUES('` + rival + `','rival-apps.test',1,1)`,
		`INSERT INTO sso_providers(org_id,domain,issuer,client_id,client_secret,created) VALUES('` + acme + `','acme.test','https://idp.acme.test','c','s',1)`,
	} {
		if _, err := st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, domain := range []string{"rival.test", "mail.rival.test", "RIVAL-APPS.test"} {
		alice.refused("POST", "/core/v4/members/addresses/available", J{"Local": "ceo", "Domain": domain}, 422, 2001)
	}
	alice.ok("POST", "/core/v4/members/addresses/available", J{"Local": "ceo", "Domain": "acme.test"})
	alice.ok("POST", "/core/v4/members/addresses/available", J{"Local": "ceo", "Domain": "unclaimed.test"})

	anon := alice.as("", "")
	for _, email := range []string{"ceo@rival.test", "ceo@sub.acme.test"} {
		anon.refused("POST", "/core/v4/users/external", J{"Email": email, "Type": 1, "Auth": verifierFor(t, anon, "a password")}, 422, 2011)
	}
}

// Joining an organization while one's own organization still holds shared
// drives is refused: they would be left with no organization.
func TestJoiningKeepsSharedDrivesWithAnOrganization(t *testing.T) {
	alice, _, dave, st, _ := newAcme(t, server.Config{})
	dave.bootstrap()
	dave.ok("POST", "/drive/organization/volumes", orgVolumeBody(dave, "Dave's drive", 1000))
	inv := alice.ok("POST", "/core/v4/members/invitations", J{"Email": "dave@example.test", "MaxSpace": 1 << 20})["Member"].(J)["ID"].(string)
	dave.refused("POST", "/core/v4/users/invitations/"+inv+"/accept", nil, 422, 2011)
	var orgs int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM volumes v WHERE v.org_id<>'' AND NOT EXISTS(SELECT 1 FROM organizations o WHERE o.id=v.org_id)`).Scan(&orgs)
	if orgs != 0 {
		t.Fatalf("%d shared drives without an organization", orgs)
	}
}

// An action on a share is logged for the organization that owns the share,
// leaving for the organization left; each event names the actor as they
// were, and an actor from another organization is named without their
// client address.
func TestAuditLogStaysWithTheDataOwner(t *testing.T) {
	alice, carol, dave, st, acme := newAcme(t, server.Config{})
	_, _, shareID, _ := shareFolderWith(t, alice, carol, "carol@example.test", 22)
	carol.ok("DELETE", "/core/v4/organizations/membership", nil)

	// Carol, now outside Acme, changes nothing of Acme's she can no longer
	// reach; dave acts in his own tenant.
	dave.bootstrap()
	var carolTenant string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='carol'`).Scan(&carolTenant)

	var leaveTenant, leaveEmail string
	st.SystemQ("test").QueryRow(`SELECT tenant_id, actor_email FROM audit_events WHERE action='organization.leave'`).Scan(&leaveTenant, &leaveEmail)
	if leaveTenant != acme || leaveEmail != "carol@example.test" {
		t.Errorf("leaving is in tenant %q as %q, want Acme's log naming carol", leaveTenant, leaveEmail)
	}
	var shareTenant string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM audit_events WHERE action='drive.share_create' AND target=?`, "volumeID="+mustVolumeOf(t, st, shareID)).Scan(&shareTenant)
	if shareTenant != acme {
		t.Errorf("sharing is in tenant %q, want Acme", shareTenant)
	}

	// Carol changes her address after leaving: Acme's log still shows the
	// one she had.
	if _, err := st.SystemQ("test").Exec(`UPDATE addresses SET email='carol@elsewhere.test' WHERE email='carol@example.test'`); err != nil {
		t.Fatal(err)
	}
	// Dave, from outside, appears in Acme's log (as when he opens a file
	// shared with him): named, without his client address.
	if _, err := st.SystemQ("test").Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,action,client_ip) VALUES(?,?,(SELECT id FROM users WHERE name='dave'),'drive.watermark_change','198.51.100.7')`,
		acme, store.Now()); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprint(alice.ok("GET", "/account/organization/events/organization", nil)["Items"])
	if strings.Contains(text, "elsewhere.test") || !strings.Contains(text, "carol@example.test") {
		t.Errorf("Acme's log after carol left: %s", text)
	}
	if strings.Contains(text, "198.51.100.7") {
		t.Errorf("Acme's log shows the client address of someone outside it: %s", text)
	}
	if !strings.Contains(text, "dave@example.test") {
		t.Errorf("Acme's log does not name an outside actor: %s", text)
	}
}

func mustVolumeOf(t *testing.T, st *store.Store, shareID string) string {
	t.Helper()
	var v string
	if err := st.SystemQ("test").QueryRow(`SELECT volume_id FROM shares WHERE id=?`, shareID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// An open Docs or office editor connection ends soon after its user loses
// access to the file, and a token issued before opens nothing after.
func TestRealtimeConnectionsEndWhenAccessEnds(t *testing.T) {
	cfg := server.Config{RealtimeRecheck: 50 * time.Millisecond}
	t.Run("docs", func(t *testing.T) {
		alice, carol, _, _, _ := newAcme(t, cfg)
		v, folder, shareID, memberID := shareFolderWith(t, alice, carol, "carol@example.test", 6)
		doc := alice.createDoc(v, folder, 1)
		dp := "/docs/volumes/" + v + "/documents/" + doc
		e := connect(t, carol.base, token(t, carol, dp, nil))
		e.joined(0)
		spare := token(t, carol, dp, nil)

		alice.ok("DELETE", "/drive/v2/shares/"+shareID+"/members/"+memberID, nil)
		if code := closeCode(t, e); code != 3003 {
			t.Errorf("open connection after access ended: close %d, want 3003", code)
		}
		late := connect(t, carol.base, spare)
		if code := closeCode(t, late); code != 3003 {
			t.Errorf("token issued before access ended: close %d, want 3003", code)
		}
	})
	t.Run("office", func(t *testing.T) {
		alice, carol, _, _, _ := newAcme(t, cfg)
		v, folder, shareID, memberID := shareFolderWith(t, alice, carol, "carol@example.test", 6)
		fileID, revID, vcode := alice.createDraftFile(v, folder, "plan.docx", "")
		alice.uploadRevisionBlocks(v, fileID, revID, vcode, [][]byte{randBytes(100)})
		alice.commitRevision(v, fileID, revID)
		tok, write := officeToken(t, carol, v, fileID)
		if !write {
			t.Fatal("carol may edit")
		}
		o := dialOffice(t, carol.base, "/drive/v2/office/ws", tok)
		o.read() // the welcome

		alice.ok("DELETE", "/drive/v2/shares/"+shareID+"/members/"+memberID, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for {
			if _, _, err := o.ws.Read(ctx); err != nil {
				if code := websocket.CloseStatus(err); code != websocket.StatusPolicyViolation {
					t.Errorf("open office connection after access ended: %v", err)
				}
				break
			}
		}
	})
}

// A cursor beyond the caller's own newest event reloads, whatever other
// tenants did meanwhile: the cursor tells nothing about them.
func TestEventCursorIsPerUser(t *testing.T) {
	alice, _, _, st, _ := newAcme(t, server.Config{})
	latest := alice.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	for range 5 { // dave's account changes, elsewhere on the server
		if _, err := st.SystemQ("test").Exec(`INSERT INTO user_events(user_id,kind,created) VALUES((SELECT id FROM users WHERE name='dave'),1,1)`); err != nil {
			t.Fatal(err)
		}
	}
	var n int64
	fmt.Sscan(latest, &n)
	ahead := fmt.Sprint(n + 1)
	if res := alice.ok("GET", "/core/v4/events/"+ahead, nil); res["Refresh"] == float64(0) {
		t.Errorf("a cursor past alice's own events, inside the server's: %v", res)
	}
}
