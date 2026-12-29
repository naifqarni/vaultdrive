package store

import (
	"context"
	"errors"
	"testing"
)

func TestCTLogListAndBlocks(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	if _, err := GetCTLogList(ctx, q); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty list: %v", err)
	}
	if _, err := CTLogListTime(ctx, q); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty time: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if err := AddCTLogList(gone, q, CTLogList{List: "{}", Signature: "c2ln", ListTime: 10, Version: "1", Stored: 11, Source: "build"}); err != nil {
		t.Fatalf("add after cancel: %v", err)
	}
	if err := AddCTLogList(ctx, q, CTLogList{List: "{}", Signature: "x", ListTime: 5, Version: "0", Stored: 1, Source: "x"}); !IsUniqueViolation(err) {
		t.Fatalf("second add: %v", err)
	}
	if err := ReplaceCTLogList(gone, q, CTLogList{List: `{"a":1}`, Signature: "c2lnMg==", ListTime: 20, Version: "2", Stored: 21, Source: "fetch"}); err != nil {
		t.Fatalf("replace after cancel: %v", err)
	}
	l, err := GetCTLogList(ctx, q)
	if err != nil || l.List != `{"a":1}` || l.Signature != "c2lnMg==" || l.Stored != 21 || l.Source != "fetch" {
		t.Fatalf("list: %+v %v", l, err)
	}
	if ts, err := CTLogListTime(ctx, q); err != nil || ts != 20 {
		t.Fatalf("time: %d %v", ts, err)
	}

	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0)`,
		`INSERT INTO revisions(id, link_id, volume_id, state, size, created) VALUES('r1','f','v1',1,10,0), ('r0','f','v1',0,10,0)`,
		`INSERT INTO blocks(id, revision_id, volume_id, kind, idx, hash, size, uploaded, storage_key) VALUES
			('b1','r1','v1',0,1,'h1',4,1,'k1'), ('b2','r1','v1',0,2,'h2',6,1,'k2'), ('b3','r1','v1',0,3,'h3',9,0,'k3'),
			('b4','r0','v1',0,1,'h4',9,1,'k4'), ('b5','r1','v1',0,4,'h5',9,1,'k5')`,
		`INSERT INTO addresses(id, user_id, email, ord, unvouched) VALUES('a1','u1','Me@X',2,0), ('a2','u1','me@x.org',1,1)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	page, err := LiveBlocksAfter(ctx, q, "", 2)
	if err != nil || len(page) != 2 || page[0] != (StoredBlock{"b1", "k1", "h1"}) || page[1].ID != "b2" {
		t.Fatalf("page 1: %+v %v", page, err)
	}
	page, err = LiveBlocksAfter(ctx, q, "b2", 2)
	if err != nil || len(page) != 1 || page[0].ID != "b5" {
		t.Fatalf("page 2: %+v %v", page, err)
	}
	if page, err = LiveBlocksAfter(ctx, q, "b5", 2); err != nil || page == nil || len(page) != 0 {
		t.Fatalf("last page: %+v %v", page, err)
	}
	for id, want := range map[string]bool{"b1": true, "b3": false, "b4": false, "b9": false} {
		if got, err := LiveBlock(ctx, q, id); err != nil || got != want {
			t.Fatalf("live %s: %v %v", id, got, err)
		}
	}

	id, stored, unv, err := OwnAddressByEmail(ctx, q, "u1", "me@x")
	if err != nil || id != "a1" || stored != "Me@X" || unv {
		t.Fatalf("own address: %s %s %v %v", id, stored, unv, err)
	}
	if _, _, unv, err := OwnAddressByEmail(ctx, q, "u1", "ME@X.ORG"); err != nil || !unv {
		t.Fatalf("unvouched address: %v %v", unv, err)
	}
	if _, _, _, err := OwnAddressByEmail(ctx, q, "u2", "me@x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's address: %v", err)
	}
	if uid, err := FirstUserIDByEmail(ctx, q, "ME@x"); err != nil || uid != "u1" {
		t.Fatalf("by email: %s %v", uid, err)
	}
	if _, err := FirstUserIDByEmail(ctx, q, "nobody@x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown email: %v", err)
	}
}
