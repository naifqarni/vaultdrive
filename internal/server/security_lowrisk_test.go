package server_test

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// downloadToken returns the download URL and token of a file's first block.
func (c *client) downloadToken(v, fileID, revID string) (string, string) {
	c.t.Helper()
	b := c.ok("GET", "/drive/v2/volumes/"+v+"/files/"+fileID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
	return b["BareURL"].(string), b["Token"].(string)
}

// Security review item 10: download tokens last an hour and stop working
// when the session that asked for them ends.
func TestStorageTokenLifetimeAndSession(t *testing.T) {
	c, v, root := setup(t)
	pub := c.folder(v, root, "pub")
	fileID, revID, data := c.smallFile(v, pub, "f")
	url, token := c.downloadToken(v, fileID, revID)
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 8 {
		t.Fatalf("token: %q", token)
	}
	if exp := time.Unix(int64(binary.BigEndian.Uint64(raw[:8])), 0); time.Until(exp) > time.Hour+time.Minute {
		t.Fatalf("download token valid until %v", exp)
	}
	if status, got := c.storage("GET", url, token, nil); status != 200 || string(got) != string(data) {
		t.Fatalf("download: %d", status)
	}
	// A second session's tokens keep working when the first signs out.
	other := &client{t: t, base: c.base}
	other.login("alice", "correct horse")
	_, otherToken := other.downloadToken(v, fileID, revID)
	c.ok("DELETE", "/auth/v4", nil)
	if status, _ := c.storage("GET", url, token, nil); status != 404 {
		t.Fatalf("token of a signed-out session: %d", status)
	}
	if status, _ := other.storage("GET", url, otherToken, nil); status != 200 {
		t.Fatalf("token of a live session: %d", status)
	}

	// Public-link tokens die with the link.
	shareID := other.newShare(v, pub)
	tok, urlID := other.publicURL(shareID, "abcdefghijkl", 2)
	anon := &client{t: t, base: c.base}
	if status, res := publicLogin(anon, tok, "abcdefghijkl"); status != 200 {
		t.Fatalf("public login: %v", res)
	}
	pb := anon.ok("GET", "/drive/unauth/v2/volumes/"+v+"/files/"+fileID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
	if status, _ := anon.storage("GET", pb["BareURL"].(string), pb["Token"].(string), nil); status != 200 {
		t.Fatalf("public download: %d", status)
	}
	other.ok("DELETE", "/drive/shares/"+shareID+"/urls/"+urlID, nil)
	if status, _ := anon.storage("GET", pb["BareURL"].(string), pb["Token"].(string), nil); status != 404 {
		t.Fatalf("token of a revoked public link: %d", status)
	}
}

// Security review item 12: without a configured domain, a sign-up cannot
// choose its address domain through the Host header.
func TestSignupNeedsConfiguredDomain(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true})
	guest := c.ok("POST", "/auth/v4/sessions", nil)
	g := c.as(guest["UID"].(string), guest["AccessToken"].(string))
	host := "127.0.0.1"
	g.refused("POST", "/core/v4/users", J{"Username": "mallory", "Type": 1, "Domain": host, "Auth": verifierFor(t, c, "pw")}, 422, 2001)
}

// Security review item 13: members lose access to a shared folder while the
// owner has it in the trash, and get it back on restore.
func TestTrashedShareHidesFromMembers(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	shared := alice.folder(v, root, "shared")
	alice.smallFile(v, shared, "inside")
	alice.shareWith(v, shared, bob, "bob@example.test", 4)
	children := "/drive/v2/volumes/" + v + "/folders/" + shared + "/children"
	bob.ok("GET", children, nil)
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{shared}})
	if status, res := bob.call("GET", children, nil); status != 422 {
		t.Fatalf("member listed a trashed share: %d %v", status, res)
	}
	alice.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{shared}})
	bob.ok("GET", children, nil)
}

// Security review item 14: the public-link path walk stops at the top of
// what a signed-in member can see.
func TestPublicPathStopsAtMemberShare(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	outer := alice.folder(v, root, "outer")
	inner := alice.folder(v, outer, "inner")
	file, _, _ := alice.smallFile(v, inner, "f")
	token, _ := alice.publicURL(alice.newShare(v, outer), "abcdefghijkl", 2)
	alice.shareWith(v, inner, bob, "bob@example.test", 4)
	got := bob.ok("GET", "/drive/urls/"+token+"/links/"+file+"/path", nil)["ParentLinkIDs"].([]any)
	if len(got) != 1 || got[0] != inner {
		t.Fatalf("member's path: %v", got)
	}
	// The owner still gets the whole path up to the link.
	if got := alice.ok("GET", "/drive/urls/"+token+"/links/"+file+"/path", nil)["ParentLinkIDs"].([]any); len(got) != 2 || got[1] != outer {
		t.Fatalf("owner's path: %v", got)
	}
}

// Security review item 15: the access limit holds even when visitors all
// fetch /info before anyone signs in.
func TestPublicLinkAccessLimitAtAuth(t *testing.T) {
	c, v, root := setup(t)
	shareID := c.newShare(v, c.folder(v, root, "pub"))
	token, urlID := c.publicURL(shareID, "abcdefghijkl", 2)
	c.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"MaxAccesses": 1})
	var visitors []*client
	var infos []J
	for i := 0; i < 2; i++ {
		a := &client{t: t, base: c.base}
		visitors = append(visitors, a)
		infos = append(infos, a.ok("GET", "/drive/urls/"+token+"/info", nil))
	}
	auth := func(a *client, info J) (int, J) {
		sa, err := srp.NewAuth(int(info["Version"].(float64)), "", []byte("abcdefghijkl"), info["UrlPasswordSalt"].(string),
			info["Modulus"].(string), info["ServerEphemeral"].(string))
		if err != nil {
			t.Fatal(err)
		}
		p, err := sa.GenerateProofs(2048)
		if err != nil {
			t.Fatal(err)
		}
		return a.call("POST", "/drive/urls/"+token+"/auth", J{"SRPSession": info["SRPSession"],
			"ClientEphemeral": base64.StdEncoding.EncodeToString(p.ClientEphemeral), "ClientProof": base64.StdEncoding.EncodeToString(p.ClientProof)})
	}
	if status, res := auth(visitors[0], infos[0]); status != 200 {
		t.Fatalf("first visitor: %d %v", status, res)
	}
	status, res := auth(visitors[1], infos[1])
	expectAPIError(t, "second visitor past the limit", status, res, 422, 2501)
}

// Security review item 16: an account may try only a few unknown device
// codes before code lookups are refused.
func TestDeviceCodeGuessLimit(t *testing.T) {
	c, _, _ := setup(t)
	anon := &client{t: t, base: c.base}
	code := anon.ok("GET", "/auth/v4/sessions/forks", nil)["UserCode"].(string)
	c.ok("GET", "/auth/v4/sessions/forks/code/"+code, nil)
	for i := 0; i < 10; i++ {
		c.refused("GET", "/auth/v4/sessions/forks/code/WRONG"+string(rune('A'+i)), nil, 422, 2501)
	}
	c.refused("GET", "/auth/v4/sessions/forks/code/"+code, nil, 422, 2028)
	c.refused("POST", "/auth/v4/sessions/forks", J{"Payload": "p", "ChildClientID": "cli", "Independent": 0, "UserCode": code}, 422, 2028)
}
