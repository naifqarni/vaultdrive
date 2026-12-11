package server_test

import (
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// photosSetup logs alice in and creates her regular volume and her photos volume.
func photosSetup(t *testing.T) (c *client, st *store.Store, regular, pv, root string) {
	c, st = newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	regular, _ = c.bootstrap()
	pv, root = c.photoVolume()
	return
}

func (c *client) photoVolume() (volumeID, rootID string) {
	c.t.Helper()
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	vol := c.ok("POST", "/drive/photos/volumes", J{
		"Share": J{"AddressID": addr["ID"], "AddressKeyID": addr["Keys"].([]any)[0].(J)["ID"],
			"Key": "photo-share-key", "Passphrase": "photo-share-pass", "PassphraseSignature": "photo-share-sig"},
		"Link": J{"Name": "photo-root", "NodeKey": "pk", "NodePassphrase": "pp", "NodePassphraseSignature": "ps", "NodeHashKey": "phk"},
	})["Volume"].(J)
	if vol["Type"].(float64) != 2 {
		c.t.Fatalf("photos volume type: %v", vol)
	}
	return vol["VolumeID"].(string), vol["Share"].(J)["LinkID"].(string)
}

// upload stores a one-block photo under parent and returns its link ID.
func (c *client) photo(v, parent, name string, capture int64, main string, tags []int) string {
	c.t.Helper()
	status, res := c.uploadPhoto(v, parent, name, J{"CaptureTime": capture, "ContentHash": "ch:" + name, "MainPhotoLinkID": nilIfEmpty(main), "Tags": tags})
	if status != 200 {
		c.t.Fatalf("photo upload %s: %d %v", name, status, res)
	}
	return res["LinkID"].(string)
}

func (c *client) uploadPhoto(v, parent, name string, photo any) (int, J) {
	ckp := randBytes(64)
	block := randBytes(1000)
	meta := J{"ParentLinkID": parent, "Name": "enc:" + name, "NameHash": "hash:" + name, "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "image/jpeg", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "x", "ChecksumVerified": true}
	if photo != nil {
		meta["Photo"] = photo
	}
	return c.small("/drive/v2/volumes/"+v+"/files/small", meta, map[string][]byte{"ContentBlock": block})
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ids(list []any, field string) []string {
	out := []string{}
	for _, x := range list {
		out = append(out, x.(J)[field].(string))
	}
	return out
}

func same(a []string, b ...string) bool { return fmt.Sprint(a) == fmt.Sprint(b) }

// expectErr checks a failed call's status and code.
func (c *client) photoErr(code float64, method, path string, body any) J {
	c.t.Helper()
	status, res := c.call(method, path, body)
	if status != 422 || res["Code"] != code {
		c.t.Fatalf("%s %s: want code %v, got %d %v", method, path, code, status, res)
	}
	return res
}

// responses maps each LinkID of a multi-response to its result code.
func responses(res J) map[string]J {
	out := map[string]J{}
	for _, r := range res["Responses"].([]any) {
		out[r.(J)["LinkID"].(string)] = r.(J)["Response"].(J)
	}
	return out
}

func (c *client) photoLinks(v string, linkIDs ...string) map[string]J {
	c.t.Helper()
	out := map[string]J{}
	for _, l := range c.ok("POST", "/drive/photos/volumes/"+v+"/links", J{"LinkIDs": linkIDs})["Links"].([]any) {
		out[l.(J)["Link"].(J)["LinkID"].(string)] = l.(J)
	}
	return out
}

func (c *client) timeline(v, query string) []string {
	c.t.Helper()
	return ids(c.ok("GET", "/drive/volumes/"+v+"/photos"+query, nil)["Photos"].([]any), "LinkID")
}

func TestPhotoVolumeAndShare(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	regular, _ := c.bootstrap()
	c.photoErr(2501, "GET", "/drive/v2/shares/photos", nil)
	c.photoErr(2501, "POST", "/drive/photos/migrate-legacy", nil)
	if m := c.ok("GET", "/drive/photos/migrate-legacy", nil); m["OldVolumeID"] != regular || m["NewVolumeID"] != nil {
		t.Fatalf("migration status before: %v", m)
	}

	pv, root := c.photoVolume()
	c.photoErr(2500, "POST", "/drive/photos/volumes", J{
		"Share": J{"AddressID": c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"], "Key": "k", "Passphrase": "p", "PassphraseSignature": "s"},
		"Link":  J{"Name": "n", "NodeKey": "k", "NodePassphrase": "p", "NodePassphraseSignature": "s", "NodeHashKey": "h"},
	})
	share := c.ok("GET", "/drive/v2/shares/photos", nil)
	if share["Volume"].(J)["VolumeID"] != pv || share["Share"].(J)["Key"] != "photo-share-key" ||
		share["Link"].(J)["Link"].(J)["LinkID"] != root || share["Link"].(J)["Folder"].(J)["NodeHashKey"] != "phk" {
		t.Fatalf("photo share: %v", share)
	}
	// The regular volume stays the one behind "my files".
	if my := c.ok("GET", "/drive/v2/shares/my-files", nil); my["Volume"].(J)["VolumeID"] != regular {
		t.Fatalf("my-files after photos volume: %v", my)
	}
	c.ok("POST", "/drive/photos/migrate-legacy", nil)
	if m := c.ok("GET", "/drive/photos/migrate-legacy", nil); m["NewVolumeID"] != pv {
		t.Fatalf("migration status after: %v", m)
	}
	// Photo routes refuse a regular volume.
	c.photoErr(2501, "GET", "/drive/volumes/"+regular+"/photos", nil)

	// Old clients that keep photos in a share of the regular volume are told to update.
	c.photoErr(2000, "POST", "/drive/volumes/"+regular+"/photos/share", nil)

	// Such a share, once emptied, can be deleted.
	if _, err := st.SystemQ("test").Exec(`INSERT INTO links(id,volume_id,parent_id,type,state,name,node_key,node_passphrase,node_passphrase_sig,created,modified)
		VALUES('legacy-root',?,NULL,1,1,'n','k','p','s',0,0)`, regular); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`INSERT INTO shares(id,volume_id,type,link_id,creator,address_id,address_key_id,key,passphrase,passphrase_sig,created)
		VALUES('legacy-share',?,4,'legacy-root','a','a','a','k','p','s',0)`, regular); err != nil {
		t.Fatal(err)
	}
	c.photoErr(2501, "DELETE", "/drive/volumes/"+regular+"/photos/share/"+share["Share"].(J)["ShareID"].(string), nil)
	c.ok("DELETE", "/drive/volumes/"+regular+"/photos/share/legacy-share", nil)
	c.photoErr(2501, "DELETE", "/drive/volumes/"+regular+"/photos/share/legacy-share", nil)

	c.ok("GET", "/drive/photos/albums/shared-with-me", nil)
}

func TestPhotoTimeline(t *testing.T) {
	c, st, _, pv, root := photosSetup(t)
	pp := "/drive/photos/volumes/" + pv

	// A file on a photos volume needs photo metadata.
	if status, res := c.uploadPhoto(pv, root, "plain", nil); status != 422 {
		t.Fatalf("upload without photo metadata: %d %v", status, res)
	}
	p1 := c.photo(pv, root, "p1", 100, "", nil)
	p2 := c.photo(pv, root, "p2", 200, "", nil)
	p2r := c.photo(pv, root, "p2r", 200, p2, nil)
	p3 := c.photo(pv, root, "p3", 300, "", []int{0})

	if got := c.timeline(pv, ""); !same(got, p3, p2, p1) {
		t.Fatalf("timeline: %v", got)
	}
	page := c.ok("GET", "/drive/volumes/"+pv+"/photos?PageSize=1&PreviousPageLastLinkID="+p3, nil)["Photos"].([]any)
	if len(page) != 1 || page[0].(J)["LinkID"] != p2 || page[0].(J)["RelatedPhotos"].([]any)[0].(J)["LinkID"] != p2r ||
		page[0].(J)["ContentHash"] != "ch:p2" || page[0].(J)["Hash"] != "hash:p2" {
		t.Fatalf("second timeline page: %v", page)
	}
	if got := c.timeline(pv, "?Desc=0"); !same(got, p1, p2, p3) {
		t.Fatalf("ascending timeline: %v", got)
	}
	if got := c.timeline(pv, "?Tag=0"); !same(got, p3) {
		t.Fatalf("favorites: %v", got)
	}
	if got := c.timeline(pv, "?MinimumCaptureTime=150"); !same(got, p3, p2) {
		t.Fatalf("timeline since 150: %v", got)
	}

	dups := c.ok("POST", "/drive/volumes/"+pv+"/photos/duplicates", J{"NameHashes": []string{"hash:p1", "hash:none"}})["DuplicateHashes"].([]any)
	if len(dups) != 1 || dups[0].(J)["LinkID"] != p1 || dups[0].(J)["ContentHash"] != "ch:p1" || dups[0].(J)["LinkState"].(float64) != 1 {
		t.Fatalf("duplicates: %v", dups)
	}

	links := c.photoLinks(pv, p2, root)
	ph := links[p2]["Photo"].(J)
	if ph["CaptureTime"].(float64) != 200 || !same(toStrings(ph["RelatedPhotosLinkIDs"]), p2r) || ph["ContentHash"] != "ch:p2" ||
		ph["ActiveRevision"] == nil || links[root]["Folder"] == nil {
		t.Fatalf("photo links: %v", links)
	}
	if rel := c.photoLinks(pv, p2r)[p2r]["Photo"].(J); rel["MainPhotoLinkID"] != p2 {
		t.Fatalf("related photo: %v", rel)
	}

	c.ok("PUT", pp+"/links/"+p1+"/capture-time", J{"CaptureTime": 50})
	c.ok("POST", pp+"/links/"+p1+"/tags", J{"Tags": []int{3, 4}})
	c.ok("DELETE", pp+"/links/"+p1+"/tags", J{"Tags": []int{3}})
	c.photoErr(2001, "POST", pp+"/links/"+p1+"/tags", J{"Tags": []int{12}})
	c.ok("POST", pp+"/links/"+p1+"/favorite", nil)
	ph = c.photoLinks(pv, p1)[p1]["Photo"].(J)
	if ph["CaptureTime"].(float64) != 50 || fmt.Sprint(ph["Tags"]) != "[0 4]" {
		t.Fatalf("photo after changes: %v", ph)
	}

	rev := ph["ActiveRevision"].(J)["RevisionID"].(string)
	c.ok("PUT", pp+"/links/"+p1+"/revisions/"+rev+"/xattr", J{"SignatureEmail": "alice@example.test", "XAttr": "new-xattr"})
	c.photoErr(2001, "PUT", pp+"/links/"+p1+"/revisions/"+rev+"/xattr", J{"SignatureEmail": "mallory@example.test", "XAttr": "x"})
	if x := c.photoLinks(pv, p1)[p1]["Photo"].(J)["ActiveRevision"].(J)["XAttr"]; x != "new-xattr" {
		t.Fatalf("xattr: %v", x)
	}

	// Trashed photos leave the timeline and come back with recover-multiple.
	c.ok("POST", "/drive/v2/volumes/"+pv+"/trash_multiple", J{"LinkIDs": []string{p3}})
	if got := c.timeline(pv, ""); !same(got, p2, p1) {
		t.Fatalf("timeline after trash: %v", got)
	}
	res := c.ok("PUT", pp+"/recover-multiple", J{"ParentLinkID": root, "NameSignatureEmail": "alice@example.test",
		"Links": []J{{"LinkID": p3, "Name": "enc:p3b", "NodePassphrase": "p", "Hash": "hash:p3b", "OriginalHash": "hash:p3"}}})
	if responses(res)[p3]["Code"].(float64) != 1000 {
		t.Fatalf("recover: %v", res)
	}
	if got := c.timeline(pv, ""); !same(got, p3, p2, p1) {
		t.Fatalf("timeline after recovery: %v", got)
	}

	// Tag migration: nothing to do until a client reports progress.
	if m := c.ok("GET", pp+"/tags-migration", nil); m["Finished"] != true {
		t.Fatalf("tag migration: %v", m)
	}
	c.ok("POST", pp+"/tags-migration", J{"Finished": false, "Anchor": J{"LastProcessedLinkID": p2, "LastProcessedCaptureTime": 200,
		"CurrentTimestamp": store.Now(), "ClientUID": "client-1"}})
	if m := c.ok("GET", pp+"/tags-migration", nil); m["Finished"] != false || m["Anchor"].(J)["LastClientUID"] != "client-1" {
		t.Fatalf("tag migration after update: %v", m)
	}

	c.ok("POST", "/drive/photos/recently-accessed-items", J{"RecentlyAccessedItems": []J{
		{"VolumeID": pv, "LinkID": p1, "AccessTime": 1000}, {"VolumeID": pv, "LinkID": "unknown", "AccessTime": 1000}}})
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM recently_accessed`).Scan(&n)
	if n != 1 {
		t.Fatalf("recently accessed rows: %d", n)
	}
}

func toStrings(v any) []string {
	out := []string{}
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestAlbums(t *testing.T) {
	c, _, _, pv, root := photosSetup(t)
	pp := "/drive/photos/volumes/" + pv
	p1 := c.photo(pv, root, "p1", 100, "", nil)
	p2 := c.photo(pv, root, "p2", 200, "", nil)
	p2r := c.photo(pv, root, "p2r", 200, p2, nil)
	p3 := c.photo(pv, root, "p3", 300, "", nil)

	albumLink := func(name string) J {
		return J{"Name": "enc:" + name, "Hash": "hash:" + name, "NodePassphrase": "p", "NodePassphraseSignature": "s",
			"SignatureEmail": "alice@example.test", "NodeKey": "k", "NodeHashKey": "hk:" + name, "XAttr": nil}
	}
	a := c.ok("POST", pp+"/albums", J{"Locked": false, "Link": albumLink("holiday")})["Album"].(J)["Link"].(J)["LinkID"].(string)
	// Album names may repeat: Proton's API lists no 2500 for album create or
	// update, and the iOS app says duplicate album names are allowed.
	if dup := c.ok("POST", pp+"/albums", J{"Locked": false, "Link": albumLink("holiday")})["Album"].(J)["Link"].(J)["LinkID"].(string); dup == a {
		t.Fatalf("duplicate album name reused the album %s", a)
	} else {
		c.ok("DELETE", pp+"/albums/"+dup, nil)
	}
	b := c.ok("POST", "/drive/v3/photos/volumes/"+pv+"/albums", J{"ParentLinkID": root, "NodeKey": "k", "Name": "enc:b", "NameHash": "hash:b"})["Album"].(J)["Link"].(J)["LinkID"].(string)
	albums := c.ok("GET", pp+"/albums", nil)["Albums"].([]any)
	if !same(ids(albums, "LinkID"), a, b) || albums[0].(J)["PhotoCount"].(float64) != 0 {
		t.Fatalf("albums: %v", albums)
	}
	if al := c.photoLinks(pv, a)[a]; al["Link"].(J)["Type"].(float64) != 3 || al["Album"].(J)["NodeHashKey"] != "hk:holiday" {
		t.Fatalf("album link: %v", al)
	}

	entry := func(id, name string) J {
		return J{"LinkID": id, "Hash": "album:" + name, "Name": "album-enc:" + name, "NameSignatureEmail": "alice@example.test",
			"NodePassphrase": "album-p", "ContentHash": "ch:" + name}
	}
	// A main photo has to come with its related photos.
	res := c.ok("POST", pp+"/albums/"+a+"/add-multiple", J{"AlbumData": []J{entry(p2, "p2")}})
	if r := responses(res)[p2]; r["Code"].(float64) != 2000 || !same(toStrings(r["Details"].(J)["Missing"]), p2r) {
		t.Fatalf("add without related photo: %v", res)
	}
	res = c.ok("POST", pp+"/albums/"+a+"/add-multiple", J{"AlbumData": []J{entry(p2, "p2"), entry(p2r, "p2r"), entry(p1, "p1")}})
	for id, r := range responses(res) {
		if r["Code"].(float64) != 1000 {
			t.Fatalf("add %s: %v", id, res)
		}
	}
	if r := responses(c.ok("POST", pp+"/albums/"+a+"/add-multiple", J{"AlbumData": []J{entry(p1, "p1")}}))[p1]; r["Code"].(float64) != 2500 {
		t.Fatalf("adding twice: %v", r)
	}
	dups := c.ok("POST", pp+"/albums/"+a+"/duplicates", J{"NameHashes": []string{"album:p1", "album:none"}})["DuplicateHashes"].([]any)
	if len(dups) != 1 || dups[0].(J)["LinkID"] != p1 {
		t.Fatalf("album duplicates: %v", dups)
	}

	c.ok("PUT", pp+"/albums/"+a, J{"CoverLinkID": p2, "Link": J{"Name": "enc:summer", "Hash": "hash:summer", "OriginalHash": "hash:holiday",
		"NameSignatureEmail": "alice@example.test"}})
	c.photoErr(2000, "PUT", pp+"/albums/"+a, J{"CoverLinkID": p3})

	// A photo uploaded straight into the album is not in the timeline.
	p4 := c.photo(pv, a, "p4", 400, "", nil)
	if got := c.timeline(pv, ""); !same(got, p3, p2, p1) {
		t.Fatalf("timeline with an album upload: %v", got)
	}
	children := c.ok("GET", pp+"/albums/"+a+"/children?Sort=Captured&Desc=1", nil)["Photos"].([]any)
	if !same(ids(children, "LinkID"), p4, p2, p1) || children[0].(J)["IsChildOfAlbum"] != true || children[1].(J)["Hash"] != "album:p2" ||
		children[1].(J)["RelatedPhotos"].([]any)[0].(J)["Hash"] != "album:p2r" {
		t.Fatalf("album children: %v", children)
	}
	if got := ids(c.ok("GET", pp+"/albums/"+a+"/children?OnlyChildren=1", nil)["Photos"].([]any), "LinkID"); !same(got, p4) {
		t.Fatalf("album children only: %v", got)
	}
	if al := c.photoLinks(pv, p1)[p1]["Photo"].(J)["Albums"].([]any); len(al) != 1 || al[0].(J)["AlbumLinkID"] != a || al[0].(J)["Hash"] != "album:p1" {
		t.Fatalf("photo albums: %v", al)
	}
	summary := c.ok("GET", pp+"/albums", nil)["Albums"].([]any)[0].(J)
	if summary["PhotoCount"].(float64) != 3 || summary["CoverLinkID"] != p2 {
		t.Fatalf("album summary: %v", summary)
	}

	res = c.ok("POST", pp+"/albums/"+a+"/remove-multiple", J{"LinkIDs": []string{p2, p4}})
	if r := responses(res); r[p2]["Code"].(float64) != 1000 || r[p4]["Code"].(float64) != 2011 {
		t.Fatalf("remove from album: %v", res)
	}
	summary = c.ok("GET", pp+"/albums", nil)["Albums"].([]any)[0].(J)
	if summary["PhotoCount"].(float64) != 2 || summary["CoverLinkID"] != nil {
		t.Fatalf("album after removal: %v", summary)
	}

	// Moving a photo out of the album puts it into the timeline.
	move := func(id, name, original string) J {
		return J{"LinkID": id, "Name": "enc:" + name, "NodePassphrase": "p2", "Hash": "hash:" + name, "OriginalHash": original}
	}
	res = c.ok("PUT", pp+"/links/transfer-multiple", J{"ParentLinkID": root, "NameSignatureEmail": "alice@example.test",
		"Links": []J{move(p4, "p4", "hash:p4")}})
	if responses(res)[p4]["Code"].(float64) != 1000 {
		t.Fatalf("transfer: %v", res)
	}
	if got := c.timeline(pv, ""); !same(got, p4, p3, p2, p1) {
		t.Fatalf("timeline after transfer: %v", got)
	}
	res = c.ok("PUT", pp+"/links/transfer-multiple", J{"ParentLinkID": b, "NameSignatureEmail": "alice@example.test",
		"Links": []J{move(p2, "p2", "hash:p2")}})
	if r := responses(res)[p2]; r["Code"].(float64) != 2000 {
		t.Fatalf("transfer without related photo: %v", res)
	}

	// Making a photo that only lives in an album a favorite moves it to the timeline.
	p5 := c.photo(pv, b, "p5", 500, "", nil)
	c.photoErr(2000, "POST", pp+"/links/"+p5+"/favorite", nil)
	fav := c.ok("POST", pp+"/links/"+p5+"/favorite", J{"PhotoData": J{"Hash": "hash:p5", "Name": "enc:p5", "NameSignatureEmail": "alice@example.test",
		"NodePassphrase": "p", "ContentHash": "ch:p5", "RelatedPhotos": []J{}}})
	if fav["LinkID"] != p5 || fav["VolumeID"] != pv {
		t.Fatalf("favorite: %v", fav)
	}
	if got := c.timeline(pv, "?Tag=0"); !same(got, p5) {
		t.Fatalf("favorites after moving: %v", got)
	}

	// Deleting an album that holds uploaded photos needs DeleteAlbumPhotos=1.
	p6 := c.photo(pv, a, "p6", 600, "", nil)
	res = c.photoErr(200302, "DELETE", pp+"/albums/"+a, nil)
	if !same(toStrings(res["Details"].(J)["ChildLinkIDs"]), p6) {
		t.Fatalf("album not empty: %v", res)
	}
	c.ok("DELETE", pp+"/albums/"+a+"?DeleteAlbumPhotos=1", nil)
	if got := ids(c.ok("GET", pp+"/albums", nil)["Albums"].([]any), "LinkID"); !same(got, b) {
		t.Fatalf("albums after delete: %v", got)
	}
	if links := c.photoLinks(pv, p6, p1); links[p6] != nil || links[p1]["Photo"].(J)["Albums"].([]any) == nil ||
		len(links[p1]["Photo"].(J)["Albums"].([]any)) != 0 {
		t.Fatalf("photos after album delete: %v", links)
	}
	if got := c.timeline(pv, ""); !same(got, p5, p4, p3, p2, p1) {
		t.Fatalf("timeline after album delete: %v", got)
	}
}
