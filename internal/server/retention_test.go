package server_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

func execSQL(t *testing.T, st *store.Store, q string, args ...any) {
	t.Helper()
	if _, err := st.SystemQ("test").Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// Sync events older than the retention go, except the newest of each stream
// and of each live link; a client whose cursor is below what went is told to
// reload everything, and every other client carries on as before.
func TestSyncEventRetention(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := c.bootstrap()
	start := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	// An event of a link that no longer exists, then a file changed twice
	// and two more files.
	execSQL(t, st, `INSERT INTO events(volume_id,type,link_id,parent_id,trashed,created) VALUES(?,1,'gone',?,0,?)`, v, root, store.Now())
	a, _, _ := c.smallFile(v, root, "a.txt")
	execSQL(t, st, `INSERT INTO events(volume_id,type,link_id,parent_id,trashed,created) VALUES(?,3,?,?,0,?)`, v, a, root, store.Now())
	c.smallFile(v, root, "b.txt")
	c.smallFile(v, root, "c.txt")
	latest := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	if latest == start {
		t.Fatal("no events")
	}
	newestOfLink := func() map[string]int {
		out := map[string]int{}
		rows, err := st.SystemQ("test").Query(`SELECT link_id, MAX(id) FROM events WHERE volume_id=? AND link_id IN (SELECT id FROM links) GROUP BY link_id`, v)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var l string
			var id int
			if err := rows.Scan(&l, &id); err != nil {
				t.Fatal(err)
			}
			out[l] = id
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := newestOfLink()
	total := countRows(t, st, `SELECT COUNT(*) FROM events WHERE volume_id=?`, v)

	// Nothing is old enough yet.
	if got, err := srv.Retain(context.Background()); err != nil || got.Events != 0 {
		t.Fatalf("fresh events pruned: %+v %v", got, err)
	}
	execSQL(t, st, `UPDATE events SET created=created-?`, int64(91*24*3600))
	got, err := srv.Retain(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	left := countRows(t, st, `SELECT COUNT(*) FROM events WHERE volume_id=?`, v)
	if got.Events == 0 || int(got.Events) != total-left || left != len(before) {
		t.Fatalf("pruned %d of %d events, %d left, %d live links", got.Events, total, left, len(before))
	}
	if after := newestOfLink(); len(after) != len(before) {
		t.Fatalf("newest event per link changed: %v -> %v", before, after)
	} else {
		for l, id := range before {
			if after[l] != id {
				t.Fatalf("newest event of %s: %d -> %d", l, id, after[l])
			}
		}
	}
	if countRows(t, st, `SELECT COUNT(*) FROM events WHERE link_id='gone'`) != 0 {
		t.Fatal("event of a deleted link kept")
	}

	// The latest cursor still works and sees nothing new; the old one is
	// told to reload, on both routes.
	if res := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil); res["EventID"] != latest {
		t.Fatalf("latest moved: %v -> %v", latest, res["EventID"])
	}
	if res := c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+latest, nil); res["Refresh"] != false || len(res["Events"].([]any)) != 0 {
		t.Fatalf("latest cursor: %v", res)
	}
	if res := c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+start, nil); res["Refresh"] != true || res["EventID"] != latest {
		t.Fatalf("old cursor not refreshed: %v", res)
	}
	// The legacy route answers an expired cursor with 2061, as before.
	c.refused("GET", "/drive/volumes/"+v+"/events/"+start, nil, 422, 2061)
	// New events after the prune are delivered to the latest cursor.
	c.smallFile(v, root, "d.txt")
	if res := c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+latest, nil); res["Refresh"] != false || len(res["Events"].([]any)) == 0 {
		t.Fatalf("new events after the prune: %v", res)
	}

	// Account events: the newest of each user stays.
	core := c.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	var uid string
	st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name='alice'`).Scan(&uid)
	old := store.Now() - 100*24*3600
	var ids []string
	for range 3 {
		execSQL(t, st, `INSERT INTO user_events(user_id,kind,target,created) VALUES(?,1,'',?)`, uid, old)
		var id int64
		st.SystemQ("test").QueryRow(`SELECT MAX(id) FROM user_events`).Scan(&id)
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	execSQL(t, st, `UPDATE user_events SET created=? WHERE user_id=?`, old, uid)
	if got, err := srv.Retain(context.Background()); err != nil || got.UserEvents == 0 {
		t.Fatalf("user events: %+v %v", got, err)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM user_events WHERE user_id=?`, uid); n != 1 {
		t.Fatalf("%d user events left, want the newest", n)
	}
	// Below the newest deleted event: reload. At it or above: carry on.
	for _, cur := range []string{core, ids[0]} {
		if res := c.ok("GET", "/core/v5/events/"+cur, nil); res["Refresh"].(float64) != 255 || res["EventID"] != ids[2] {
			t.Fatalf("core cursor %s not refreshed: %v", cur, res)
		}
	}
	for _, cur := range []string{ids[1], ids[2]} {
		if res := c.ok("GET", "/core/v5/events/"+cur, nil); res["Refresh"].(float64) != 0 {
			t.Fatalf("core cursor %s refreshed: %v", cur, res)
		}
	}
	if res := c.ok("GET", "/core/v4/events/latest", nil); res["EventID"] != ids[2] {
		t.Fatalf("latest core event: %v", res)
	}
}

// A negative retention keeps sync events forever.
func TestSyncEventRetentionOff(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{EventRetention: -1})
	old := store.Now() - 1000*24*3600
	for range 3 {
		execSQL(t, st, `INSERT INTO events(volume_id,type,link_id,trashed,created) VALUES('v',1,'l',0,?)`, old)
		execSQL(t, st, `INSERT INTO user_events(user_id,kind,target,created) VALUES('u',1,'',?)`, old)
	}
	if got, err := srv.Retain(context.Background()); err != nil || got.Events+got.UserEvents != 0 {
		t.Fatalf("pruned with retention off: %+v %v", got, err)
	}
}

// Each organization keeps its audit log for the server's retention or for
// what it chose; forever means forever.
func TestAuditRetentionPerOrganization(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	day := int64(24 * 3600)
	now := store.Now()
	for id, days := range map[string]int{"forever": -1, "short": 90, "long": 3650, "default": 0} {
		execSQL(t, st, `INSERT INTO organizations(id,name,created,audit_retention_days) VALUES(?,?,100,?)`, id, id, days)
	}
	add := func(tenant string, age int64) {
		execSQL(t, st, `INSERT INTO audit_events(tenant_id,time,action) VALUES(?,?,'x')`, tenant, now-age*day)
	}
	for _, tenant := range []string{"forever", "short", "long", "default", "personal"} {
		for _, age := range []int64{30, 100, 400, 4000} {
			add(tenant, age)
		}
	}
	audit, _, err := srv.PruneLogs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"forever": 4, "short": 1, "long": 3, "default": 2, "personal": 2}
	for tenant, n := range want {
		if got := countRows(t, st, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=?`, tenant); got != n {
			t.Errorf("%s: %d events left, want %d", tenant, got, n)
		}
	}
	if audit != 8 {
		t.Errorf("pruned %d", audit)
	}
}

// Organization administrators choose the audit retention, within bounds,
// and the change is itself in the audit log, with the value before it.
func TestOrganizationAuditRetentionSetting(t *testing.T) {
	alice, _, carol, _, st, orgID := newOrgWithMembers(t)
	s := alice.ok("GET", "/core/v4/organizations/settings", nil)
	if s["AuditRetentionDays"].(float64) != 0 || s["ServerAuditRetentionDays"].(float64) != 365 {
		t.Fatalf("settings: %v", s)
	}
	carol.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 3650}, 403, 2011)
	for _, bad := range []int{30, 89, 36501, -2} {
		alice.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": bad}, 422, 2001)
	}
	alice.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{}, 400, 2000)
	// Longer, then forever: no password.
	for _, d := range []int{3650, -1} {
		if s := alice.ok("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": d}); s["AuditRetentionDays"].(float64) != float64(d) {
			t.Fatalf("set %d: %v", d, s)
		}
	}
	// From forever to a number of days destroys events: the password,
	// given with the call.
	alice.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 90}, 403, 9101)
	if s := alice.ok("PUT", "/core/v4/organizations/settings/audit-retention", merge(J{"Days": 90}, alice.proof("correct horse"))); s["AuditRetentionDays"].(float64) != 90 {
		t.Fatalf("set 90: %v", s)
	}
	// Back to the server's year is longer than 90 days.
	alice.ok("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 0})
	audited := func() []string {
		var out []string
		rows, err := st.SystemQ("test").Query(`SELECT target FROM audit_events WHERE tenant_id=? AND action='organization.audit_retention' ORDER BY seq`, orgID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := []string{"days=3650,previous=0", "days=-1,previous=3650", "days=90,previous=-1", "days=0,previous=90"}
	if got := audited(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("audited %q, want %q", got, want)
	}
	// Shorter than the server's year, and shorter than the organization's
	// own choice, need the password too; an unlocked session gives it.
	alice.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 90}, 403, 9101)
	alice.ok("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 3650})
	alice.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 0}, 403, 9101)
	alice.refused("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 1000}, 403, 9101)
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("PUT", "/core/v4/organizations/settings/audit-retention", J{"Days": 1000})
	if got := audited(); len(got) != 6 || got[5] != "days=1000,previous=3650" {
		t.Fatalf("audited %q", got)
	}
}

// Retention trims each organization's chain at its own cutoff and anchors
// what is left: the integrity check still reports the chain intact, for an
// organization with its own retention and one on the server's, and an
// organization that keeps its log forever loses nothing.
func TestAuditRetentionKeepsChainIntact(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	now := time.Now()
	ago := func(days int) int64 { return now.Add(-time.Duration(days) * 24 * time.Hour).Unix() }
	type org struct {
		days     int
		firstSeq int64 // the oldest event left after retention
	}
	// Each organization's events are 4000, 400, 200, 100 and 30 days old,
	// then two of today.
	orgs := map[string]org{"short": {90, 5}, "long": {3650, 2}, "server": {0, 3}, "forever": {-1, 1}}
	for id, o := range orgs {
		execSQL(t, st, `INSERT INTO organizations(id,name,created,audit_retention_days) VALUES(?,?,100,?)`, id, id, o.days)
		for _, at := range []int64{ago(4000), ago(400), ago(200), ago(100), ago(30), ago(0), now.Unix()} {
			if err := srv.AppendAuditAt(id, at, "organization.test"); err != nil {
				t.Fatal(err)
			}
		}
	}
	audit, _, err := srv.PruneLogs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if audit != 4+1+2 {
		t.Errorf("pruned %d", audit)
	}
	// Retention records itself in each chain it trimmed: one event more.
	lastOf := func(o org) int64 {
		if o.firstSeq > 1 {
			return 8
		}
		return 7
	}
	check := func(when string) {
		t.Helper()
		for id, o := range orgs {
			intact, first, last, problem, err := srv.VerifyAuditChain(id)
			if err != nil {
				t.Fatal(err)
			}
			if !intact || first != o.firstSeq || last != lastOf(o) {
				t.Errorf("%s, %s: intact %v, events %d to %d (%s); want %d to %d", when, id, intact, first, last, problem, o.firstSeq, lastOf(o))
			}
			if n := countRows(t, st, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=?`, id); int64(n) != lastOf(o)+1-o.firstSeq {
				t.Errorf("%s, %s: %d events left", when, id, n)
			}
		}
	}
	check("after retention")
	// A second run has nothing left to do; new events still link on.
	if audit, _, err := srv.PruneLogs(context.Background()); err != nil || audit != 0 {
		t.Fatalf("second run pruned %d: %v", audit, err)
	}
	check("after a second run")
	for id := range orgs {
		if err := srv.AppendAuditAt(id, now.Unix(), "organization.test"); err != nil {
			t.Fatal(err)
		}
		if intact, _, last, problem, _ := srv.VerifyAuditChain(id); !intact || last != lastOf(orgs[id])+1 {
			t.Errorf("%s after a new event: %v %d %s", id, intact, last, problem)
		}
	}
}

// Sessions that can never be refreshed again are ended with what hangs off
// them; live ones stay.
func TestDeadSessionsEnded(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: u, Email: u + "@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bob := c.as("", "")
	if status, res := bob.login("bob", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	var aliceUID string
	st.SystemQ("test").QueryRow(`SELECT uid FROM sessions WHERE user_id=(SELECT id FROM users WHERE name='alice')`).Scan(&aliceUID)
	old := store.Now() - 91*24*3600
	execSQL(t, st, `UPDATE sessions SET created=?, rotated_at=?, access_expires=? WHERE uid=?`, old, old, old+3600, aliceUID)
	execSQL(t, st, `INSERT INTO guest_sessions(uid,access_hash,refresh_hash,access_expires,created) VALUES('g-dead','a','r',?,?)`, old+3600, old)
	execSQL(t, st, `INSERT INTO guest_sessions(uid,access_hash,refresh_hash,access_expires,created) VALUES('g-live','a2','r2',?,?)`, store.Now()+3600, store.Now())

	got, err := srv.Retain(context.Background())
	if err != nil || got.Sessions != 1 || got.GuestSessions != 1 {
		t.Fatalf("retention: %+v %v", got, err)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM session_info WHERE uid=?`, aliceUID); n != 0 {
		t.Fatal("session_info of an ended session kept")
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM guest_sessions WHERE uid='g-live'`); n != 1 {
		t.Fatal("live guest session deleted")
	}
	bob.ok("GET", "/core/v4/users", nil)
}

// Codes, grants, join tokens and leases past their time go.
func TestExpiredTokensPruned(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	past, future := store.Now()-60, store.Now()+3600
	for i, at := range []int64{past, future} {
		n := strconv.Itoa(i)
		execSQL(t, st, `INSERT INTO share_url_codes(share_url_id,email,code_hash,expires) VALUES(?,?,'h',?)`, "u"+n, "e", at)
		execSQL(t, st, `INSERT INTO share_url_grants(token_hash,share_url_id,email,expires) VALUES(?,'u','e',?)`, "t"+n, at)
		execSQL(t, st, `INSERT INTO org_join_tokens(member_id,user_id,token_hash,expires,sent_at) VALUES(?,'u',?,?,1)`, "m"+n, "h"+n, at)
		execSQL(t, st, `INSERT INTO search_leases(user_id,volume_id,link_id,extractor,client_uid,deadline) VALUES('u','v',?,'x','c',?)`, "l"+n, at)
	}
	got, err := srv.Retain(context.Background())
	if err != nil || got.Expired != 4 {
		t.Fatalf("retention: %+v %v", got, err)
	}
	if n := countRows(t, st, `SELECT (SELECT COUNT(*) FROM share_url_codes)+(SELECT COUNT(*) FROM share_url_grants)+(SELECT COUNT(*) FROM org_join_tokens)+(SELECT COUNT(*) FROM search_leases)`); n != 4 {
		t.Fatalf("%d rows left, want the 4 live ones", n)
	}
}

// A calendar's own sync log keeps its newest entry; a cursor below what went
// is told to reload.
func TestCalendarSyncEventRetention(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	cal, _ := c.newCalendar("Mine")
	path := "/calendar/v1/" + cal + "/modelevents/"
	start := c.ok("GET", path+"latest", nil)["CalendarModelEventID"].(string)
	old := store.Now() - 100*24*3600
	for range 3 {
		execSQL(t, st, `INSERT INTO calendar_model_events(calendar_id,kind,object_id,action,created) VALUES(?,1,'x',0,?)`, cal, old)
	}
	execSQL(t, st, `UPDATE calendar_model_events SET created=? WHERE calendar_id=?`, old, cal)
	latest := c.ok("GET", path+"latest", nil)["CalendarModelEventID"].(string)
	got, err := srv.Retain(context.Background())
	if err != nil || got.CalendarEvents == 0 {
		t.Fatalf("retention: %+v %v", got, err)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM calendar_model_events WHERE calendar_id=?`, cal); n != 1 {
		t.Fatalf("%d entries left, want the newest", n)
	}
	if res := c.ok("GET", path+"latest", nil); res["CalendarModelEventID"] != latest {
		t.Fatalf("latest moved: %v", res)
	}
	if res := c.ok("GET", path+start, nil); res["Refresh"] != float64(1) || res["CalendarModelEventID"] != latest {
		t.Fatalf("old cursor not refreshed: %v", res)
	}
	if res := c.ok("GET", path+latest, nil); res["Refresh"] != float64(0) {
		t.Fatalf("latest cursor refreshed: %v", res)
	}
}
