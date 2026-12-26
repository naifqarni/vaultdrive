package store

import (
	"context"
	"errors"
	"testing"
)

func TestDevices(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	d := Device{ID: "d1", UserID: "u1", VolumeID: "v1", ShareID: "s1", LinkID: "l1", Type: 1, Name: "PC", Created: 5, Modified: 5}
	if err := AddDevice(ctx, q, d); err != nil {
		t.Fatal(err)
	}
	two, name := 1, ""
	var at int64 = 42
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := UpdateDevice(gone, q, "u1", "d1", DeviceChange{SyncState: &two, LastSync: &at, Name: &name}, 9); err != nil {
		t.Fatalf("update after cancel: %v", err)
	}
	if err := UpdateDevice(ctx, q, "u1", "d1", DeviceChange{}, 10); err != nil {
		t.Fatal(err)
	}
	got, err := GetDevice(ctx, q, "u1", "d1")
	if err != nil || got.SyncState != 1 || got.LastSync.Int64 != 42 || got.Name != "" || got.Modified != 10 {
		t.Fatalf("after update: %+v %v", got, err)
	}
	if list, err := Devices(ctx, q, "u1"); err != nil || len(list) != 1 || list[0] != got {
		t.Fatalf("list: %+v %v", list, err)
	}
	if err := UpdateDevice(ctx, q, "u2", "d1", DeviceChange{}, 11); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's: %v", err)
	}
	if err := DeleteDevice(ctx, q, "u1", "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetDevice(ctx, q, "u1", "d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}
