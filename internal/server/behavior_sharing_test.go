package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// newShare shares a folder of the caller's volume and returns the share ID.
func (c *client) newShare(v, folder string) string {
	c.t.Helper()
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	return c.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": folder, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"})["Share"].(J)["ID"].(string)
}

// invite invites a user to a share and returns the invitation ID.
func (c *client) invite(shareID, email string, perms int) string {
	c.t.Helper()
	return c.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": email,
		"Permissions": perms, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)["InvitationID"].(string)
}

// publicURL creates a public link on a share with the given password and flags.
func (c *client) publicURL(shareID, password string, flags int) (token, urlID string) {
	c.t.Helper()
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte(password), srpmod.Signed, salt)
	if err != nil {
		c.t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	url := c.ok("POST", "/drive/shares/"+shareID+"/urls", J{"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": flags, "MaxAccesses": 0,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password", "ExpirationDuration": 0})["ShareURL"].(J)
	return url["Token"].(string), url["ShareURLID"].(string)
}

func shareTypes(res J) map[float64]int {
	out := map[float64]int{}
	for _, s := range res["Shares"].([]any) {
		out[s.(J)["Type"].(float64)]++
	}
	return out
}

// Rule 11.1: share types and states, and GET drive/shares honours ShareType.
func TestBehavior11_1_ShareTypesAndFilter(t *testing.T) {
	c, v, root := setup(t)
	c.newShare(v, c.folder(v, root, "shared"))
	all := shareTypes(c.ok("GET", "/drive/shares?ShowAll=1", nil))
	if all[1] != 1 || all[2] != 1 {
		t.Fatalf("all shares: %v", all)
	}
	for _, ty := range []string{"1", "2"} {
		got := shareTypes(c.ok("GET", "/drive/shares?ShareType="+ty, nil))
		if len(got) != 1 || got[map[string]float64{"1": 1, "2": 2}[ty]] != 1 {
			t.Fatalf("ShareType=%s: %v", ty, got)
		}
	}
	if got := c.ok("GET", "/drive/shares?ShareType=3", nil)["Shares"].([]any); len(got) != 0 {
		t.Fatalf("ShareType=3 with no devices: %v", got)
	}
	for _, s := range c.ok("GET", "/drive/shares", nil)["Shares"].([]any) {
		if st := s.(J)["State"].(float64); st != 1 {
			t.Fatalf("active share with state %v", st)
		}
	}
}

// Rule 11.2: the permission integers 4, 6 and 22 are stored and returned
// unchanged on invitations and members.
func TestBehavior11_2_PermissionsRoundTrip(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "s"))
	sp := "/drive/v2/shares/" + shareID
	inv := alice.invite(shareID, "bob@example.test", 4)
	for _, p := range []float64{6, 22, 4} {
		alice.ok("PUT", sp+"/invitations/"+inv, J{"Permissions": p})
		got := alice.ok("GET", sp+"/invitations", nil)["Invitations"].([]any)[0].(J)["Permissions"].(float64)
		if got != p {
			t.Fatalf("invitation permissions: got %v, want %v", got, p)
		}
	}
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	member := alice.ok("GET", sp+"/members", nil)["Members"].([]any)[0].(J)
	if member["Permissions"].(float64) != 4 {
		t.Fatalf("member permissions after accept: %v", member)
	}
	for _, p := range []float64{22, 6} {
		alice.ok("PUT", sp+"/members/"+member["MemberID"].(string), J{"Permissions": p})
		if got := alice.ok("GET", sp+"/members", nil)["Members"].([]any)[0].(J)["Permissions"].(float64); got != p {
			t.Fatalf("member permissions: got %v, want %v", got, p)
		}
	}
}

// Rule 11.3: a node gets one standard share; a second attempt is 2500. Force=0
// refuses while members remain, Force=1 removes everything with the share.
func TestBehavior11_3_OneShareAndForceDelete(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	folder := alice.folder(v, root, "s")
	shareID := alice.newShare(v, folder)
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	status, res := alice.call("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": folder, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "again"})
	expectAPIError(t, "second share", status, res, 422, 2500)

	inv := alice.invite(shareID, "bob@example.test", 4)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	alice.publicURL(shareID, "abcdefghijkl", 2)
	if status, _ := alice.call("DELETE", "/drive/shares/"+shareID+"?Force=0", nil); status != 422 {
		t.Fatal("Force=0 deleted a share that still has members")
	}
	if status, _ := alice.call("DELETE", "/drive/shares/"+shareID, nil); status != 422 {
		t.Fatal("delete without Force removed a share that still has members")
	}
	alice.ok("DELETE", "/drive/shares/"+shareID+"?Force=1", nil)
	if status, res := alice.call("GET", "/drive/shares/"+shareID, nil); status != 422 || code(res) != 2501 {
		t.Fatalf("share after forced delete: %d %v", status, res)
	}
	if got := bob.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any); len(got) != 0 {
		t.Fatalf("member still sees the share: %v", got)
	}
	// The node can be shared again afterwards.
	alice.newShare(v, folder)
}

// Rule 11.4: invite, list, read, accept or reject; handled or revoked
// invitations answer 2501 and are no longer listed.
func TestBehavior11_4_InvitationLifecycle(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	listed := func() []any { return bob.ok("GET", "/drive/v2/shares/invitations", nil)["Invitations"].([]any) }

	s1 := alice.newShare(v, alice.folder(v, root, "one"))
	inv1 := alice.invite(s1, "bob@example.test", 6)
	if got := listed(); len(got) != 1 || got[0].(J)["InvitationID"] != inv1 || got[0].(J)["ShareID"] != s1 {
		t.Fatalf("pending invitations: %v", got)
	}
	one := bob.ok("GET", "/drive/v2/shares/invitations/"+inv1, nil)
	if one["Invitation"].(J)["Permissions"].(float64) != 6 || one["Share"].(J)["ShareID"] != s1 {
		t.Fatalf("invitation: %v", one)
	}
	// Only the invitee can read it.
	if status, res := alice.call("GET", "/drive/v2/shares/invitations/"+inv1, nil); status != 422 || code(res) != 2501 {
		t.Fatalf("inviter read the invitee's invitation: %d %v", status, res)
	}
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv1+"/accept", J{"SessionKeySignature": "sks"})
	if got := listed(); len(got) != 0 {
		t.Fatalf("accepted invitation still listed: %v", got)
	}
	if members := alice.ok("GET", "/drive/v2/shares/"+s1+"/members", nil)["Members"].([]any); len(members) != 1 {
		t.Fatalf("members after accept: %v", members)
	}
	for _, act := range []string{"accept", "reject"} {
		status, res := bob.call("POST", "/drive/v2/shares/invitations/"+inv1+"/"+act, J{"SessionKeySignature": "sks"})
		expectAPIError(t, act+" a handled invitation", status, res, 422, 2501)
	}

	s2 := alice.newShare(v, alice.folder(v, root, "two"))
	inv2 := alice.invite(s2, "bob@example.test", 4)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv2+"/reject", nil)
	if got := listed(); len(got) != 0 {
		t.Fatalf("rejected invitation still listed: %v", got)
	}
	if got := alice.ok("GET", "/drive/v2/shares/"+s2+"/invitations", nil)["Invitations"].([]any); len(got) != 0 {
		t.Fatalf("rejected invitation still pending for the inviter: %v", got)
	}

	s3 := alice.newShare(v, alice.folder(v, root, "three"))
	inv3 := alice.invite(s3, "bob@example.test", 4)
	alice.ok("DELETE", "/drive/v2/shares/"+s3+"/invitations/"+inv3, nil)
	status, res := bob.call("GET", "/drive/v2/shares/invitations/"+inv3, nil)
	expectAPIError(t, "revoked invitation", status, res, 422, 2501)
	status, res = bob.call("POST", "/drive/v2/shares/invitations/"+inv3+"/accept", J{"SessionKeySignature": "sks"})
	expectAPIError(t, "accept a revoked invitation", status, res, 422, 2501)
}

// Rule 11.6: the member reads the share with their own membership first,
// carrying Permissions, MemberID, Inviter and CreateTime.
func TestBehavior11_6_MembershipOnShare(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "s"))
	inv := alice.invite(shareID, "bob@example.test", 6)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	ms := bob.ok("GET", "/drive/shares/"+shareID, nil)["Memberships"].([]any)
	if len(ms) == 0 {
		t.Fatal("member's share has no Memberships")
	}
	m := ms[0].(J)
	if m["Permissions"].(float64) != 6 || m["MemberID"] == nil || m["MemberID"] == "" || m["Inviter"] != "alice@example.test" || m["CreateTime"] == nil {
		t.Fatalf("membership: %v", m)
	}
	if int(m["Permissions"].(float64))&4 == 0 {
		t.Fatal("membership lacks the read bit")
	}
}

// Rule 11.7: Flags are stored and returned unchanged; new links default to
// viewer and unlimited accesses.
func TestBehavior11_7_PublicLinkFlags(t *testing.T) {
	c, v, root := setup(t)
	for _, flags := range []int{2, 3} {
		shareID := c.newShare(v, c.folder(v, root, "f"+string(rune('0'+flags))))
		_, urlID := c.publicURL(shareID, "abcdefghijklcustom", flags)
		url := c.ok("GET", "/drive/shares/"+shareID+"/urls", nil)["ShareURLs"].([]any)[0].(J)
		if url["ShareURLID"] != urlID || url["Flags"].(float64) != float64(flags) || url["Permissions"].(float64) != 4 || url["MaxAccesses"].(float64) != 0 {
			t.Fatalf("flags %d: %v", flags, url)
		}
		c.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"Flags": 3})
		if got := c.ok("GET", "/drive/shares/"+shareID+"/urls", nil)["ShareURLs"].([]any)[0].(J)["Flags"].(float64); got != 3 {
			t.Fatalf("flags after update: %v", got)
		}
	}
}

// Rule 11.8: public link access is its own SRP session. info returns the
// handshake fields; a wrong password is 2026; an unknown or revoked token 2501.
func TestBehavior11_8_PublicLinkSRP(t *testing.T) {
	c, v, root := setup(t)
	shareID := c.newShare(v, c.folder(v, root, "pub"))
	token, urlID := c.publicURL(shareID, "abcdefghijkl", 2)
	anon := &client{t: t, base: c.base}
	info := anon.ok("GET", "/drive/urls/"+token+"/info", nil)
	for _, k := range []string{"Modulus", "ServerEphemeral", "UrlPasswordSalt", "SRPSession", "Version", "Flags"} {
		if info[k] == nil || info[k] == "" {
			t.Fatalf("info lacks %s: %v", k, info)
		}
	}
	if info["Flags"].(float64) != 2 {
		t.Fatalf("info Flags: %v", info["Flags"])
	}
	status, res := publicLogin(anon, token, "not the password")
	expectAPIError(t, "wrong link password", status, res, 422, 2026)
	if status, res := publicLogin(anon, token, "abcdefghijkl"); status != 200 || res["UID"] == "" {
		t.Fatalf("public auth: %d %v", status, res)
	}
	stranger := &client{t: t, base: c.base}
	status, res = stranger.call("GET", "/drive/urls/nope/info", nil)
	expectAPIError(t, "unknown token", status, res, 422, 2501)
	c.ok("DELETE", "/drive/shares/"+shareID+"/urls/"+urlID, nil)
	status, res = stranger.call("GET", "/drive/urls/"+token+"/info", nil)
	expectAPIError(t, "revoked token", status, res, 422, 2501)
}

// When the owner lets editors manage access (PUT editors-can-share), editors
// are administrators of the share, as Proton's apps expect ("Can edit and
// manage access"): their membership and the member list say 22, and they may
// invite and list people. Turned off, they are editors again.
func TestEditorsCanShareMakesEditorsAdmins(t *testing.T) {
	alice, bob, carol, mallory, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	carol.bootstrap()
	mallory.bootstrap()
	shareID := alice.newShare(v, alice.folder(v, root, "team"))
	sp := "/drive/v2/shares/" + shareID
	bob.ok("POST", "/drive/v2/shares/invitations/"+alice.invite(shareID, "bob@example.test", 6)+"/accept", J{"SessionKeySignature": "sks"})

	inviteAs := func(c *client, from, to string) (int, J) {
		return c.call("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": from, "InviteeEmail": to,
			"Permissions": 4, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})
	}
	memberPerms := func() float64 {
		for _, m := range alice.ok("GET", sp+"/members", nil)["Members"].([]any) {
			if m.(J)["Email"] == "bob@example.test" {
				return m.(J)["Permissions"].(float64)
			}
		}
		return 0
	}
	rootPerms := func() float64 {
		for _, l := range bob.ok("GET", "/drive/v2/sharedwithme", nil)["Links"].([]any) {
			if l.(J)["ShareID"] == shareID {
				s := bob.ok("GET", "/drive/shares/"+shareID, nil)
				if m, ok := s["Memberships"].([]any); ok && len(m) > 0 {
					return m[0].(J)["Permissions"].(float64)
				}
			}
		}
		return 0
	}

	status, res := inviteAs(bob, "bob@example.test", "carol@example.test")
	expectAPIError(t, "editor invites", status, res, 422, 2011)
	if status, _ := bob.call("GET", sp+"/members", nil); status != 422 {
		t.Fatalf("an editor listed the members: %d", status)
	}

	alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": true})
	if got := memberPerms(); got != 22 {
		t.Fatalf("member permissions with editors managing access: %v, want 22", got)
	}
	if got := rootPerms(); got != 22 {
		t.Fatalf("editor's own membership with editors managing access: %v, want 22", got)
	}
	inv := bob.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "bob@example.test", "InviteeEmail": "carol@example.test",
		"Permissions": 4, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)["InvitationID"].(string)
	carol.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	if got := len(bob.ok("GET", sp+"/members", nil)["Members"].([]any)); got != 2 {
		t.Fatalf("members the editor sees: %d, want 2", got)
	}
	// A viewer stays a viewer.
	status, res = inviteAs(carol, "carol@example.test", "mallory@example.test")
	expectAPIError(t, "viewer invites", status, res, 422, 2011)

	alice.ok("PUT", "/drive/shares/"+shareID+"/editors-can-share", J{"Value": false})
	if got := memberPerms(); got != 6 {
		t.Fatalf("member permissions after turning it off: %v, want 6", got)
	}
	status, res = inviteAs(bob, "bob@example.test", "mallory@example.test")
	expectAPIError(t, "editor invites after turning it off", status, res, 422, 2011)
}
