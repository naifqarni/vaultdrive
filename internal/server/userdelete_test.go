package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// usersWithStore is twoUsers that also returns the store.
func usersWithStore(t *testing.T, names ...string) ([]*client, *store.Store) {
	first, st := newServer(t)
	var cs []*client
	for i, n := range names {
		c := first
		if i > 0 {
			c = &client{t: t, base: first.base}
		}
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password " + n), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, res := c.login(n, "password "+n); status != 200 {
			t.Fatalf("login %s: %v", n, res)
		}
		cs = append(cs, c)
	}
	return cs, st
}

func countRows(t *testing.T, st *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := st.SystemQ("test").QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// Deleting an account removes everything it owns, including its membership
// in someone else's share, and leaves the other account working.
func TestDeleteUser(t *testing.T) {
	cs, st := usersWithStore(t, "alice", "bob")
	ci, bob := cs[0], cs[1]
	v, root := ci.bootstrap()
	ci.smallFile(v, root, "hello.txt")
	shareID := ci.newShare(v, ci.folder(v, root, "shared"))
	ci.publicURL(shareID, "abcdefghijklcustom", 2)
	inv := ci.invite(shareID, "bob@example.test", 6)
	bob.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})

	bv, broot := bob.bootstrap()
	bobShare := bob.newShare(bv, bob.folder(bv, broot, "for ci"))
	inv2 := bob.ok("POST", "/drive/v2/shares/"+bobShare+"/invitations", J{"Invitation": J{"InviterEmail": "bob@example.test",
		"InviteeEmail": "alice@example.test", "Permissions": 6, "KeyPacket": "a3A=", "KeyPacketSignature": "kps"}})["Invitation"].(J)["InvitationID"].(string)
	ci.ok("POST", "/drive/v2/shares/invitations/"+inv2+"/accept", J{"SessionKeySignature": "sks"})

	var userID string
	if err := st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := server.DeleteUser(st, "alice"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM users WHERE id=?`,
		`SELECT COUNT(*) FROM volumes WHERE user_id=?`,
		`SELECT COUNT(*) FROM sessions WHERE user_id=?`,
		`SELECT COUNT(*) FROM addresses WHERE user_id=?`,
		`SELECT COUNT(*) FROM members WHERE user_id=?`,
		`SELECT COUNT(*) FROM links WHERE volume_id NOT IN (SELECT id FROM volumes)`,
		`SELECT COUNT(*) FROM shares WHERE volume_id NOT IN (SELECT id FROM volumes)`,
		`SELECT COUNT(*) FROM share_urls WHERE share_id NOT IN (SELECT id FROM shares)`,
		`SELECT COUNT(*) FROM blocks WHERE volume_id NOT IN (SELECT id FROM volumes)`,
		`SELECT COUNT(*) FROM revisions WHERE volume_id NOT IN (SELECT id FROM volumes)`,
		`SELECT COUNT(*) FROM address_keys WHERE address_id NOT IN (SELECT id FROM addresses)`,
		`SELECT COUNT(*) FROM user_keys WHERE user_id NOT IN (SELECT id FROM users)`,
		`SELECT COUNT(*) FROM invitations WHERE share_id NOT IN (SELECT id FROM shares)`,
	} {
		var args []any
		if strings.Contains(q, "?") {
			args = append(args, userID)
		}
		if n := countRows(t, st, q, args...); n != 0 {
			t.Errorf("%s: %d rows left", q, n)
		}
	}
	if status, _ := ci.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("deleted user's session still works: %d", status)
	}
	bob.ok("GET", "/drive/shares/"+bobShare, nil)
	bob.ok("GET", "/core/v4/users", nil)
	if st.Dialect == "sqlite" {
		if fk := countRows(t, st, `SELECT COUNT(*) FROM pragma_foreign_key_check`); fk != 0 {
			t.Fatalf("%d foreign key violations", fk)
		}
	}
	if err := server.DeleteUser(st, "alice"); err == nil || !strings.Contains(err.Error(), "no user") {
		t.Fatalf("second delete: %v", err)
	}
}

// PruneUsers deletes only names with the exact prefix that are old enough,
// and refuses an empty prefix.
func TestPruneUsers(t *testing.T) {
	_, st := usersWithStore(t, "ci-ios-1", "ci-ios-2", "CI-IOS-3", "alice")
	if _, err := server.PruneUsers(st, " ", time.Hour); err == nil {
		t.Fatal("empty prefix accepted")
	}
	if got, err := server.PruneUsers(st, "ci-ios-", time.Hour); err != nil || len(got) != 0 {
		t.Fatalf("new accounts pruned: %v %v", got, err)
	}
	got, err := server.PruneUsers(st, "ci-ios-", 0)
	if err != nil || len(got) != 2 || got[0] != "ci-ios-1" || got[1] != "ci-ios-2" {
		t.Fatalf("pruned %v %v", got, err)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM users`); n != 2 {
		t.Fatalf("%d users left", n)
	}
}

// Every column that can hold an id of an account's is either cleared by
// DeleteUser or listed as deliberately left alone. A new table fails here
// until it is added to one of the two lists.
func TestDeleteUserCoversSchema(t *testing.T) {
	_, st := usersWithStore(t, "alice")
	if st.Dialect != "sqlite" {
		t.Skip("reads the schema through SQLite pragmas")
	}
	rows, err := st.SystemQ("test").Query(`SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(col, "user_id") && !strings.HasSuffix(col, "volume_id") && !strings.HasSuffix(col, "share_id") &&
			!strings.HasSuffix(col, "address_id") && !strings.HasSuffix(col, "uid") && !strings.HasSuffix(col, "key_id") &&
			!strings.HasSuffix(col, "link_id") && !strings.HasSuffix(col, "revision_id") && !strings.HasSuffix(col, "share_url_id") &&
			col != "album_id" && col != "thread_id" {
			continue
		}
		if col == "client_uid" || table == "sqlite_sequence" {
			continue
		}
		if !server.UserColumnCovered(table + "." + col) {
			t.Errorf("%s.%s is not handled by DeleteUser", table, col)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
