package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOfficeRooms(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	in := func(fn func(tx *sql.Tx) error) {
		t.Helper()
		if err := st.TxContext(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	var room OfficeRoom
	in(func(tx *sql.Tx) error {
		var err error
		if room, err = OpenOfficeRoom(context.TODO(), tx, "v1", "l1", "r1"); err != nil {
			return err
		}
		return AddOfficeMember(context.TODO(), tx, "v1", "l1", OfficeMember{ID: 1, User: "u1", Name: "Ann", Write: true}, "s1")
	})
	if room.Room != "r1" || room.Seq != 0 || room.LastMember != 0 {
		t.Fatalf("new room: %+v", room)
	}
	in(func(tx *sql.Tx) error {
		var err error
		if room, err = OpenOfficeRoom(context.TODO(), tx, "v1", "l1", "r2"); err != nil {
			return err
		}
		if err := AddOfficeMember(context.TODO(), tx, "v1", "l1", OfficeMember{ID: 2, User: "u2", Name: "Bo"}, "s2"); err != nil {
			return err
		}
		if err := AppendOfficeLog(context.TODO(), tx, "v1", "l1", 1, 1, "abc"); err != nil {
			return err
		}
		return AppendOfficeLog(context.TODO(), tx, "v1", "l1", 2, 2, "de")
	})
	if room.Room != "r1" || room.LastMember != 1 {
		t.Fatalf("reopened room: %+v", room)
	}
	if ms, err := OfficeMembers(ctx, q, "v1", "l1"); err != nil || len(ms) != 2 || !ms[0].Write || ms[1].Write || ms[1].Name != "Bo" {
		t.Fatalf("members: %+v %v", ms, err)
	}
	if n, _ := OfficeMemberCount(ctx, q, "v1", "l1"); n != 2 {
		t.Fatalf("count: %d", n)
	}
	if ok, _ := IsOfficeMember(ctx, q, "v1", "l1", 3); ok {
		t.Fatal("member 3")
	}
	if n, err := OfficeVolumeLogBytes(ctx, q, "v1"); err != nil || n != 5 {
		t.Fatalf("volume bytes: %d %v", n, err)
	}
	if log, err := OfficeLogAfter(ctx, q, "v1", "l1", 1); err != nil || len(log) != 1 || log[0].D != "de" || log[0].From != 2 {
		t.Fatalf("log: %+v %v", log, err)
	}
	if d, err := OfficeLogEntryAt(ctx, q, "v1", "l1", 1); err != nil || d != "abc" {
		t.Fatalf("read back: %q %v", d, err)
	}
	if _, err := OfficeLogEntryAt(ctx, q, "v1", "l1", 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing edit: %v", err)
	}
	in(func(tx *sql.Tx) error {
		r, err := LockOfficeRoom(context.TODO(), tx, "v1", "l1")
		if err != nil {
			return err
		}
		if r.Seq != 2 || r.LogEntries != 2 || r.LogBytes != 5 {
			t.Errorf("before checkpoint: %+v", r)
		}
		return SetOfficeCheckpoint(context.TODO(), tx, "v1", "l1", "rev1", r.CPSeq, 1)
	})
	in(func(tx *sql.Tx) error {
		r, err := LockOfficeRoom(context.TODO(), tx, "v1", "l1")
		if r.CPRev != "rev1" || r.CPSeq != 1 || r.LogEntries != 1 || r.LogBytes != 2 {
			t.Errorf("after checkpoint: %+v", r)
		}
		return err
	})
	if ok, err := TouchOfficeMember(ctx, q, "v1", "l1", 1, "s2"); err != nil || ok {
		t.Fatalf("touched by another server: %v %v", ok, err)
	}
	if ok, err := TouchOfficeMember(ctx, q, "v1", "l1", 1, "s1"); err != nil || !ok {
		t.Fatalf("touch: %v %v", ok, err)
	}
	now, err := DBNow(ctx, q)
	if err != nil || now < 1700000000 {
		t.Fatalf("now: %d %v", now, err)
	}
	if stale, err := StaleOfficeMembers(ctx, q, now+1); err != nil || len(stale) != 2 {
		t.Fatalf("stale: %+v %v", stale, err)
	}
	if stale, _ := StaleOfficeMembers(ctx, q, now-60); len(stale) != 0 {
		t.Fatalf("none stale: %+v", stale)
	}
	if seen, err := OfficeMemberSeen(ctx, q, OfficeMemberKey{"v1", "l1", 1}); err != nil || seen < now-5 {
		t.Fatalf("seen: %d %v", seen, err)
	}
	// Only edits a checkpoint holds go, once old enough.
	if err := DropSavedOfficeLog(ctx, q, now+1); err != nil {
		t.Fatal(err)
	}
	if log, _ := OfficeLogAfter(ctx, q, "v1", "l1", 0); len(log) != 1 || log[0].Seq != 2 {
		t.Fatalf("after dropping saved edits: %+v", log)
	}
	in(func(tx *sql.Tx) error {
		if ok, err := RemoveOfficeMember(context.TODO(), tx, "v1", "l1", 1); err != nil || !ok {
			t.Errorf("remove 1: %v %v", ok, err)
		}
		if ok, _ := RemoveOfficeMember(context.TODO(), tx, "v1", "l1", 1); ok {
			t.Error("removed twice")
		}
		return nil
	})
	if old, _ := EmptyOfficeRooms(ctx, q, now+60); len(old) != 0 {
		t.Fatalf("not empty yet: %+v", old)
	}
	in(func(tx *sql.Tx) error {
		_, err := RemoveOfficeMember(context.TODO(), tx, "v1", "l1", 2)
		return err
	})
	if _, err := OfficeMemberSeen(ctx, q, OfficeMemberKey{"v1", "l1", 2}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gone member: %v", err)
	}
	old, err := EmptyOfficeRooms(ctx, q, now+60)
	if err != nil || len(old) != 1 || old[0] != (OfficeRoomKey{"v1", "l1"}) {
		t.Fatalf("empty rooms: %+v %v", old, err)
	}
	in(func(tx *sql.Tx) error { return DeleteOfficeRoom(context.TODO(), tx, "v1", "l1") })
	in(func(tx *sql.Tx) error {
		if _, err := LockOfficeRoom(context.TODO(), tx, "v1", "l1"); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleted room: %v", err)
		}
		return nil
	})
	if log, _ := OfficeLogAfter(ctx, q, "v1", "l1", 0); len(log) != 0 {
		t.Fatalf("log left: %+v", log)
	}
}
