package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"
	"github.com/coder/websocket"

	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// The Docs tests play the Docs web client: the document content is a list of
// updates the client encrypts, so random bytes stand in for the ciphertext.

// raw sends a binary request and returns the status and the raw answer.
func (c *client) raw(method, path string, body []byte, jsonBody any) (int, []byte) {
	c.t.Helper()
	var rd io.Reader
	ctype := "application/x-protobuf"
	if jsonBody != nil {
		b, _ := json.Marshal(jsonBody)
		rd, ctype = bytes.NewReader(b), "application/json"
	} else if body != nil {
		rd = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	req.Header.Set("Content-Type", ctype)
	if c.uid != "" {
		req.Header.Set("x-pm-uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (c *client) createDoc(v, parent string, typ int) string {
	c.t.Helper()
	return c.ok("POST", "/drive/v2/volumes/"+v+"/documents", J{"ParentLinkID": parent, "Name": "enc:doc", "Hash": "hash:doc" + string(rune('0'+typ)),
		"NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "SignatureAddress": "alice@example.test",
		"ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(64)), "ContentKeyPacketSignature": "cks",
		"ManifestSignature": "m", "DocumentType": typ})["Document"].(J)["LinkID"].(string)
}

func newUpdate(author string) ([]byte, string) {
	id := base64.RawURLEncoding.EncodeToString(randBytes(9))
	return rts.MarshalDocumentUpdate(randBytes(200), uint64(time.Now().UnixMilli()), author, id), id
}

type editor struct {
	t  *testing.T
	ws *websocket.Conn
}

func dialRTS(t *testing.T, base, token string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The same URL the web client builds (WebsocketConnection.buildConnectionUrl): note the "/?".
	url := strings.Replace(base, "http://", "ws://", 1) + "/websockets/?token=" + token + "&appversion=web-docs@5.0.0"
	return websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{"5.0.0"}})
}

func connect(t *testing.T, base, token string) *editor {
	t.Helper()
	ws, resp, err := dialRTS(t, base, token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if got := resp.Header.Get("Sec-WebSocket-Protocol"); got != "5.0.0" {
		t.Fatalf("subprotocol not echoed: %q", got)
	}
	ws.SetReadLimit(16 << 20)
	t.Cleanup(func() { ws.CloseNow() })
	return &editor{t, ws}
}

func (e *editor) read() *rts.ServerMessage {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := e.ws.Read(ctx)
	if err != nil {
		e.t.Fatalf("read: %v", err)
	}
	m, err := rts.UnmarshalServerMessage(data)
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

// expectEvents reads one message and checks it carries events of these types.
func (e *editor) expectEvents(types ...int) []*rts.Event {
	e.t.Helper()
	m := e.read()
	if m.Type != rts.ServerRelayClientEvents || len(m.Events) != len(types) {
		e.t.Fatalf("want events %v, got %+v", types, m)
	}
	for i, ev := range m.Events {
		if ev.Type != types[i] {
			e.t.Fatalf("want events %v, got type %d at %d", types, ev.Type, i)
		}
	}
	return m.Events
}

func (e *editor) send(msg []byte) {
	e.t.Helper()
	if err := e.ws.Write(context.Background(), websocket.MessageBinary, msg); err != nil {
		e.t.Fatal(err)
	}
}

// joined reads what a fresh connection gets once it is in: the pending
// updates, if any, then the ready and caught-up events.
func (e *editor) joined(pending int) {
	e.t.Helper()
	if pending > 0 {
		if m := e.read(); m.Type != rts.ServerRelayDocumentUpdates || len(m.Updates) != pending {
			e.t.Fatalf("pending updates: %+v", m)
		}
	}
	ev := e.expectEvents(rts.EventServerReady, rts.EventServerSentEverything)
	var ready struct {
		ConnectionID                                    string `json:"connectionId"`
		ClientUpgradeRecommended, ClientUpgradeRequired *bool
	}
	if err := json.Unmarshal(ev[0].Content, &ready); err != nil || ready.ConnectionID == "" || ready.ClientUpgradeRequired == nil {
		e.t.Fatalf("ready payload: %s", ev[0].Content)
	}
}

func closeCode(t *testing.T, e *editor) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := e.ws.Read(ctx); err != nil {
			return websocket.CloseStatus(err)
		}
	}
}

func token(t *testing.T, c *client, dp string, lastCommit any) string {
	t.Helper()
	return c.ok("POST", dp+"/tokens", J{"LastCommitID": lastCommit})["ValetToken"].(J)["Token"].(string)
}

func commitID(t *testing.T, ev *rts.Event) string {
	t.Helper()
	var p struct{ CommitID, VolumeID, LinkID string }
	if err := json.Unmarshal(ev.Content, &p); err != nil || p.CommitID == "" || p.LinkID == "" {
		t.Fatalf("commit updated payload: %s", ev.Content)
	}
	return p.CommitID
}

func TestDocsCommitsAndRealtime(t *testing.T) {
	c, v, root := setup(t)
	doc := c.createDoc(v, root, 1)
	sheet := c.createDoc(v, root, 2)
	dp := "/docs/volumes/" + v + "/documents/" + doc

	meta := c.ok("GET", dp+"/meta", nil)["Document"].(J)
	if meta["LinkID"] != doc || meta["VolumeID"] != v || len(meta["CommitIDs"].([]any)) != 0 {
		t.Fatalf("meta of a new document: %v", meta)
	}
	c.ok("GET", "/docs/volumes/"+v+"/documents/"+sheet+"/meta", nil)
	if status, _ := c.call("GET", "/docs/volumes/"+v+"/documents/"+root+"/meta", nil); status != 422 {
		t.Fatal("a folder answered as a document")
	}

	// The token is a JWT whose payload carries the caller's permissions.
	vt := c.ok("POST", dp+"/tokens", J{"LastCommitID": nil})["ValetToken"].(J)
	parts := strings.Split(vt["Token"].(string), ".")
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct{ Permissions int }
	if json.Unmarshal(payload, &claims); claims.Permissions != 22 || !strings.HasSuffix(vt["RtsApiUrl"].(string), "/websockets") {
		t.Fatalf("valet token: %v %s", vt, payload)
	}
	emptyToken := vt["Token"].(string)
	if status, res := c.call("POST", dp+"/tokens", J{"LastCommitID": "bogus"}); status != 422 || res["Code"].(float64) != 250000 {
		t.Fatalf("token for a stale commit: %d %v", status, res)
	}

	// Seed the first commit, once.
	du1, _ := newUpdate("alice@example.test")
	seed := (&rts.Commit{Updates: [][]byte{du1}, Version: 1}).Marshal()
	status, body := c.raw("POST", dp+"/seed-initial-commit", seed, nil)
	var seeded J
	json.Unmarshal(body, &seeded)
	c1, _ := seeded["CommitID"].(string)
	if status != 200 || c1 == "" || seeded["LinkID"] != doc {
		t.Fatalf("seed: %d %s", status, body)
	}
	if status, _ := c.raw("POST", dp+"/seed-initial-commit", seed, nil); status != 422 {
		t.Fatal("a document was seeded twice")
	}
	if ids := c.ok("GET", dp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any); len(ids) != 1 || ids[0] != c1 {
		t.Fatalf("commit IDs: %v", ids)
	}
	status, body = c.raw("GET", dp+"/commits/"+c1, nil, nil)
	if got, err := rts.UnmarshalCommit(body); status != 200 || err != nil || len(got.Updates) != 1 || !bytes.Equal(got.Updates[0], du1) {
		t.Fatalf("commit: %d %v", status, err)
	}

	// A token for the old (empty) state is turned away by the relay.
	stale, _, err := dialRTS(t, c.base, emptyToken)
	if err != nil {
		t.Fatal(err)
	}
	if code := closeCode(t, &editor{t, stale}); code != rts.CloseStaleCommitID {
		t.Fatalf("stale connection closed with %d", code)
	}
	if _, resp, err := dialRTS(t, c.base, "not-a-token"); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatal("the relay accepted a bad token")
	}

	// Two editors.
	a := connect(t, c.base, token(t, c, dp, c1))
	a.joined(0)
	b := connect(t, c.base, token(t, c, dp, c1))
	b.joined(0)
	a.expectEvents(rts.EventServerRequestsState)

	du2, id2 := newUpdate("alice@example.test")
	a.send(rts.MarshalClientUpdates([][]byte{du2}))
	if m := a.read(); m.Type != rts.ServerMessageAck || len(m.Acks) != 1 || m.Acks[0] != id2 {
		t.Fatalf("ack: %+v", m)
	}
	if m := b.read(); m.Type != rts.ServerRelayDocumentUpdates || len(m.Updates) != 1 || !bytes.Equal(m.Updates[0], du2) {
		t.Fatalf("relayed update: %+v", m)
	}
	addr := "alice@example.test"
	presence := &rts.Event{Type: rts.EventPresence, Content: randBytes(50), Version: 1, Timestamp: 1, AuthorAddress: &addr}
	a.send(rts.MarshalClientEvents(presence))
	if ev := b.expectEvents(rts.EventPresence); !bytes.Equal(ev[0].Content, presence.Content) || *ev[0].AuthorAddress != addr {
		t.Fatalf("relayed presence: %+v", ev[0])
	}

	// A third editor catches up on the update that is not committed yet.
	third := connect(t, c.base, token(t, c, dp, c1))
	third.joined(1)
	a.expectEvents(rts.EventServerRequestsState)
	b.expectEvents(rts.EventServerRequestsState)

	// Committing tells everyone the new commit.
	a.send(rts.MarshalClientEvents(&rts.Event{Type: rts.EventDebugCommit, Content: []byte("{}"), Version: 1}))
	c2 := commitID(t, a.expectEvents(rts.EventCommitUpdated)[0])
	b.expectEvents(rts.EventCommitUpdated)
	third.expectEvents(rts.EventCommitUpdated)
	status, body = c.raw("GET", dp+"/commits/"+c2, nil, nil)
	if got, err := rts.UnmarshalCommit(body); status != 200 || err != nil || len(got.Updates) != 2 || !bytes.Equal(got.Updates[1], du2) {
		t.Fatalf("commit after relay: %d %v", status, err)
	}

	// Squash: lock, replace the commit, announce it.
	status, body = c.raw("POST", dp+"/lock", nil, J{"FetchCommitID": c2})
	lockID, lockedCommit, exp, data, err := rts.UnmarshalSquashLock(body)
	if status != 200 || err != nil || lockedCommit != c2 || exp == 0 || len(data) == 0 {
		t.Fatalf("lock: %d %s", status, body)
	}
	if status, _ := c.raw("POST", dp+"/lock", nil, J{"FetchCommitID": c2}); status != 422 {
		t.Fatal("a locked document was locked again")
	}
	squashed, _ := newUpdate("alice@example.test")
	sq := &rts.SquashCommit{LockID: "wrong", CommitID: c2, Commit: (&rts.Commit{Updates: [][]byte{squashed}, Version: 1}).Marshal()}
	if status, _ := c.raw("PUT", dp+"/commits/"+c2+"/squash", sq.Marshal(), nil); status != 422 {
		t.Fatal("a squash with the wrong lock was accepted")
	}
	sq.LockID = lockID
	status, body = c.raw("PUT", dp+"/commits/"+c2+"/squash", sq.Marshal(), nil)
	var sqRes J
	json.Unmarshal(body, &sqRes)
	c3, _ := sqRes["CommitID"].(string)
	if status != 200 || c3 == "" {
		t.Fatalf("squash: %d %s", status, body)
	}
	if got := commitID(t, b.expectEvents(rts.EventCommitUpdated)[0]); got != c3 {
		t.Fatalf("announced %s, want %s", got, c3)
	}
	a.expectEvents(rts.EventCommitUpdated)
	third.expectEvents(rts.EventCommitUpdated)
	status, body = c.raw("POST", dp+"/lock", nil, J{})
	lockID, _, _, _, _ = rts.UnmarshalSquashLock(body)
	if status != 200 {
		t.Fatalf("second lock: %d", status)
	}
	if status, _ := c.raw("POST", dp+"/unlock", nil, J{"LockID": lockID}); status != 200 {
		t.Fatal("unlock failed")
	}
	if status, _ := c.raw("POST", dp+"/unlock", nil, J{"LockID": lockID}); status != 422 {
		t.Fatal("unlocked twice")
	}

	// Updates sent before everyone leaves end up in a commit.
	du4, _ := newUpdate("alice@example.test")
	a.send(rts.MarshalClientUpdates([][]byte{du4}))
	a.read() // ack
	for _, e := range []*editor{a, b, third} {
		e.ws.Close(websocket.StatusNormalClosure, "")
	}
	ids := c.ok("GET", dp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any)
	last := ids[len(ids)-1].(string)
	status, body = c.raw("GET", dp+"/commits/"+last, nil, nil)
	if got, err := rts.UnmarshalCommit(body); status != 200 || err != nil || len(got.Updates) != 2 || !bytes.Equal(got.Updates[1], du4) {
		t.Fatalf("commit after leaving: %d %v", status, err)
	}

	// Recent documents, newest first, with their context.
	shareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"]
	recent := c.ok("GET", "/docs/recent", nil)["RecentDocuments"].([]any)
	if len(recent) != 2 || recent[0].(J)["ContextShareID"] != shareID {
		t.Fatalf("recent: %v", recent)
	}
	if anc := recent[0].(J)["AncestorIDs"].([]any); len(anc) != 1 || anc[0] != root {
		t.Fatalf("ancestors: %v", anc)
	}

	// Deleting the document removes its Docs data.
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{doc}})
	if status, _ := c.raw("POST", dp+"/seed-initial-commit", seed, nil); status != 422 {
		t.Fatal("a trashed document accepted a write")
	}
	c.ok("GET", dp+"/meta", nil)
	c.ok("POST", "/drive/v2/volumes/"+v+"/trash/delete_multiple", J{"LinkIDs": []string{doc}})
	if status, _ := c.call("GET", dp+"/meta", nil); status != 422 {
		t.Fatal("a deleted document still answers")
	}
}

// TestDocsComments covers comment threads for an owner, and the public-link
// routes for an anonymous visitor, first as a viewer and then as an editor.
func TestDocsComments(t *testing.T) {
	c, v, root := setup(t)
	folder := c.folder(v, root, "shared")
	doc := c.createDoc(v, folder, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc

	newThread := J{"Mark": "mark-1", "Type": 1, "Comment": J{"Type": 1, "Content": "enc:first", "AuthorEmail": "alice@example.test", "DocumentName": "plain name"}}
	th := c.ok("POST", dp+"/threads", newThread)["CommentThread"].(J)
	tid := th["CommentThreadID"].(string)
	if th["Mark"] != "mark-1" || th["State"].(float64) != 1 || len(th["Comments"].([]any)) != 1 || th["Comments"].([]any)[0].(J)["AuthorEmail"] != "alice@example.test" {
		t.Fatalf("new thread: %v", th)
	}
	bad := J{"Mark": "m", "Type": 1, "Comment": J{"Type": 1, "Content": "x", "AuthorEmail": "mallory@example.test"}}
	if status, _ := c.call("POST", dp+"/threads", bad); status != 422 {
		t.Fatal("a comment was signed with somebody else's address")
	}
	first := th["Comments"].([]any)[0].(J)["CommentID"].(string)
	reply := c.ok("POST", dp+"/threads/"+tid, J{"Type": 1, "Content": "enc:reply", "ParentCommentId": first, "AuthorEmail": "alice@example.test", "DocumentName": nil})["Comment"].(J)
	if reply["ParentCommentID"] != first {
		t.Fatalf("reply: %v", reply)
	}
	rid := reply["CommentID"].(string)
	if ed := c.ok("PUT", dp+"/threads/"+tid+"/comments/"+rid, J{"Content": "enc:edited", "AuthorEmail": "alice@example.test"})["Comment"].(J); ed["Content"] != "enc:edited" {
		t.Fatalf("edit: %v", ed)
	}
	if ids := c.ok("GET", dp+"/threads", nil)["CommentThreads"].([]any); len(ids) != 1 || ids[0] != tid {
		t.Fatalf("threads: %v", ids)
	}
	c.ok("PUT", dp+"/threads/"+tid+"/resolve", nil)
	if got := c.ok("GET", dp+"/threads/"+tid, nil)["CommentThread"].(J); got["State"].(float64) != 2 || len(got["Comments"].([]any)) != 2 {
		t.Fatalf("resolved thread: %v", got)
	}
	c.ok("PUT", dp+"/threads/"+tid+"/unresolve", nil)
	if status, _ := c.call("PUT", dp+"/threads/"+tid+"/suggestion/accept", nil); status != 422 {
		t.Fatal("a comment thread was accepted as a suggestion")
	}
	c.ok("DELETE", dp+"/threads/"+tid+"/comments/"+rid, nil)

	sug := c.ok("POST", dp+"/threads", J{"Mark": "mark-2", "Type": 2, "Comment": J{"Type": 2, "Content": "enc:sug", "AuthorEmail": "alice@example.test"}})["CommentThread"].(J)
	sid := sug["CommentThreadID"].(string)
	for action, state := range map[string]float64{"accept": 4, "reopen": 1, "reject": 5} {
		c.ok("PUT", dp+"/threads/"+sid+"/suggestion/"+action, nil)
		if got := c.ok("GET", dp+"/threads/"+sid, nil)["CommentThread"].(J)["State"].(float64); got != state {
			t.Fatalf("suggestion %s: state %v", action, got)
		}
	}
	c.ok("DELETE", dp+"/threads/"+sid, nil)

	// A public link to the folder, read-only at first.
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := c.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": folder, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)
	const password = "abcdefghijkl"
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte(password), srpmod.Signed, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	url := c.ok("POST", "/drive/shares/"+shareID+"/urls", J{"CreatorEmail": "alice@example.test", "Permissions": 4, "Flags": 2,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password", "ExpirationDuration": 0})["ShareURL"].(J)
	tok, urlID := url["Token"].(string), url["ShareURLID"].(string)

	anon := &client{t: t, base: c.base}
	if status, res := publicLogin(anon, tok, password); status != 200 {
		t.Fatalf("public auth: %v", res)
	}
	pp := "/docs/urls/" + tok + "/documents/" + doc
	anon.ok("GET", pp+"/meta", nil)
	if status, _ := anon.call("GET", "/docs/urls/"+tok+"/documents/"+c.createDoc(v, root, 1)+"/meta", nil); status != 422 {
		t.Fatal("the link opened a document outside it")
	}
	if status, _ := anon.call("GET", dp+"/meta", nil); status != 401 {
		t.Fatal("a public session used a signed-in route")
	}
	if status, _ := anon.call("POST", pp+"/threads", newThread); status != 422 {
		t.Fatal("a viewer commented")
	}
	viewerToken := anon.ok("POST", pp+"/tokens", J{"LastCommitID": nil})["ValetToken"].(J)["Token"].(string)
	viewer := connect(t, c.base, viewerToken)
	viewer.joined(0)
	du, _ := newUpdate("")
	viewer.send(rts.MarshalClientUpdates([][]byte{du}))
	if code := closeCode(t, viewer); code != rts.CloseReadOnlyRequired {
		t.Fatalf("a viewer's update closed with %d", code)
	}

	// As an editor the visitor comments anonymously and edits only their own comments.
	c.ok("PUT", "/drive/shares/"+shareID+"/urls/"+urlID, J{"Permissions": 6})
	pt := anon.ok("POST", pp+"/threads", J{"Mark": "m3", "Type": 1, "Comment": J{"Type": 1, "Content": "enc:anon", "AuthorEmail": "alice@example.test"}})["CommentThread"].(J)
	ptid := pt["CommentThreadID"].(string)
	if pt["Comments"].([]any)[0].(J)["AuthorEmail"] != nil {
		t.Fatalf("an anonymous comment kept a claimed address: %v", pt)
	}
	pc := anon.ok("POST", pp+"/threads/"+ptid, J{"Type": 1, "Content": "enc:anon2", "ParentCommentId": nil})["Comment"].(J)["CommentID"].(string)
	anon.ok("PUT", pp+"/threads/"+ptid+"/comments/"+pc, J{"Content": "enc:anon3"})
	ownerComment := c.ok("POST", dp+"/threads/"+ptid, J{"Type": 1, "Content": "enc:owner", "AuthorEmail": "alice@example.test"})["Comment"].(J)["CommentID"].(string)
	if status, _ := anon.call("PUT", pp+"/threads/"+ptid+"/comments/"+ownerComment, J{"Content": "enc:hijack"}); status != 422 {
		t.Fatal("a visitor edited the owner's comment")
	}
	if ids := anon.ok("GET", pp+"/threads", nil)["CommentThreads"].([]any); len(ids) != 2 {
		t.Fatalf("public threads: %v", ids)
	}
	anon.ok("GET", pp+"/threads/"+ptid, nil)
	anon.ok("PUT", pp+"/threads/"+ptid+"/resolve", nil)
	anon.ok("PUT", pp+"/threads/"+ptid+"/unresolve", nil)
	anon.ok("DELETE", pp+"/threads/"+ptid+"/comments/"+pc, nil)
	ps := anon.ok("POST", pp+"/threads", J{"Mark": "m4", "Type": 2, "Comment": J{"Type": 2, "Content": "enc:s"}})["CommentThread"].(J)["CommentThreadID"].(string)
	anon.ok("PUT", pp+"/threads/"+ps+"/suggestion/reject", nil)
	anon.ok("DELETE", pp+"/threads/"+ps, nil)
	if status, _ := anon.call("DELETE", pp+"/threads/"+tid, nil); status != 422 {
		t.Fatal("a visitor deleted a thread they did not start")
	}

	// The editor link can edit through the relay, and read the commit.
	editorToken := anon.ok("POST", pp+"/tokens", J{"LastCommitID": nil})["ValetToken"].(J)["Token"].(string)
	ed := connect(t, c.base, editorToken)
	ed.joined(0)
	du, id := newUpdate("")
	ed.send(rts.MarshalClientUpdates([][]byte{du}))
	if m := ed.read(); m.Type != rts.ServerMessageAck || m.Acks[0] != id {
		t.Fatalf("public editor ack: %+v", m)
	}
	ed.ws.Close(websocket.StatusNormalClosure, "")
	ids := anon.ok("GET", pp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any)
	if len(ids) != 1 {
		t.Fatalf("public commit ids: %v", ids)
	}
	if status, _ := anon.raw("GET", pp+"/commits/"+ids[0].(string), nil, nil); status != 200 {
		t.Fatal("public commit fetch failed")
	}
	if status, _ := anon.raw("POST", dp+"/lock", nil, J{}); status != 401 {
		t.Fatal("a public session locked a document")
	}
}

// TestDocsCopy: "Make a copy" of a document, or of a folder holding one, in
// Drive gives a document with the same content: the original's newest
// commit and the updates still waiting to be committed.
func TestDocsCopy(t *testing.T) {
	c, v, root := setup(t)
	folder := c.folder(v, root, "folder")
	doc := c.createDoc(v, folder, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc
	du1, _ := newUpdate("alice@example.test")
	status, body := c.raw("POST", dp+"/seed-initial-commit", (&rts.Commit{Updates: [][]byte{du1}, Version: 1}).Marshal(), nil)
	var seeded J
	json.Unmarshal(body, &seeded)
	if status != 200 {
		t.Fatalf("seed: %d %s", status, body)
	}
	// An edit not committed yet: its editor is still connected.
	ed := connect(t, c.base, token(t, c, dp, seeded["CommitID"]))
	ed.joined(0)
	du2, id2 := newUpdate("alice@example.test")
	ed.send(rts.MarshalClientUpdates([][]byte{du2}))
	if m := ed.read(); m.Type != rts.ServerMessageAck || m.Acks[0] != id2 {
		t.Fatalf("ack: %+v", m)
	}

	copyReq := func(name string) J {
		return J{"TargetVolumeID": v, "TargetParentLinkID": root, "Name": "enc:" + name, "Hash": "hash:" + name,
			"NodePassphrase": "p2", "NameSignatureEmail": "alice@example.test"}
	}
	check := func(linkID string) {
		t.Helper()
		cp := "/docs/volumes/" + v + "/documents/" + linkID
		ids := c.ok("GET", cp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any)
		if len(ids) != 1 {
			t.Fatalf("commits of the copy: %v", ids)
		}
		status, body := c.raw("GET", cp+"/commits/"+ids[0].(string), nil, nil)
		got, err := rts.UnmarshalCommit(body)
		if status != 200 || err != nil || len(got.Updates) != 2 || !bytes.Equal(got.Updates[0], du1) || !bytes.Equal(got.Updates[1], du2) {
			t.Fatalf("content of the copy: %d %v", status, err)
		}
	}
	check(c.ok("POST", "/drive/volumes/"+v+"/links/"+doc+"/copy", copyReq("doc copy"))["LinkID"].(string))

	folderCopy := c.ok("POST", "/drive/volumes/"+v+"/links/"+folder+"/copy", copyReq("folder copy"))["LinkID"].(string)
	kids := c.children(v, folderCopy)
	if len(kids) != 1 {
		t.Fatalf("children of the folder copy: %v", kids)
	}
	check(kids[0].(string))

	// The copies are documents of their own: the original keeps its content.
	ed.ws.Close(websocket.StatusNormalClosure, "")
	ids := c.ok("GET", dp+"/meta", nil)["Document"].(J)["CommitIDs"].([]any)
	status, body = c.raw("GET", dp+"/commits/"+ids[len(ids)-1].(string), nil, nil)
	if got, err := rts.UnmarshalCommit(body); status != 200 || err != nil || len(got.Updates) != 2 {
		t.Fatalf("original after the copies: %d %v", status, err)
	}
}
