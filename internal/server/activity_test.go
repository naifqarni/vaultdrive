package server_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// feedActions lists the actions of a feed page, newest first.
func feedActions(res J) []string {
	var out []string
	for _, a := range res["Activities"].([]any) {
		out = append(out, a.(J)["Action"].(string))
	}
	return out
}

func sameList(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

// The activity feed (activity.go): the owner sees everything that happened
// in their volume, a member what happened inside what was shared with them,
// newest first, a page at a time, with Nextcloud's filters and settings.
func TestActivityFeed(t *testing.T) {
	alice, bob := twoUsers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	vp := "/drive/v2/volumes/" + v

	private := alice.folder(v, root, "private")
	shared := alice.folder(v, root, "shared")
	file, _, _ := alice.smallFile(v, shared, "notes.txt")
	alice.ok("PUT", vp+"/links/"+file+"/rename", J{"Name": "enc:n2", "Hash": "hash:n2", "OriginalHash": "hash:notes.txt"})
	sub := alice.folder(v, shared, "sub")
	alice.ok("PUT", vp+"/links/"+file+"/move", J{"ParentLinkID": sub, "NodePassphrase": "p2", "Name": "enc:n3", "Hash": "hash:n3", "OriginalHash": "hash:n2"})
	ids := J{"LinkIDs": []string{private}}
	alice.ok("POST", vp+"/trash_multiple", ids)
	alice.ok("PUT", vp+"/trash/restore_multiple", ids)

	shareID := alice.newShare(v, shared)
	inv := alice.invite(shareID, "bob@example.test", 6)

	// The invitee sees the invitation before they can open anything.
	got := bob.ok("GET", "/drive/v2/activity", nil)
	if acts := feedActions(got); !sameList(acts, []string{"share.invite"}) {
		t.Fatalf("invitee's feed: %v", got)
	}
	first := got["Activities"].([]any)[0].(J)
	if first["IsTarget"] != true || first["Detail"] != "bob@example.test" || first["LinkID"] != shared ||
		first["Actor"].(J)["Email"] != "alice@example.test" || first["Type"] != "shared" {
		t.Fatalf("invitation entry: %v", first)
	}
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	bob.smallFile(v, sub, "from-bob.txt")

	want := []string{"file.upload", "share.join", "share.invite", "restore", "trash", "move", "folder.create", "rename",
		"file.upload", "folder.create", "folder.create"}
	all := alice.ok("GET", "/drive/v2/activity", nil)
	if acts := feedActions(all); !sameList(acts, want) || all["More"] != false {
		t.Fatalf("owner's feed: %v", all)
	}
	move := all["Activities"].([]any)[5].(J)
	if move["VolumeType"].(float64) != 1 || move["LinkID"] != file || move["ParentLinkID"] != sub || move["FromParentLinkID"] != shared || move["IsSelf"] != true || move["VolumeID"] != v {
		t.Fatalf("move entry: %v", move)
	}

	// The member sees only what happened inside the shared folder.
	if acts := feedActions(bob.ok("GET", "/drive/v2/activity", nil)); !sameList(acts,
		[]string{"file.upload", "share.join", "share.invite", "move", "folder.create", "rename", "file.upload", "folder.create"}) {
		t.Fatalf("member's feed: %v", acts)
	}

	// Filters: by you, by others, one type; one item's history.
	if acts := feedActions(alice.ok("GET", "/drive/v2/activity?Filter=others", nil)); !sameList(acts, []string{"file.upload", "share.join"}) {
		t.Fatalf("by others: %v", acts)
	}
	if acts := feedActions(alice.ok("GET", "/drive/v2/activity?Filter=self", nil)); len(acts) != len(want)-2 {
		t.Fatalf("by you: %v", acts)
	}
	if acts := feedActions(alice.ok("GET", "/drive/v2/activity?Filter=shared", nil)); !sameList(acts, []string{"share.join", "share.invite"}) {
		t.Fatalf("sharing: %v", acts)
	}
	if acts := feedActions(alice.ok("GET", "/drive/v2/activity?LinkID="+file, nil)); !sameList(acts, []string{"move", "rename", "file.upload"}) {
		t.Fatalf("one item: %v", acts)
	}
	if status, res := alice.call("GET", "/drive/v2/activity?Filter=bogus", nil); status != 400 && status != 422 {
		t.Fatalf("bad filter: %d %v", status, res)
	}
	if status, _ := bob.call("GET", "/drive/v2/activity?VolumeID=nope", nil); status == 200 {
		t.Fatal("a volume the caller can't reach was read")
	}

	// Paging.
	var paged []string
	anchor := ""
	for range 10 {
		page := alice.ok("GET", "/drive/v2/activity?PageSize=4"+anchor, nil)
		paged = append(paged, feedActions(page)...)
		if page["More"] != true {
			break
		}
		anchor = "&AnchorID=" + page["AnchorID"].(string)
	}
	if !sameList(paged, want) {
		t.Fatalf("paged: %v", paged)
	}

	// Settings: Nextcloud's defaults, then own actions and a type hidden.
	st := alice.ok("GET", "/drive/v2/activity/settings", nil)["Settings"].(J)
	if st["Self"] != true || st["EmailBatch"].(float64) != 0 || len(st["Types"].([]any)) != 3 || st["EmailAvailable"] != false {
		t.Fatalf("default settings: %v", st)
	}
	st = alice.ok("PUT", "/drive/v2/activity/settings", J{"Self": false, "Types": []J{{"Type": "shared", "Stream": false, "Email": false}}})["Settings"].(J)
	if st["Self"] != false || st["Types"].([]any)[1].(J)["Stream"] != false || st["Types"].([]any)[0].(J)["Stream"] != true {
		t.Fatalf("saved settings: %v", st)
	}
	if acts := feedActions(alice.ok("GET", "/drive/v2/activity", nil)); !sameList(acts, []string{"file.upload"}) {
		t.Fatalf("feed without own actions and sharing: %v", acts)
	}
	if status, _ := alice.call("PUT", "/drive/v2/activity/settings", J{"EmailBatch": 9}); status == 200 {
		t.Fatal("bad batch accepted")
	}
	if status, _ := alice.call("PUT", "/drive/v2/activity/settings", J{"Types": []J{{"Type": "nope"}}}); status == 200 {
		t.Fatal("unknown type accepted")
	}

	// Removing the member: they are told, and see nothing more from inside.
	members := alice.ok("GET", "/drive/v2/shares/"+shareID+"/members", nil)["Members"].([]any)
	alice.ok("DELETE", "/drive/v2/shares/"+shareID+"/members/"+members[0].(J)["MemberID"].(string), nil)
	alice.folder(v, shared, "after")
	if acts := feedActions(bob.ok("GET", "/drive/v2/activity", nil)); !sameList(acts, []string{"share.remove_member", "share.invite"}) {
		t.Fatalf("removed member's feed: %v", acts)
	}
}

// The other recorded actions: delete, empty trash, copy, revision restore and
// public links.
func TestActivityRecordsEveryAction(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	a := c.folder(v, root, "a")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{a}})
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{a}})
	b := c.folder(v, root, "b")
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{b}})
	c.ok("DELETE", "/drive/volumes/"+v+"/trash", nil)
	shareID := c.newShare(v, c.folder(v, root, "pub"))
	_, urlID := c.publicURL(shareID, "pw", 0)
	c.ok("DELETE", "/drive/shares/"+shareID+"/urls/"+urlID, nil)
	acts := feedActions(c.ok("GET", "/drive/v2/activity", nil))
	if !sameList(acts[:4], []string{"public_link.delete", "public_link.create", "folder.create", "delete"}) {
		t.Fatalf("feed: %v", acts)
	}
	types := map[string]bool{}
	for _, e := range c.ok("GET", "/drive/v2/activity?Filter=public_links", nil)["Activities"].([]any) {
		types[e.(J)["Type"].(string)] = true
	}
	if len(types) != 1 || !types["public_links"] {
		t.Fatalf("public link types: %v", types)
	}
}

// Activity emails (activity_mail.go): batched as the user chose, naming who
// did what but never an item, with a link to the Activity page.
func TestActivityEmails(t *testing.T) {
	mails := make(fakeMailer, 8)
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	alice, st, srv := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault", Domain: "example.test",
		PublicURL: "https://drive.vault.test", Now: clock})
	carol := &client{t: t, base: alice.base}
	for _, u := range []string{"alice@example.test", "carol@mail.test"} {
		name := strings.Split(u, "@")[0]
		if _, err := account.Create(st, account.Params{Name: name, Email: u, Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	for c, name := range map[*client]string{alice: "alice", carol: "carol"} {
		if status, res := c.login(name, "password "+name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	v, root := alice.bootstrap()
	carol.bootstrap()
	shared := alice.folder(v, root, "shared")
	shareID := alice.newShare(v, shared)
	inv := alice.invite(shareID, "carol@mail.test", 6)
	mails.next(t) // the invitation email
	carol.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})

	ctx := context.Background()
	send := func() int {
		t.Helper()
		n, err := srv.SendActivityEmails(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	set := carol.ok("PUT", "/drive/v2/activity/settings", J{"Types": []J{{"Type": "file_changed", "Stream": true, "Email": true}},
		"EmailBatch": 0})["Settings"].(J)
	if set["EmailAvailable"] != true || set["EmailAddress"] != "carol@mail.test" {
		t.Fatalf("email settings: %v", set)
	}
	// Nothing from before emails were turned on.
	if send() != 0 {
		t.Fatal("history was mailed")
	}

	alice.smallFile(v, shared, "report.pdf")
	alice.folder(v, shared, "plans")
	alice.folder(v, root, "private") // outside what carol can see
	if send() != 0 {
		t.Fatal("hourly email sent at once")
	}
	advance(61 * time.Minute)
	if send() != 1 {
		t.Fatal("hourly email not sent")
	}
	m := mails.next(t)
	if m.to != "carol@mail.test" || !strings.Contains(m.subject, "2 new activities") ||
		!strings.Contains(m.body, "alice (alice@example.test) uploaded a file") || !strings.Contains(m.body, "alice (alice@example.test) created a folder") ||
		!strings.Contains(m.body, "https://drive.vault.test/activity") || strings.Contains(m.body, "report") {
		t.Fatalf("activity email: %+v", m)
	}
	if send() != 0 {
		t.Fatal("the same activity was mailed twice")
	}

	// As soon as possible; own actions and unmailed types stay out.
	carol.ok("PUT", "/drive/v2/activity/settings", J{"EmailBatch": 3})
	carol.folder(v, shared, "mine")
	alice.folder(v, shared, "theirs")
	if send() != 1 {
		t.Fatal("ASAP email not sent")
	}
	if m := mails.next(t); !strings.Contains(m.subject, "New activity") || strings.Contains(m.body, "carol") {
		t.Fatalf("ASAP email: %+v", m)
	}

	// Turning all types off stops the emails.
	carol.ok("PUT", "/drive/v2/activity/settings", J{"Types": []J{{"Type": "file_changed", "Stream": true, "Email": false}}})
	alice.folder(v, shared, "later")
	advance(8 * 24 * time.Hour)
	if send() != 0 {
		t.Fatal("email sent with emails off")
	}
	mails.none(t)
}

// Each entry says which kind of volume its item is in, so that a client asks
// the photos routes only about photos: they refuse any other volume, and an
// item deleted since is not found through either.
func TestActivityVolumeType(t *testing.T) {
	alice, _ := twoUsers(t)
	v, root := alice.bootstrap()
	pv, proot := alice.photoVolume()
	doc, _, _ := alice.smallFile(v, root, "doc.txt")
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{doc}})
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash/delete_multiple", J{"LinkIDs": []string{doc}})
	pic := alice.photo(pv, proot, "pic.jpg", 1700000000, "", nil)

	types := map[string]float64{}
	for _, a := range alice.ok("GET", "/drive/v2/activity", nil)["Activities"].([]any) {
		a := a.(J)
		types[a["LinkID"].(string)] = a["VolumeType"].(float64)
		if (a["VolumeID"] == v) != (a["VolumeType"].(float64) == 1) {
			t.Fatalf("entry with the wrong volume type: %v", a)
		}
	}
	if types[doc] != 1 || types[pic] != 2 {
		t.Fatalf("volume types: %v", types)
	}
	// The deleted file is not in the photos volume: the photos route refuses
	// the volume itself, which is why the client must not ask it.
	alice.refused("POST", "/drive/photos/volumes/"+v+"/links", J{"LinkIDs": []string{doc}}, 422, 2501)
}
