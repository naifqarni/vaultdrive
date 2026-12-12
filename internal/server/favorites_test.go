package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// linkIDsOf lists "LinkID" of each entry of res[key], in order.
func linkIDsOf(res J, key string) []string {
	var out []string
	for _, e := range res[key].([]any) {
		out = append(out, e.(J)["LinkID"].(string))
	}
	return out
}

// Favorites (favorites.go): a person stars what they can read, sees their
// stars newest first, and loses a star when the item goes away or stops
// being shared with them. A trashed item keeps its star for when it is
// restored, but is not listed meanwhile.
func TestFavorites(t *testing.T) {
	alice, st := newServer(t)
	bob := &client{t: t, base: alice.base}
	for _, u := range []struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		u.c.login(u.name, "password1")
	}
	v, root := alice.bootstrap()
	bob.bootstrap()
	vp := "/drive/v2/volumes/" + v
	shared := alice.folder(v, root, "shared")
	inShared, _, _ := alice.smallFile(v, shared, "in-shared.txt")
	private, _, _ := alice.smallFile(v, root, "private.txt")
	folder := alice.folder(v, root, "docs")

	if got := alice.ok("GET", "/drive/v2/favorites", nil); len(got["Favorites"].([]any)) != 0 {
		t.Fatalf("new account has favorites: %v", got)
	}
	fav := func(c *client, link string) string { return "/drive/v2/favorites/" + v + "/" + link }
	alice.ok("PUT", fav(alice, private), nil)
	alice.ok("PUT", fav(alice, folder), nil)
	alice.ok("PUT", fav(alice, private), nil) // twice is fine
	st.SystemQ("test").Exec(`UPDATE favorites SET created=created-10 WHERE link_id=?`, private)
	got := alice.ok("GET", "/drive/v2/favorites", nil)
	if l := linkIDsOf(got, "Favorites"); !sameList(l, []string{folder, private}) {
		t.Fatalf("favorites: %v", got)
	}
	if e := got["Favorites"].([]any)[0].(J); e["VolumeID"] != v || e["Time"].(float64) <= 0 {
		t.Fatalf("favorite entry: %v", e)
	}

	// Nobody stars what they can't read, or what isn't there.
	if status, res := bob.call("PUT", fav(bob, private), nil); status != 422 || code(res) != 2501 {
		t.Fatalf("bob starred alice's private file: %d %v", status, res)
	}
	if status, _ := alice.call("PUT", fav(alice, "missing"), nil); status != 422 {
		t.Fatal("starred a missing link")
	}
	// A member stars what is shared with them, and loses it when unshared.
	alice.shareWith(v, shared, bob, "bob@example.test", 4)
	bob.ok("PUT", fav(bob, inShared), nil)
	if l := linkIDsOf(bob.ok("GET", "/drive/v2/favorites", nil), "Favorites"); !sameList(l, []string{inShared}) {
		t.Fatalf("bob's favorites: %v", l)
	}
	if l := linkIDsOf(alice.ok("GET", "/drive/v2/favorites", nil), "Favorites"); !sameList(l, []string{folder, private}) {
		t.Fatalf("bob's star showed up for alice: %v", l)
	}
	st.SystemQ("test").Exec(`DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE link_id=?)`, shared)
	if l := bob.ok("GET", "/drive/v2/favorites", nil)["Favorites"].([]any); len(l) != 0 {
		t.Fatalf("bob still lists an unshared favorite: %v", l)
	}
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM favorites WHERE link_id=?`, inShared).Scan(&n)
	if n != 0 {
		t.Fatal("an unreadable favorite was kept")
	}

	// Trash hides a star, restore brings it back, delete drops it.
	ids1 := J{"LinkIDs": []string{private}}
	alice.ok("POST", vp+"/trash_multiple", ids1)
	if l := linkIDsOf(alice.ok("GET", "/drive/v2/favorites", nil), "Favorites"); !sameList(l, []string{folder}) {
		t.Fatalf("trashed favorite listed: %v", l)
	}
	alice.ok("PUT", vp+"/trash/restore_multiple", ids1)
	if l := linkIDsOf(alice.ok("GET", "/drive/v2/favorites", nil), "Favorites"); !sameList(l, []string{folder, private}) {
		t.Fatalf("restored favorite: %v", l)
	}
	alice.ok("POST", vp+"/trash_multiple", ids1)
	if status, _ := alice.call("PUT", fav(alice, private), nil); status != 422 {
		t.Fatal("starred a trashed file")
	}
	alice.ok("POST", vp+"/trash/delete_multiple", ids1)
	if l := linkIDsOf(alice.ok("GET", "/drive/v2/favorites", nil), "Favorites"); !sameList(l, []string{folder}) {
		t.Fatalf("deleted favorite listed: %v", l)
	}

	// Unstar; what isn't starred (or is someone else's) is not found.
	if status, _ := bob.call("DELETE", fav(bob, folder), nil); status != 422 {
		t.Fatal("bob unstarred alice's favorite")
	}
	alice.ok("DELETE", fav(alice, folder), nil)
	if status, res := alice.call("DELETE", fav(alice, folder), nil); status != 422 || code(res) != 2501 {
		t.Fatalf("unstarred twice: %d %v", status, res)
	}
	if l := alice.ok("GET", "/drive/v2/favorites", nil)["Favorites"].([]any); len(l) != 0 {
		t.Fatalf("favorites after unstar: %v", l)
	}
	if status, _ := (&client{t: t, base: alice.base}).call("GET", "/drive/v2/favorites", nil); status != 401 {
		t.Fatal("favorites without a session")
	}
}

// Recent (favorites.go): files the person opened and files that changed in
// their own volume, newest first by the later of the two times. Folders,
// trashed files and what they can't read are left out.
func TestRecent(t *testing.T) {
	alice, st := newServer(t)
	bob := &client{t: t, base: alice.base}
	for _, u := range []struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password1"), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		u.c.login(u.name, "password1")
	}
	v, root := alice.bootstrap()
	bv, broot := bob.bootstrap()
	shared := alice.folder(v, root, "shared")
	f1, _, _ := alice.smallFile(v, root, "one")
	f2, _, _ := alice.smallFile(v, root, "two")
	f3, _, _ := alice.smallFile(v, shared, "three")
	trashed, _, _ := alice.smallFile(v, root, "gone")
	bobs, _, _ := bob.smallFile(bv, broot, "bobs")
	for link, t := range map[string]int64{f1: 1000, f2: 2000, f3: 3000, trashed: 4000, bobs: 5000} {
		st.SystemQ("test").Exec(`UPDATE links SET modified=? WHERE id=?`, t, link)
	}
	alice.ok("POST", "/drive/v2/volumes/"+v+"/trash_multiple", J{"LinkIDs": []string{trashed}})
	st.SystemQ("test").Exec(`UPDATE links SET modified=4000 WHERE id=?`, trashed)

	got := alice.ok("GET", "/drive/v2/recent", nil)
	if l := linkIDsOf(got, "Items"); !sameList(l, []string{f3, f2, f1}) {
		t.Fatalf("recent: %v", got)
	}
	if e := got["Items"].([]any)[0].(J); e["VolumeID"] != v || e["Time"] != float64(3000) {
		t.Fatalf("recent entry: %v", e)
	}
	// Opening a file moves it up; the later time wins.
	alice.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{
		{"VolumeID": v, "LinkID": f1, "AccessTime": 2500}, {"VolumeID": v, "LinkID": f3, "AccessTime": 10},
		{"VolumeID": v, "LinkID": shared, "AccessTime": 9000}}})
	if l := linkIDsOf(alice.ok("GET", "/drive/v2/recent", nil), "Items"); !sameList(l, []string{f3, f1, f2}) {
		t.Fatalf("recent after opening: %v", l)
	}
	// A member sees a shared file they opened, not the owner's other files.
	alice.shareWith(v, shared, bob, "bob@example.test", 4)
	bob.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{{"VolumeID": v, "LinkID": f3, "AccessTime": 6000}}})
	if l := linkIDsOf(bob.ok("GET", "/drive/v2/recent", nil), "Items"); !sameList(l, []string{f3, bobs}) {
		t.Fatalf("bob's recent: %v", l)
	}
	st.SystemQ("test").Exec(`DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE link_id=?)`, shared)
	if l := linkIDsOf(bob.ok("GET", "/drive/v2/recent", nil), "Items"); !sameList(l, []string{bobs}) {
		t.Fatalf("bob's recent after unsharing: %v", l)
	}
}

// Trashing a folder puts what is inside it in the trash too: its files leave
// Recent and Favorites with it, and come back when it is restored.
func TestRecentAndFavoritesLeaveOutTrashedFolders(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	dir := c.folder(v, root, "dir")
	sub := c.folder(v, dir, "sub")
	inside, _, _ := c.smallFile(v, sub, "inside.txt")
	outside, _, _ := c.smallFile(v, root, "outside.txt")
	c.ok("POST", "/drive/recently-accessed-items", J{"RecentlyAccessedItems": []J{{"VolumeID": v, "LinkID": inside, "AccessTime": 10}}})
	for _, id := range []string{sub, inside, outside} {
		c.ok("PUT", "/drive/v2/favorites/"+v+"/"+id, nil)
	}
	recent := func() []string { return linkIDsOf(c.ok("GET", "/drive/v2/recent", nil), "Items") }
	favs := func() []string { return linkIDsOf(c.ok("GET", "/drive/v2/favorites", nil), "Favorites") }
	has := func(l []string, id string) bool {
		for _, x := range l {
			if x == id {
				return true
			}
		}
		return false
	}
	if r, f := recent(), favs(); !has(r, inside) || !has(f, inside) || !has(f, sub) {
		t.Fatalf("before trash: recent %v favorites %v", r, f)
	}

	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{dir}})
	if r := recent(); has(r, inside) || !has(r, outside) {
		t.Fatalf("recent lists a file of a trashed folder: %v", r)
	}
	if f := favs(); has(f, inside) || has(f, sub) || !has(f, outside) {
		t.Fatalf("favorites list items of a trashed folder: %v", f)
	}

	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{dir}})
	if r, f := recent(), favs(); !has(r, inside) || !has(f, inside) || !has(f, sub) {
		t.Fatalf("after restore: recent %v favorites %v", r, f)
	}
}
