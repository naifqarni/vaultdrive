package server_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// The office relay tests play the web app's office editor: the messages are
// ciphertext to the server, so short random base64 stands in for them.

type officeConn struct {
	t  *testing.T
	ws *websocket.Conn
}

func dialOffice(t *testing.T, base, path, token string) *officeConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := strings.Replace(base, "http://", "ws://", 1) + path + "?token=" + token
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return &officeConn{t, ws}
}

func (o *officeConn) read() J {
	o.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := o.ws.Read(ctx)
	if err != nil {
		o.t.Fatalf("read: %v", err)
	}
	var f J
	if typ != websocket.MessageText || json.Unmarshal(data, &f) != nil {
		o.t.Fatalf("frame: %d %s", typ, data)
	}
	return f
}

// expect reads one frame and checks the given fields.
func (o *officeConn) expect(want J) J {
	o.t.Helper()
	f := o.read()
	for k, v := range want {
		if f[k] != v {
			o.t.Fatalf("frame %v: %s is %v, want %v", f, k, f[k], v)
		}
	}
	return f
}

func (o *officeConn) send(v any) {
	o.t.Helper()
	var b []byte
	if s, ok := v.(string); ok {
		b = []byte(s)
	} else {
		b, _ = json.Marshal(v)
	}
	if err := o.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		o.t.Fatal(err)
	}
}

func officeToken(t *testing.T, c *client, v, link string) (string, bool) {
	t.Helper()
	res := c.ok("POST", "/drive/v2/volumes/"+v+"/links/"+link+"/office/token", nil)
	if res["Path"] != "/drive/v2/office/ws" {
		t.Fatalf("token answer: %v", res)
	}
	return res["Token"].(string), res["Write"].(bool)
}

func tokenClaims(t *testing.T, token string) J {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q is not a JWT", token)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims J
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		t.Fatalf("token payload: %s", payload)
	}
	return claims
}

func TestOfficeRelay(t *testing.T) {
	alice, st := newServer(t)
	users := map[string]*client{"alice": alice}
	for _, n := range []string{"alice", "bob", "carol", "mallory"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if users[n] == nil {
			users[n] = &client{t: t, base: alice.base}
		}
		users[n].login(n, "password1")
	}
	bob, carol, mallory := users["bob"], users["carol"], users["mallory"]
	v, root := alice.bootstrap()
	for _, c := range []*client{bob, carol} {
		c.bootstrap()
	}
	userID := func(c *client) string { return c.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string) }

	// A folder shared with bob as a viewer and with carol as an editor.
	shared := alice.folder(v, root, "shared")
	file, fileRev, _ := alice.smallFile(v, shared, "sheet.xlsx")
	other, otherRev, _ := alice.smallFile(v, shared, "other.xlsx")
	// Revisions as the web app's Drive SDK names them.
	rev := v + "~" + file + "~" + fileRev
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"})["Share"].(J)["ID"].(string)
	for to, perms := range map[*client]int{bob: 4, carol: 6} {
		email := map[*client]string{bob: "bob@example.test", carol: "carol@example.test"}[to]
		inv := alice.ok("POST", "/drive/v2/shares/"+shareID+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": email,
			"Permissions": perms, "KeyPacket": base64.StdEncoding.EncodeToString([]byte("kp")), "KeyPacketSignature": "kps"}})["Invitation"].(J)
		to.ok("POST", "/drive/v2/shares/invitations/"+inv["InvitationID"].(string)+"/accept", J{"SessionKeySignature": "sks"})
	}

	// Tokens: the owner and the editor may write, the viewer may not.
	tokA, w := officeToken(t, alice, v, file)
	claims := tokenClaims(t, tokA)
	if !w || claims["VolumeID"] != v || claims["LinkID"] != file || claims["UserID"] != userID(alice) || claims["UID"] != alice.uid || claims["Write"] != true ||
		claims["Name"] != "alice" || claims["exp"].(float64) > float64(time.Now().Add(5*time.Minute+time.Second).Unix()) {
		t.Fatalf("owner's token: %v %v", w, claims)
	}
	tokB, w := officeToken(t, bob, v, file)
	if w || tokenClaims(t, tokB)["Write"] != false {
		t.Fatal("the viewer got a write token")
	}
	tokC, w := officeToken(t, carol, v, file)
	if !w {
		t.Fatal("the editor got a read-only token")
	}
	tokenPath := func(link string) string { return "/drive/v2/volumes/" + v + "/links/" + link + "/office/token" }
	if status, _ := mallory.call("POST", tokenPath(file), nil); status == 200 {
		t.Fatal("a stranger got a token")
	}
	if status, _ := alice.call("POST", tokenPath(shared), nil); status != 422 {
		t.Fatal("a folder got a token")
	}
	if status, _ := alice.call("POST", tokenPath("nope"), nil); status != 422 {
		t.Fatal("a missing link got a token")
	}
	draft := alice.ok("POST", "/drive/v2/volumes/"+v+"/files", J{"ParentLinkID": root, "Name": "enc:draft", "Hash": "hash:draft", "MIMEType": "text/plain",
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "SignatureAddress": "alice@example.test",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(96))})["File"].(J)["ID"].(string)
	if status, _ := alice.call("POST", tokenPath(draft), nil); status != 422 {
		t.Fatal("a draft got a token")
	}

	// A bad token is refused before the upgrade.
	// Change the first character: it carries six whole bits, so the token always changes
	// (the last characters can carry padding bits, and could already read "xx").
	flipped := "A"
	if tokA[0] == 'A' {
		flipped = "B"
	}
	for _, bad := range []string{"bogus", flipped + tokA[1:]} {
		resp, err := http.Get(alice.base + "/drive/v2/office/ws?token=" + bad)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var res J
		if json.Unmarshal(body, &res); resp.StatusCode != 401 || res["Code"] != 401.0 || res["Error"] != "Invalid token" {
			t.Fatalf("bad token: %d %s", resp.StatusCode, body)
		}
	}

	// Alice, then carol through the web app's /api prefix, then bob.
	a := dialOffice(t, alice.base, "/drive/v2/office/ws", tokA)
	wel := a.expect(J{"t": "welcome", "you": 1.0, "write": true, "seq": 0.0})
	if m := wel["members"].([]any); len(m) != 1 || m[0].(J)["user"] != userID(alice) || m[0].(J)["name"] != "alice" ||
		len(wel["log"].([]any)) != 0 || wel["cp"].(J)["rev"] != "" || wel["cp"].(J)["seq"] != 0.0 {
		t.Fatalf("first welcome: %v", wel)
	}
	c := dialOffice(t, alice.base, "/api/drive/v2/office/ws", tokC)
	if wel := c.expect(J{"t": "welcome", "you": 2.0, "write": true}); len(wel["members"].([]any)) != 2 {
		t.Fatalf("second welcome: %v", wel)
	}
	if m := a.expect(J{"t": "join"})["member"].(J); m["id"] != 2.0 || m["user"] != userID(carol) || m["name"] != "carol" || m["write"] != true {
		t.Fatalf("join: %v", m)
	}
	b := dialOffice(t, alice.base, "/drive/v2/office/ws", tokB)
	b.expect(J{"t": "welcome", "you": 3.0, "write": false})
	for _, o := range []*officeConn{a, c} {
		if m := o.expect(J{"t": "join"})["member"].(J); m["id"] != 3.0 || m["write"] != false {
			t.Fatalf("viewer's join: %v", m)
		}
	}

	// Edits get one order, echoed to their sender too.
	a.send(J{"t": "m", "d": "bTE="})
	for _, o := range []*officeConn{a, c, b} {
		o.expect(J{"t": "m", "seq": 1.0, "from": 1.0, "d": "bTE="})
	}
	c.send(J{"t": "m", "d": "bTI="})
	for _, o := range []*officeConn{a, c, b} {
		o.expect(J{"t": "m", "seq": 2.0, "from": 2.0, "d": "bTI="})
	}
	// The viewer's edit is refused and not relayed.
	b.send(J{"t": "m", "d": "dmlldw=="})
	b.expect(J{"t": "error", "code": "read-only"})
	a.send(J{"t": "m", "d": "bTM="})
	for _, o := range []*officeConn{a, c, b} {
		o.expect(J{"t": "m", "seq": 3.0, "from": 1.0})
	}
	// Presence goes to the others only, from viewers too.
	b.send(J{"t": "p", "d": "Y3Vyc29y"})
	a.expect(J{"t": "p", "from": 3.0, "d": "Y3Vyc29y"})
	c.expect(J{"t": "p", "from": 3.0})
	a.send(J{"t": "p", "d": "YQ=="})
	a.send(J{"t": "m", "d": "bTQ="})
	b.expect(J{"t": "p", "from": 1.0, "d": "YQ=="})
	c.expect(J{"t": "p", "from": 1.0})
	for _, o := range []*officeConn{a, c, b} {
		o.expect(J{"t": "m", "seq": 4.0}) // for a, not its own presence
	}

	// Checkpoints.
	a.send(`{"t":"cp","rev":"r1","seq":9}`)
	a.expect(J{"t": "error", "code": "bad-checkpoint"})
	b.send(`{"t":"cp","rev":"r1","seq":1}`)
	b.expect(J{"t": "error", "code": "bad-checkpoint"})
	a.send("not json")
	a.expect(J{"t": "error", "code": "bad-message"})
	// A checkpoint names a stored revision of this file: the other editors
	// download it, so it may not be another file's, or anything else.
	for _, bad := range []string{"rev-2", fileRev, v + "~" + other + "~" + otherRev, v + "~" + file + "~" + otherRev, v + "~" + file + "~nope", rev + "~x"} {
		c.send(J{"t": "cp", "rev": bad, "seq": 2})
		c.expect(J{"t": "error", "code": "bad-checkpoint"})
	}
	c.send(J{"t": "cp", "rev": rev, "seq": 2})
	for _, o := range []*officeConn{a, c, b} {
		o.expect(J{"t": "cp", "rev": rev, "seq": 2.0})
	}
	a.send(J{"t": "cp", "rev": rev, "seq": 1})
	a.expect(J{"t": "error", "code": "bad-checkpoint"})

	// A late joiner gets the checkpoint and only the edits after it.
	late := dialOffice(t, alice.base, "/drive/v2/office/ws", tokC)
	wel = late.expect(J{"t": "welcome", "you": 4.0, "seq": 4.0})
	log := wel["log"].([]any)
	if cp := wel["cp"].(J); cp["rev"] != rev || cp["seq"] != 2.0 || len(log) != 2 ||
		log[0].(J)["seq"] != 3.0 || log[0].(J)["d"] != "bTM=" || log[1].(J)["seq"] != 4.0 || len(wel["members"].([]any)) != 4 {
		t.Fatalf("late welcome: %v", wel)
	}
	for _, o := range []*officeConn{a, c, b} {
		o.expect(J{"t": "join"})
	}

	// Leaving.
	b.ws.Close(websocket.StatusNormalClosure, "")
	for _, o := range []*officeConn{a, c, late} {
		o.expect(J{"t": "leave", "id": 3.0})
	}
}

// closed reads until the relay closes the connection, and checks that it did
// so because the user's rights changed. It returns the frames that came
// before.
func (o *officeConn) closed() []J {
	o.t.Helper()
	var frames []J
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, data, err := o.ws.Read(ctx)
		cancel()
		if err != nil {
			var ce websocket.CloseError
			if !errors.As(err, &ce) || ce.Code != websocket.StatusPolicyViolation || ce.Reason != "Access to the file changed" {
				o.t.Fatalf("the connection ended with %v, want a close for changed access", err)
			}
			return frames
		}
		var f J
		json.Unmarshal(data, &f)
		frames = append(frames, f)
	}
}

func refusedOffice(t *testing.T, base, token, what string) {
	t.Helper()
	resp, err := http.Get(base + "/drive/v2/office/ws?token=" + token)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var res J
	if json.Unmarshal(body, &res); resp.StatusCode != 401 || res["Code"] != 401.0 || res["Error"] != "Invalid token" {
		t.Fatalf("%s: %d %s", what, resp.StatusCode, body)
	}
}

// A token, and a connection opened with it, grant only what their user may do
// now: taking away someone's access, or their right to edit, trashing the
// file or signing out ends their part in the session.
func TestOfficeRelayFollowsRights(t *testing.T) {
	alice, st, srv := newServerWith(t, server.Config{})
	hub := srv.OfficeHub()
	hub.WriteRecheck, hub.RecheckInterval = 0, 50*time.Millisecond
	users := map[string]*client{"alice": alice}
	for _, n := range []string{"alice", "bob", "carol", "dave"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if users[n] == nil {
			users[n] = &client{t: t, base: alice.base}
		}
		users[n].login(n, "password1")
	}
	bob, carol, dave := users["bob"], users["carol"], users["dave"]
	v, root := alice.bootstrap()
	for _, c := range []*client{bob, carol, dave} {
		c.bootstrap()
	}
	shared := alice.folder(v, root, "shared")
	file, _, _ := alice.smallFile(v, shared, "sheet.xlsx")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk", "SharePassphrase": "sp",
		"SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "New Share"})["Share"].(J)["ID"].(string)
	sp := "/drive/v2/shares/" + shareID
	member := map[*client]string{}
	for _, to := range []struct {
		c     *client
		email string
		perms float64
	}{{bob, "bob@example.test", 4}, {carol, "carol@example.test", 6}, {dave, "dave@example.test", 22}} {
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
	dial := func(c *client) *officeConn {
		t.Helper()
		token, _ := officeToken(t, c, v, file)
		return dialOffice(t, alice.base, "/drive/v2/office/ws", token)
	}

	// A token is no use once its user has lost the file.
	tokB, _ := officeToken(t, bob, v, file)
	b := dial(bob)
	b.expect(J{"t": "welcome", "you": 1.0, "write": false})
	alice.ok("DELETE", sp+"/members/"+member[bob], nil)
	refusedOffice(t, alice.base, tokB, "a removed member's token")
	// Nor is an open connection: a viewer who only listens is cut off.
	if frames := b.closed(); len(frames) != 0 {
		t.Fatalf("the removed viewer still got %v", frames)
	}

	a := dial(alice)
	a.expect(J{"t": "welcome", "write": true})
	c := dial(carol)
	c.expect(J{"t": "welcome", "you": 3.0, "write": true})
	a.expect(J{"t": "join"})
	c.send(J{"t": "m", "d": "bTE="})
	for _, o := range []*officeConn{a, c} {
		o.expect(J{"t": "m", "seq": 1.0, "from": 3.0})
	}

	// An editor made a viewer can no longer edit through the connection they
	// have: the edit is not relayed and the connection ends, so that their
	// editor reopens the file read-only.
	tokC, _ := officeToken(t, carol, v, file)
	alice.ok("PUT", sp+"/members/"+member[carol], J{"Permissions": 4})
	c.send(J{"t": "m", "d": "bTI="})
	for _, f := range c.closed() {
		if f["t"] == "m" {
			t.Fatalf("the former editor's edit was relayed: %v", f)
		}
	}
	a.expect(J{"t": "leave", "id": 3.0})
	// The token from before says "write"; the connection does not.
	c = dialOffice(t, alice.base, "/drive/v2/office/ws", tokC)
	c.expect(J{"t": "welcome", "you": 4.0, "write": false, "seq": 1.0})
	a.expect(J{"t": "join"})
	c.send(J{"t": "m", "d": "bTI="})
	c.expect(J{"t": "error", "code": "read-only"})

	// Trashing the file ends the editors' write connections (a trashed file
	// opens read-only); the viewer stays.
	d := dial(dave)
	d.expect(J{"t": "welcome", "you": 5.0, "write": true})
	for _, o := range []*officeConn{a, c} {
		o.expect(J{"t": "join"})
	}
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{file}})
	a.closed()
	d.closed()
	left := map[any]bool{}
	for range 2 {
		left[c.expect(J{"t": "leave"})["id"]] = true
	}
	if !left[2.0] || !left[5.0] {
		t.Fatalf("who left: %v", left)
	}
	alice.ok("PUT", "/drive/v2/volumes/"+v+"/trash/restore_multiple", J{"LinkIDs": []string{file}})

	// Signing out ends the session's connections and its tokens.
	tokD, _ := officeToken(t, dave, v, file)
	d = dialOffice(t, alice.base, "/drive/v2/office/ws", tokD)
	d.expect(J{"t": "welcome", "you": 6.0, "write": true})
	c.expect(J{"t": "join"})
	dave.ok("DELETE", "/auth/v4", nil)
	d.closed()
	c.expect(J{"t": "leave", "id": 6.0})
	refusedOffice(t, alice.base, tokD, "a signed-out session's token")
}
