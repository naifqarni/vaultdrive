package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Concurrent edits of the same items, as two tabs, two devices or an owner
// and an editor of a shared folder make them. Whatever the interleaving, the
// server must answer every request with a success or a 4xx the clients know
// (2500 for a taken name with Details.ConflictLinkID, docs/server-behavior.md
// 2.2), never a 5xx, and never lose or duplicate an item. Run with -race.

type answer struct {
	status int
	body   J
	err    error
}

// rawCall is c.call for goroutines: it reports transport errors instead of
// failing the test from another goroutine.
func (c *client) rawCall(method, path string, body any) answer {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, c.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-pm-uid", c.uid)
	req.Header.Set("Authorization", "Bearer "+c.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return answer{err: err}
	}
	defer resp.Body.Close()
	out := J{}
	json.NewDecoder(resp.Body).Decode(&out)
	return answer{status: resp.StatusCode, body: out}
}

// race runs n requests at once, built by mk, and returns their answers.
func race(c *client, n int, mk func(i int) (method, path string, body any)) []answer {
	out := make([]answer, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		m, p, b := mk(i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out[i] = c.rawCall(m, p, b)
		}()
	}
	close(start)
	wg.Wait()
	return out
}

// split checks that no answer is a transport error or a 5xx, and returns the
// indexes of the successes and the failures.
func split(t *testing.T, label string, answers []answer) (won, lost []int) {
	t.Helper()
	for i, a := range answers {
		if a.err != nil {
			t.Fatalf("%s %d: %v", label, i, a.err)
		}
		if a.status >= 500 {
			t.Fatalf("%s %d: server error %d %v", label, i, a.status, a.body)
		}
		if a.status == 200 {
			won = append(won, i)
		} else {
			lost = append(lost, i)
		}
	}
	return won, lost
}

func folderBody(parent, name string) J {
	return J{"ParentLinkID": parent, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "Name": "enc:" + name, "Hash": "hash:" + name}
}

func TestConcurrentSameNameCreate(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	const n = 12

	answers := race(c, n, func(int) (string, string, any) { return "POST", vp + "/folders", folderBody(root, "same") })
	won, lost := split(t, "folder create", answers)
	if len(won) != 1 {
		t.Fatalf("same-name folder creates: %d succeeded, want 1: %v", len(won), answers)
	}
	winner := answers[won[0]].body["Folder"].(J)["ID"].(string)
	for _, i := range lost {
		expectAPIError(t, "losing folder create", answers[i].status, answers[i].body, 422, 2500)
		if id := answers[i].body["Details"].(J)["ConflictLinkID"]; id != winner {
			t.Fatalf("losing create names %v, want the winner %s", id, winner)
		}
	}

	// Files: the drafts of an upload race the same way.
	answers = race(c, n, func(i int) (string, string, any) {
		return "POST", vp + "/files", draftFileBody(root, "same.bin", randBytes(96), fmt.Sprintf("client-%d", i))
	})
	won, lost = split(t, "file create", answers)
	if len(won) != 1 {
		t.Fatalf("same-name file creates: %d succeeded, want 1", len(won))
	}
	file := answers[won[0]].body["File"].(J)
	for _, i := range lost {
		expectAPIError(t, "losing file create", answers[i].status, answers[i].body, 422, 2500)
		d := answers[i].body["Details"].(J)
		if d["ConflictLinkID"] != file["ID"] || d["ConflictDraftRevisionID"] != file["RevisionID"] || d["ConflictDraftClientUID"] != fmt.Sprintf("client-%d", won[0]) {
			t.Fatalf("losing file create details %v, want the winner's draft %v", d, file)
		}
	}
	// A folder and a file of the same name cannot both win either.
	answers = race(c, 2, func(i int) (string, string, any) {
		if i == 0 {
			return "POST", vp + "/folders", folderBody(root, "mixed")
		}
		return "POST", vp + "/files", draftFileBody(root, "mixed", randBytes(96), "mixed-client")
	})
	if won, _ := split(t, "mixed create", answers); len(won) != 1 {
		t.Fatalf("folder and file of one name: %d succeeded, want 1", len(won))
	}
	if kids := c.children(v, root); len(kids) != 2 { // "same" and "mixed" (a draft file is not listed)
		if len(kids) != 1 {
			t.Fatalf("children: %d", len(kids))
		}
	}
}

func TestConcurrentRenames(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	id := uploadFile(t, c, v, root, "doc.txt", randBytes(100))
	const n = 10

	// Every tab renames the same file from the name it saw: one wins, the
	// others hold a stale OriginalHash.
	answers := race(c, n, func(i int) (string, string, any) {
		return "PUT", vp + "/links/" + id + "/rename", J{"Name": fmt.Sprintf("enc:r%d", i), "Hash": fmt.Sprintf("hash:r%d", i),
			"OriginalHash": "hash:doc.txt", "NameSignatureEmail": "alice@example.test"}
	})
	won, lost := split(t, "rename", answers)
	if len(won) != 1 {
		t.Fatalf("renames of one file from one name: %d succeeded, want 1", len(won))
	}
	for _, i := range lost {
		if answers[i].status != 422 {
			t.Fatalf("losing rename: %d %v", answers[i].status, answers[i].body)
		}
	}
	l := c.links(v, id)[0].(J)["Link"].(J)
	if l["NameHash"] != fmt.Sprintf("hash:r%d", won[0]) {
		t.Fatalf("name after the race: %v, want the winner's r%d", l["NameHash"], won[0])
	}

	// Different files renamed to one name at once: one gets it, the others 2500.
	ids := make([]string, n)
	for i := range ids {
		ids[i] = uploadFile(t, c, v, root, fmt.Sprintf("f%d", i), randBytes(10))
	}
	answers = race(c, n, func(i int) (string, string, any) {
		return "PUT", vp + "/links/" + ids[i] + "/rename", J{"Name": "enc:target", "Hash": "hash:target",
			"OriginalHash": fmt.Sprintf("hash:f%d", i), "NameSignatureEmail": "alice@example.test"}
	})
	won, lost = split(t, "rename to one name", answers)
	if len(won) != 1 {
		t.Fatalf("renames to one name: %d succeeded, want 1", len(won))
	}
	for _, i := range lost {
		expectAPIError(t, "losing rename", answers[i].status, answers[i].body, 422, 2500)
		if answers[i].body["Details"].(J)["ConflictLinkID"] != ids[won[0]] {
			t.Fatalf("losing rename names %v", answers[i].body["Details"])
		}
	}
}

func TestConcurrentMovesAndTrash(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a, b := c.folder(v, root, "a"), c.folder(v, root, "b")
	move := func(id, to, name string) (string, string, any) {
		return "PUT", vp + "/links/" + id + "/move", J{"ParentLinkID": to, "NodePassphrase": "p2", "Name": "enc:" + name,
			"Hash": "hash:" + name, "OriginalHash": "hash:" + name, "NameSignatureEmail": "alice@example.test"}
	}

	// a into b and b into a at once: at most one, or the tree has a cycle.
	for range 5 {
		answers := race(c, 2, func(i int) (string, string, any) {
			if i == 0 {
				return move(a, b, "a")
			}
			return move(b, a, "b")
		})
		won, _ := split(t, "crossed moves", answers)
		if len(won) != 1 {
			t.Fatalf("crossed folder moves: %d succeeded, want 1: %v", len(won), answers)
		}
		// Put them back side by side.
		if won[0] == 0 {
			c.ok(move(a, root, "a"))
		} else {
			c.ok(move(b, root, "b"))
		}
	}

	// Two files of one name moved into one folder at once.
	dst := c.folder(v, root, "dst")
	x1 := uploadFile(t, c, v, a, "x", randBytes(10))
	x2 := uploadFile(t, c, v, b, "x", randBytes(10))
	answers := race(c, 2, func(i int) (string, string, any) { return move([]string{x1, x2}[i], dst, "x") })
	won, lost := split(t, "moves to one name", answers)
	if len(won) != 1 {
		t.Fatalf("moves to one name: %d succeeded", len(won))
	}
	expectAPIError(t, "losing move", answers[lost[0]].status, answers[lost[0]].body, 422, 2500)

	// Trash, rename and move of one file at once: no 5xx, and it ends up
	// in exactly one place.
	for k := range 5 {
		name := fmt.Sprintf("t%d", k)
		f := uploadFile(t, c, v, root, name, randBytes(10))
		answers := race(c, 3, func(i int) (string, string, any) {
			switch i {
			case 0:
				return "POST", vp + "/trash_multiple", J{"LinkIDs": []string{f}}
			case 1:
				return "PUT", vp + "/links/" + f + "/rename", J{"Name": "enc:" + name + "-r", "Hash": "hash:" + name + "-r",
					"OriginalHash": "hash:" + name, "NameSignatureEmail": "alice@example.test"}
			}
			return move(f, dst, name)
		})
		split(t, "trash/rename/move", answers)
		if code(answers[0].body) != 1001 || answers[0].body["Responses"].([]any)[0].(J)["Response"].(J)["Code"].(float64) != 1000 {
			t.Fatalf("trash during rename and move: %v", answers[0].body)
		}
		l := c.links(v, f)[0].(J)["Link"].(J)
		if l["State"].(float64) != 2 {
			t.Fatalf("state after trash: %v", l)
		}
	}
}

func TestConcurrentDraftRevisionsAndCommits(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	id := uploadFile(t, c, v, root, "doc.bin", randBytes(100))
	active := c.ok("GET", vp+"/files/"+id+"/revisions", nil)["Revisions"].([]any)[0].(J)["ID"].(string)

	// Two tabs start a new version at once: one draft, the other 2500 naming it.
	const n = 8
	answers := race(c, n, func(i int) (string, string, any) {
		return "POST", vp + "/files/" + id + "/revisions", J{"CurrentRevisionID": active, "ClientUID": fmt.Sprintf("tab-%d", i)}
	})
	won, lost := split(t, "new revision", answers)
	if len(won) != 1 {
		t.Fatalf("concurrent new revisions: %d succeeded, want 1", len(won))
	}
	draft := answers[won[0]].body["Revision"].(J)["ID"].(string)
	for _, i := range lost {
		expectAPIError(t, "losing revision", answers[i].status, answers[i].body, 422, 2500)
		if d := answers[i].body["Details"].(J); d["ConflictDraftRevisionID"] != draft || d["ConflictDraftClientUID"] != fmt.Sprintf("tab-%d", won[0]) {
			t.Fatalf("losing revision details %v", d)
		}
	}

	// The draft is committed by two retries at once: one commits, the other
	// gets 2511 (a commit retry is then treated as done, rule 2.9).
	verCode := decodeB64(t, c.ok("GET", vp+"/links/"+id+"/revisions/"+draft+"/verification", nil)["VerificationCode"].(string))
	data := randBytes(300)
	c.uploadRevisionBlocks(v, id, draft, verCode, [][]byte{data})
	answers = race(c, 4, func(int) (string, string, any) {
		return "PUT", vp + "/files/" + id + "/revisions/" + draft, J{"ManifestSignature": "m", "SignatureAddress": "alice@example.test"}
	})
	won, lost = split(t, "commit", answers)
	if len(won) != 1 {
		t.Fatalf("concurrent commits: %d succeeded, want 1", len(won))
	}
	for _, i := range lost {
		expectAPIError(t, "repeated commit", answers[i].status, answers[i].body, 422, 2511)
	}
	revs := c.ok("GET", vp+"/files/"+id+"/revisions", nil)["Revisions"].([]any)
	actives := 0
	for _, r := range revs {
		if r.(J)["State"].(float64) == 1 {
			actives++
		}
	}
	if len(revs) != 2 || actives != 1 {
		t.Fatalf("revisions after the race: %v", revs)
	}
}

// A block that arrived must survive a second upload of it that fails, such
// as a retry whose bytes were corrupted or that raced the first one: the
// failed attempt used to delete the stored block and mark it missing, so the
// commit then failed ("Some blocks were not uploaded") although the client
// had been told the block was stored.
func TestFailedBlockReuploadKeepsStoredBlock(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	linkID, revID, verCode := c.createDraftFile(v, root, "keep.bin", "client-1")
	data := randBytes(5000)
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(verCode, data)}}}, "ThumbnailList": []J{}})
	item := up["UploadLinks"].([]any)[0].(J)
	url, tok := item["BareURL"].(string), item["Token"].(string)
	if status, body := c.storage("POST", url, tok, data); status != 200 {
		t.Fatalf("upload: %d %s", status, body)
	}
	bad := append([]byte{}, data...)
	bad[0] ^= 0xff
	if status, body := c.storage("POST", url, tok, bad); status != 422 || !bytes.Contains(body, []byte("200501")) {
		t.Fatalf("corrupted re-upload: %d %s", status, body)
	}
	// The block is still there: the file commits with the good bytes.
	c.commitRevision(v, linkID, revID)
	checkBlock := func(linkID, revID string) {
		t.Helper()
		b := c.ok("GET", vp+"/files/"+linkID+"/revisions/"+revID, nil)["Revision"].(J)["Blocks"].([]any)[0].(J)
		if b["Hash"] != sha256Base64(data) {
			t.Fatalf("block hash after failed re-uploads: %v", b)
		}
		status, got := c.storage("GET", b["BareURL"].(string), b["Token"].(string), nil)
		if status != 200 || !bytes.Equal(got, data) {
			t.Fatalf("block content after failed re-uploads: %d, %d bytes", status, len(got))
		}
	}
	checkBlock(linkID, revID)
	// After the commit the block can no longer be rewritten.
	if status, _ := c.storage("POST", url, tok, data); status != 422 {
		t.Fatalf("upload to a committed revision: %d", status)
	}

	// Many attempts at once, good and bad, after the block arrived: the
	// good bytes stay.
	linkID, revID, verCode = c.createDraftFile(v, root, "keep2.bin", "client-1")
	data = randBytes(5000)
	bad = append([]byte{}, data...)
	bad[0] ^= 0xff
	up = c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(verCode, data)}}}, "ThumbnailList": []J{}})
	item = up["UploadLinks"].([]any)[0].(J)
	url, tok = item["BareURL"].(string), item["Token"].(string)
	if status, body := c.storage("POST", url, tok, data); status != 200 {
		t.Fatalf("upload: %d %s", status, body)
	}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				uploadBlockConcurrent(url, tok, bad)
			} else {
				uploadBlockConcurrent(url, tok, data)
			}
		}()
	}
	wg.Wait()
	c.commitRevision(v, linkID, revID)
	checkBlock(linkID, revID)
}

// Moving the folder an upload goes into, or trashing it, while blocks are
// still arriving: the upload finishes, into the folder wherever it now is.
func TestUploadWhileFolderMovedOrTrashed(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	src, dst := c.folder(v, root, "src"), c.folder(v, root, "dst")
	linkID, revID, verCode := c.createDraftFile(v, src, "big.bin", "client-1")
	blocks := [][]byte{randBytes(4000), randBytes(4000), randBytes(4000)}
	c.ok("PUT", vp+"/links/"+src+"/move", J{"ParentLinkID": dst, "NodePassphrase": "p2", "Name": "enc:src", "Hash": "hash:src",
		"OriginalHash": "hash:src", "NameSignatureEmail": "alice@example.test"})
	c.uploadRevisionBlocks(v, linkID, revID, verCode, blocks)
	c.commitRevision(v, linkID, revID)
	if kids := c.children(v, src); len(kids) != 1 || kids[0] != linkID {
		t.Fatalf("moved folder children: %v", kids)
	}

	// Trashed meanwhile: the commit still lands, inside the trashed folder,
	// and comes back with it.
	linkID, revID, verCode = c.createDraftFile(v, src, "late.bin", "client-1")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{src}})
	c.uploadRevisionBlocks(v, linkID, revID, verCode, blocks[:1])
	c.commitRevision(v, linkID, revID)
	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{src}})
	if kids := c.children(v, src); len(kids) != 2 {
		t.Fatalf("restored folder children: %v", kids)
	}

	// Deleted for good meanwhile: the upload ends with 2501 / 404, not 5xx.
	linkID, revID, verCode = c.createDraftFile(v, src, "gone.bin", "client-1")
	up := c.ok("POST", "/drive/blocks", J{"VolumeID": v, "LinkID": linkID, "RevisionID": revID,
		"BlockList": []J{{"Index": 1, "EncSignature": "sig", "Verifier": J{"Token": xor32(verCode, blocks[0])}}}, "ThumbnailList": []J{}})
	item := up["UploadLinks"].([]any)[0].(J)
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{src}})
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{src}})
	if status, body := c.storage("POST", item["BareURL"].(string), item["Token"].(string), blocks[0]); status != 404 {
		t.Fatalf("block of a deleted file: %d %s", status, body)
	}
	status, res := c.call("PUT", vp+"/files/"+linkID+"/revisions/"+revID, J{"ManifestSignature": "m"})
	expectAPIError(t, "commit of a deleted file", status, res, 422, 2501)
}

// Many uploads into one folder at once: every file arrives, once.
func TestManyParallelUploads(t *testing.T) {
	c, v, root := setup(t)
	dir := c.folder(v, root, "many")
	const n = 50
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 10)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ids[i], errs[i] = uploadSmallFileConcurrent(c.base, c.uid, c.tok, v, dir, fmt.Sprintf("f%02d", i))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
	}
	kids := c.children(v, dir)
	seen := map[any]bool{}
	for _, k := range kids {
		seen[k] = true
	}
	if len(kids) != n || len(seen) != n {
		t.Fatalf("children: %d listed, %d distinct, want %d", len(kids), len(seen), n)
	}
}

// uploadFile uploads a one-block file through the draft, blocks and commit
// calls and returns its link ID.
func uploadFile(t *testing.T, c *client, v, parent, name string, data []byte) string {
	t.Helper()
	linkID, revID, verCode := c.createDraftFile(v, parent, name, "")
	c.uploadRevisionBlocks(v, linkID, revID, verCode, [][]byte{data})
	c.commitRevision(v, linkID, revID)
	return linkID
}

func decodeB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An owner and an editor of a shared folder take one name at once, the
// editor through the share-scoped move route (drive/shares/{shareID}/...)
// that older clients use and the owner through the volume routes. On
// Postgres transactions of different users run in parallel unless they lock
// the same volume, so the share-scoped routes must lock it too.
func TestOwnerAndEditorTakeOneName(t *testing.T) {
	alice, bob, _, _, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	team := alice.folder(v, root, "team")
	shareID := alice.newShare(v, team)
	bob.ok("POST", "/drive/v2/shares/invitations/"+alice.invite(shareID, "bob@example.test", 6)+"/accept", J{"SessionKeySignature": "sks"})
	vp := "/drive/v2/volumes/" + v
	sub := alice.folder(v, team, "sub")

	for k := range 15 {
		x, y := fmt.Sprintf("x%d", k), fmt.Sprintf("y%d", k)
		fx := uploadFile(t, alice, v, team, x, randBytes(10))
		fy := uploadFile(t, alice, v, sub, y, randBytes(10))
		target := fmt.Sprintf("target%d", k)
		answers := make([]answer, 3)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range answers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				switch i {
				case 0: // the owner renames x to the target name
					answers[i] = alice.rawCall("PUT", vp+"/links/"+fx+"/rename", J{"Name": "enc:" + target, "Hash": "hash:" + target,
						"OriginalHash": "hash:" + x, "NameSignatureEmail": "alice@example.test"})
				case 1: // the editor moves y up under the target name (share route)
					answers[i] = bob.rawCall("PUT", "/drive/shares/"+shareID+"/links/"+fy+"/move", J{"ParentLinkID": team,
						"NodePassphrase": "p2", "Name": "enc:" + target, "Hash": "hash:" + target, "NameSignatureEmail": "bob@example.test"})
				default: // and makes a folder of that name (volume route)
					answers[i] = bob.rawCall("POST", vp+"/folders", folderBody(team, target))
				}
			}()
		}
		close(start)
		wg.Wait()
		won, lost := split(t, "owner and editor", answers)
		if len(won) != 1 {
			t.Fatalf("round %d: %d of rename, share-route move and create took one name: %v", k, len(won), answers)
		}
		for _, i := range lost {
			expectAPIError(t, "losing request", answers[i].status, answers[i].body, 422, 2500)
		}
	}
}

// A user without an organization gets their own one on first use. Requests
// racing to create it must all succeed and leave one organization.
func TestConcurrentOwnOrganization(t *testing.T) {
	c, st := newAliceWith(t, server.Config{Plan: "visionary2022", PlanMaxMembers: 6, OrgMaxSpace: 3 << 40})
	q := st.SystemQ("test")
	var uid string
	if err := q.QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(`DELETE FROM org_members WHERE user_id=?`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(`DELETE FROM organizations o WHERE NOT EXISTS (SELECT 1 FROM org_members m WHERE m.org_id=o.id)`); err != nil {
		t.Fatal(err)
	}
	won, _ := split(t, "organizations", race(c, 8, func(int) (string, string, any) { return "GET", "/core/v4/organizations", nil }))
	if len(won) != 8 {
		t.Fatalf("%d of 8 requests succeeded", len(won))
	}
	var members, orgs int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=?`, uid).Scan(&members); err != nil || members != 1 {
		t.Fatalf("%d memberships: %v", members, err)
	}
	if err := q.QueryRow(`SELECT COUNT(*) FROM organizations o WHERE NOT EXISTS (SELECT 1 FROM org_members m WHERE m.org_id=o.id)`).Scan(&orgs); err != nil || orgs != 0 {
		t.Fatalf("%d organizations left without members: %v", orgs, err)
	}
}
