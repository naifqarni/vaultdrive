package store

import (
	"context"
	"fmt"
	"testing"
)

// Migration 20261225113933 rebuilds calendar_settings with the client's
// default reminders as column defaults, and keeps every row as it was
// (including a '[]' nobody can tell from a member's own choice), except
// rows whose member or calendar is gone.
func TestCalendarSettingsDefaultsMigration(t *testing.T) {
	const version = 20261225113933
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Back to the schema before the migration, with two rows in it.
	ctx := System(context.Background(), "test")
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`PRAGMA foreign_keys=OFF`,
		`DELETE FROM schema_migrations WHERE version=20261225113933`,
		`DROP TABLE calendar_settings`,
		`CREATE TABLE calendar_settings(
  id TEXT PRIMARY KEY,
  member_id TEXT NOT NULL UNIQUE REFERENCES calendar_members(id) ON DELETE CASCADE,
  calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
  default_event_duration INTEGER NOT NULL DEFAULT 60,
  default_part_day_notifications TEXT NOT NULL DEFAULT '[]',
  default_full_day_notifications TEXT NOT NULL DEFAULT '[]',
  makes_user_busy INTEGER NOT NULL DEFAULT 1
)`,
		`INSERT INTO calendars(id,owner_user_id,type,created) VALUES('c','u',0,1)`,
		`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,created)
			VALUES('m1','c','u','a1','e',127,1), ('m2','c','u','a2','e',127,1)`,
		`INSERT INTO calendar_settings(id,member_id,calendar_id) VALUES('s1','m1','c')`,
		// A row whose member is gone (only possible with foreign keys off).
		`INSERT INTO calendar_settings(id,member_id,calendar_id) VALUES('s3','gone','c')`,
		`INSERT INTO calendar_settings VALUES('s2','m2','c',30,'[{"Type":1,"Trigger":"-PT5M"}]','[]',0)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	conn.Close()
	s.Close()

	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v, _ := s.Version(); v < version {
		t.Fatalf("version %d", v)
	}
	q := s.SystemQ("test")
	rows, err := q.Query(`SELECT id, default_event_duration, default_part_day_notifications, default_full_day_notifications, makes_user_busy
		FROM calendar_settings ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id, part, full string
		var dur, busy int
		if err := rows.Scan(&id, &dur, &part, &full, &busy); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s %d %s %s %d", id, dur, part, full, busy))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	want := []string{`s1 60 [] [] 1`, `s2 30 [{"Type":1,"Trigger":"-PT5M"}] [] 0`}
	if len(got) != len(want) {
		t.Fatalf("rows: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows: %v, want %v", got, want)
		}
	}
	defaults := map[string]string{}
	cols, err := q.Query(`SELECT name, COALESCE(dflt_value,'') FROM pragma_table_info('calendar_settings')`)
	if err != nil {
		t.Fatal(err)
	}
	for cols.Next() {
		var name, def string
		if err := cols.Scan(&name, &def); err != nil {
			t.Fatal(err)
		}
		defaults[name] = def
	}
	if err := cols.Err(); err != nil {
		t.Fatal(err)
	}
	cols.Close()
	if defaults["default_part_day_notifications"] != `'[{"Type":1,"Trigger":"-PT15M"},{"Type":0,"Trigger":"-PT15M"}]'` ||
		defaults["default_full_day_notifications"] != `'[{"Type":1,"Trigger":"-PT15H"},{"Type":0,"Trigger":"-PT15H"}]'` ||
		defaults["default_event_duration"] != "60" || len(defaults) != 7 {
		t.Fatalf("column defaults: %v", defaults)
	}
}
