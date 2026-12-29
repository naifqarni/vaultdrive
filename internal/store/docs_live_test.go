package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestDocsLive(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','owner','','','',0,1), ('u2','bob','','','',0,2)`,
		`INSERT INTO volumes(id, user_id, state, share_id, created, modified) VALUES('v1','u1',1,'s0',0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('root','v1',NULL,1,1,'','','','',0,0), ('f','v1','root',1,1,'','','','',0,0), ('t','v1','root',1,2,'','','','',0,0),
			('d1','v1','f',2,1,'','','','',0,0), ('d2','v1','t',2,1,'','','','',0,0), ('d3','v1','root',2,2,'','','','',0,0)`,
		`INSERT INTO shares(id, volume_id, type, link_id, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s0','v1',1,'root','','','','','','',0), ('sf','v1',2,'f','','','','','','',0)`,
		`INSERT INTO members(id, share_id, user_id, address_id, email, inviter_email, permissions, key_packet, key_packet_sig, session_key_sig, created)
			VALUES('m1','sf','u2','','','',4,'','','',0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	// Commits.
	if id, data, _, err := LatestDocCommit(ctx, q, "v1", "d1"); err != nil || id != "" || data != nil {
		t.Fatalf("none yet: %q %v %v", id, data, err)
	}
	for i, id := range []string{"c1", "c2", "c3"} {
		if err := AddDocCommit(ctx, q, "v1", "d1", id, []byte(id), 2, int64(10+i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddDocCommit(ctx, q, "v1", "d2", "x1", []byte("x"), 2, 5); err != nil {
		t.Fatal(err)
	}
	if id, data, created, err := LatestDocCommit(ctx, q, "v1", "d1"); err != nil || id != "c3" || string(data) != "c3" || created != 12 {
		t.Fatalf("latest: %q %q %d %v", id, data, created, err)
	}
	if l, err := DocCommits(ctx, q, "v1", "d1"); err != nil || len(l) != 2 || l[0].ID != "c2" || l[1].ID != "c3" || l[1].Created != 12 {
		t.Fatalf("only the newest kept, oldest first: %v %v", l, err)
	}
	if l, _ := DocCommits(ctx, q, "v1", "d2"); len(l) != 1 {
		t.Fatalf("another document's commits untouched: %v", l)
	}
	var modified int64
	if err := q.QueryRowContext(ctx, `SELECT modified FROM links WHERE id='d1'`).Scan(&modified); err != nil || modified != 12 {
		t.Fatalf("a commit marks the item changed: %d %v", modified, err)
	}
	if d, err := DocCommitData(ctx, q, "v1", "d1", "c2"); err != nil || string(d) != "c2" {
		t.Fatalf("data: %q %v", d, err)
	}
	if _, err := DocCommitData(ctx, q, "v1", "d2", "c2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a commit through another document: %v", err)
	}

	// Updates.
	if has, err := DocHasUpdates(ctx, q, "v1", "d1"); err != nil || has {
		t.Fatalf("none yet: %v %v", has, err)
	}
	var seqs []int64
	for i, at := range []int64{100, 101, 105, 106} {
		seq, err := AddDocUpdate(ctx, q, "v1", "d1", []byte{byte('a' + i)}, at)
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, seq)
	}
	if _, err := AddDocUpdate(ctx, q, "v1", "d2", []byte("z"), 100); err != nil {
		t.Fatal(err)
	}
	if seqs[0] >= seqs[1] || seqs[1] >= seqs[2] || seqs[2] >= seqs[3] {
		t.Fatalf("sequence: %v", seqs)
	}
	if has, err := DocHasUpdates(ctx, q, "v1", "d1"); err != nil || !has {
		t.Fatalf("has: %v %v", has, err)
	}
	if l, err := DocUpdatesUpTo(ctx, q, "v1", "d1", 1<<62); err != nil || len(l) != 4 || string(l[3].Data) != "d" || l[3].Created != 106 {
		t.Fatalf("all: %v %v", l, err)
	}
	if l, err := DocUpdatesUpTo(ctx, q, "v1", "d1", 102); err != nil || len(l) != 2 || l[1].Seq != seqs[1] {
		t.Fatalf("a prefix, stopping at the first younger: %v %v", l, err)
	}
	if l, err := DocUpdatesBetween(ctx, q, "v1", "d1", seqs[1], seqs[2]); err != nil || len(l) != 2 || l[0].Seq != seqs[1] || l[1].Seq != seqs[2] {
		t.Fatalf("between: %v %v", l, err)
	}
	if err := DeleteDocUpdatesThrough(ctx, q, "v1", "d1", seqs[1]); err != nil {
		t.Fatal(err)
	}
	if l, _ := DocUpdatesUpTo(ctx, q, "v1", "d1", 1<<62); len(l) != 2 || l[0].Seq != seqs[2] {
		t.Fatalf("after folding: %v", l)
	}
	if l, _ := DocUpdatesUpTo(ctx, q, "v1", "d2", 1<<62); len(l) != 1 {
		t.Fatalf("another document's updates untouched: %v", l)
	}

	// Locks on the path.
	var path []PathLink
	err := st.TxContext(ctx, func(tx *sql.Tx) error {
		var err error
		path, err = LockDocPath(context.TODO(), tx, "v1", "d1")
		return err
	})
	if err != nil || len(path) != 3 || path[0].ID != "root" || path[0].Parent != "" || path[1].ID != "f" || path[2].ID != "d1" || path[2].Parent != "f" {
		t.Fatalf("path, top first: %+v %v", path, err)
	}
	if path, err := LockDocPath(ctx, q, "v1", "d2"); err != nil || len(path) != 3 || path[1].State != 2 {
		t.Fatalf("path through a trashed folder: %+v %v", path, err)
	}
	if path, err := LockDocPath(ctx, q, "v1", "nope"); err != nil || len(path) != 0 {
		t.Fatalf("no item: %+v %v", path, err)
	}
	if ok, err := HoldDocLink(ctx, q, "v1", "d1"); err != nil || !ok {
		t.Fatalf("hold: %v %v", ok, err)
	}
	if ok, err := HoldDocLink(ctx, q, "v2", "d1"); err != nil || ok {
		t.Fatalf("hold in another volume: %v %v", ok, err)
	}
	for link, want := range map[string]bool{"d1": false, "d2": true, "d3": false, "f": false} {
		if got, err := UnderTrashedFolder(ctx, q, "v1", link, 2); err != nil || got != want {
			t.Fatalf("under a trashed folder %s: %v %v", link, got, err)
		}
	}

	// Squash locks.
	if l, err := DocLocked(ctx, q, "v1", "d1", 0); err != nil || l {
		t.Fatalf("not locked: %v %v", l, err)
	}
	if _, _, _, err := GetDocLock(ctx, q, "v1", "d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no lock: %v", err)
	}
	if err := PutDocLock(ctx, q, "v1", "d1", "L1", "c3", 50); err != nil {
		t.Fatal(err)
	}
	if err := PutDocLock(ctx, q, "v1", "d1", "L2", "c3", 60); err != nil {
		t.Fatal(err)
	}
	if id, c, exp, err := GetDocLock(ctx, q, "v1", "d1"); err != nil || id != "L2" || c != "c3" || exp != 60 {
		t.Fatalf("replaced: %q %q %d %v", id, c, exp, err)
	}
	if l, _ := DocLocked(ctx, q, "v1", "d1", 59); !l {
		t.Fatal("locked")
	}
	if l, _ := DocLocked(ctx, q, "v1", "d1", 60); l {
		t.Fatal("expired")
	}
	if err := DeleteDocLock(ctx, q, "v1", "d1", "L1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another lock's ID: %v", err)
	}
	if err := DeleteDocLock(ctx, q, "v1", "d1", "L2"); err != nil {
		t.Fatal(err)
	}
	if err := PutDocLock(ctx, q, "v1", "d1", "L3", "c3", 60); err != nil {
		t.Fatal(err)
	}
	if err := ClearDocLock(ctx, q, "v1", "d1"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := GetDocLock(ctx, q, "v1", "d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleared: %v", err)
	}

	// Recents.
	for _, r := range []struct {
		user, link string
		at         int64
	}{{"u1", "d1", 5}, {"u1", "d3", 6}, {"u1", "d2", 7}, {"u2", "d1", 8}, {"u1", "d1", 9}} {
		if err := TouchDocRecent(ctx, q, r.user, "v1", r.link, r.at); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := DocRecents(ctx, q, "u1", 1); err != nil || len(l) != 2 || l[0].LinkID != "d1" || l[0].Opened != 9 || l[1].LinkID != "d2" {
		t.Fatalf("recents, active items, newest first: %+v %v", l, err)
	}
	if id, err := MemberShareAt(ctx, q, "v1", "f", "u2"); err != nil || id != "sf" {
		t.Fatalf("member share: %q %v", id, err)
	}
	if _, err := MemberShareAt(ctx, q, "v1", "f", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}

	// Deleting a document's data.
	if _, err := q.ExecContext(ctx, `INSERT INTO doc_threads(id,volume_id,link_id,mark,type,state,created,modified) VALUES('th','v1','d1','m',1,1,0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := PutDocLock(ctx, q, "v1", "d1", "L", "c3", 60); err != nil {
		t.Fatal(err)
	}
	if err := DeleteDocumentData(ctx, q, "v1", "d1"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM doc_commits WHERE link_id='d1') + (SELECT COUNT(*) FROM doc_updates WHERE link_id='d1')
		+ (SELECT COUNT(*) FROM doc_locks WHERE link_id='d1') + (SELECT COUNT(*) FROM doc_threads WHERE link_id='d1')
		+ (SELECT COUNT(*) FROM doc_recents WHERE link_id='d1')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("left behind: %d %v", n, err)
	}
	if l, _ := DocCommits(ctx, q, "v1", "d2"); len(l) != 1 {
		t.Fatalf("another document untouched: %v", l)
	}
}
