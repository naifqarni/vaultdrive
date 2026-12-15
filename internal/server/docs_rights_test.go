package server_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// A Docs real-time connection does not outlive the rights behind its token:
// a removed member is cut off even if they only listen, an editor made a
// viewer cannot send another update and is told to reopen read-only, and
// signing out ends the session's connections. Before the relay read the
// rights again, all three kept going for as long as the socket stayed open.
func TestDocsRelayFollowsRights(t *testing.T) {
	alice, st, srv := newServerWith(t, server.Config{})
	hub := srv.DocsHub()
	hub.WriteRecheck, hub.RecheckInterval = 0, 50*time.Millisecond
	users := map[string]*client{"alice": alice}
	for _, n := range []string{"alice", "bob", "carol"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if users[n] == nil {
			users[n] = &client{t: t, base: alice.base}
		}
		users[n].login(n, "password1")
	}
	bob, carol := users["bob"], users["carol"]
	v, root := alice.bootstrap()
	bob.bootstrap()
	carol.bootstrap()
	shared := alice.folder(v, root, "shared")
	doc := alice.createDoc(v, shared, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"})["Share"].(J)["ID"].(string)
	sp := "/drive/v2/shares/" + shareID
	member := map[*client]string{}
	for _, to := range []struct {
		c     *client
		email string
		perms float64
	}{{bob, "bob@example.test", 4}, {carol, "carol@example.test", 6}} {
		inv := alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": to.email,
			"Permissions": to.perms, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)
		to.c.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
		for _, m := range alice.ok("GET", sp+"/members", nil)["Members"].([]any) {
			if m.(J)["Permissions"] == to.perms {
				member[to.c] = m.(J)["MemberID"].(string)
			}
		}
		if member[to.c] == "" {
			t.Fatalf("no member for %s", to.email)
		}
	}

	a := connect(t, alice.base, token(t, alice, dp, nil))
	a.joined(0)

	// A viewer who only listens is cut off once removed, and the token they
	// still hold opens nothing.
	tokB := token(t, bob, dp, nil)
	b := connect(t, alice.base, tokB)
	b.joined(0)
	a.expectEvents(rts.EventServerRequestsState)
	alice.ok("DELETE", sp+"/members/"+member[bob], nil)
	if code := closeCode(t, b); code != rts.CloseUnauthorized {
		t.Fatalf("removed viewer closed with %d, want %d", code, rts.CloseUnauthorized)
	}
	ws, _, err := dialRTS(t, alice.base, tokB)
	if err != nil {
		t.Fatal(err)
	}
	if code := closeCode(t, &editor{t, ws}); code != rts.CloseUnauthorized {
		t.Fatalf("removed member's token: closed with %d", code)
	}

	// An editor made a viewer: the next update is not relayed, and the
	// connection ends with "read only mode required".
	c := connect(t, alice.base, token(t, carol, dp, nil))
	c.joined(0)
	a.expectEvents(rts.EventServerRequestsState)
	du, id := newUpdate("carol@example.test")
	c.send(rts.MarshalClientUpdates([][]byte{du}))
	if m := c.read(); m.Type != rts.ServerMessageAck || m.Acks[0] != id {
		t.Fatalf("ack: %+v", m)
	}
	if m := a.read(); m.Type != rts.ServerRelayDocumentUpdates {
		t.Fatalf("relayed: %+v", m)
	}
	alice.ok("PUT", sp+"/members/"+member[carol], J{"Permissions": 4})
	du2, _ := newUpdate("carol@example.test")
	c.send(rts.MarshalClientUpdates([][]byte{du2}))
	if code := closeCode(t, c); code != rts.CloseReadOnlyRequired {
		t.Fatalf("demoted editor closed with %d, want %d", code, rts.CloseReadOnlyRequired)
	}

	// Reopened read-only, the connection works; signing out ends it.
	ids := alice.ok("GET", dp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any)
	var last any
	if len(ids) > 0 {
		last = ids[len(ids)-1]
	}
	c = connect(t, alice.base, token(t, carol, dp, last))
	untilEvent(t, c, rts.EventServerSentEverything)
	untilEvent(t, a, rts.EventServerRequestsState)
	carol.ok("DELETE", "/auth/v4", nil)
	if code := closeCode(t, c); code != rts.CloseUnauthorized {
		t.Fatalf("signed-out session closed with %d", code)
	}

	// The owner, who kept their rights throughout, is still connected and
	// never received the demoted editor's second update.
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{doc}})
	if code := closeCode(t, a); code != rts.CloseReadOnlyRequired {
		t.Fatalf("owner of a trashed document closed with %d", code)
	}
}

// untilEvent reads until a message carries an event of type typ, skipping
// pending updates and commit announcements.
func untilEvent(t *testing.T, e *editor, typ int) {
	t.Helper()
	for {
		m := e.read()
		for _, ev := range m.Events {
			if ev.Type == typ {
				return
			}
		}
	}
}
