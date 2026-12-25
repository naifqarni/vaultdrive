package store

import (
	"database/sql"
	"strings"
	"testing"

	"modernc.org/sqlite"
)

// The backfill of session_info.admin_user_id (20261225130000) names the
// administrator: the parent's user of a session opened as a member, and for
// a fork of one, whose parent is the member's own session, the administrator
// its parent was given, not the member.
func TestSessionAdminUserBackfill(t *testing.T) {
	c, err := sqlite.NewConnector(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE sessions(uid TEXT PRIMARY KEY, user_id TEXT NOT NULL)`,
		`CREATE TABLE session_info(uid TEXT PRIMARY KEY, parent_uid TEXT, by_admin INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE session_forks(selector TEXT PRIMARY KEY)`,
		// The administrator's own session, a session they opened as the
		// member, a fork of it and a fork of that fork, a fork whose parent
		// is gone, and the member's own session and fork.
		`INSERT INTO sessions VALUES('admin','u-admin'),('asmember','u-member'),('fork1','u-member'),('fork2','u-member'),
			('orphan','u-member'),('own','u-member'),('ownfork','u-member')`,
		`INSERT INTO session_info VALUES('admin',NULL,0),('asmember','admin',1),('fork1','asmember',1),('fork2','fork1',1),
			('orphan','gone',1),('own',NULL,0),('ownfork','own',0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, err := migrationFiles.ReadFile("migrations/20261225130000_session_admin_user.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(b)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"admin": "", "asmember": "u-admin", "fork1": "u-admin", "fork2": "u-admin", "orphan": "", "own": "", "ownfork": ""}
	for uid, w := range want {
		var got string
		if err := db.QueryRow(`SELECT admin_user_id FROM session_info WHERE uid=?`, uid).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("%s: admin_user_id %q, want %q", uid, got, w)
		}
	}
	// The lookup endSessionsOpenedAsMembers makes uses the index.
	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT i.uid FROM session_info i WHERE i.by_admin=1 AND i.admin_user_id=?`, "u-admin")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if p := strings.Join(plan, "; "); !strings.Contains(p, "session_info_admin_user") {
		t.Errorf("admin_user_id=? does not use the index: %s", p)
	}
}
