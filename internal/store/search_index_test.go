package store

import (
	"context"
	"testing"
)

func TestSearchIndex(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s0',1,0,0), ('v2','u1','s9',2,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified)
			VALUES('a','v1',NULL,1,1,'a','k','p','s',1,1), ('b','v1','a',2,1,'b','k','p','s',2,2),
			('t','v1','a',2,2,'t','k','p','s',3,3), ('x','v2',NULL,1,1,'x','k','p','s',4,4)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if items, err := SearchQueueItems(ctx, q, "u1", "e"); err != nil || items == nil || len(items) != 0 {
		t.Fatalf("empty queue = %#v, %v", items, err)
	}
	if page, err := RecentExtracts(ctx, q, "u1", "e", 1<<62, "", 10); err != nil || page == nil || len(page) != 0 {
		t.Fatalf("empty page = %#v, %v", page, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for _, it := range []struct {
		vol, link string
		at        int64
	}{{"v1", "a", 10}, {"v1", "b", 20}, {"v1", "t", 30}, {"v2", "x", 40}, {"v1", "a", 5}} {
		if err := RecordRecentlyAccessed(gone, q, "u1", it.vol, it.link, it.at); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	items, err := SearchQueueItems(ctx, q, "u1", "e")
	if err != nil || len(items) != 2 || items[0].LinkID != "b" || items[1].LinkID != "a" {
		t.Fatalf("queue = %v, %v (trashed links and inactive volumes are left out, newest first)", items, err)
	}
	if err := LeaseSearchItem(gone, q, "u1", "v1", "b", "e", "c1", 99); err != nil {
		t.Fatal(err)
	}
	if err := SaveSearchExtract(gone, q, SearchExtract{UserID: "u1", VolumeID: "v1", LinkID: "a", Extractor: "e", Version: "1.0.0",
		LinkEvent: 3, BlobID: "blob", Data: "d", KeyUser: "ku", KeyV2: "k2", ClientUID: "c1", Created: 1}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSearchIssue(gone, q, SearchIssue{UserID: "u1", VolumeID: "v1", LinkID: "b", Extractor: "e", Version: "1.0.0",
		LinkEvent: 4, Reason: "OTHER", ClientUID: "c1", Created: 1}); err != nil {
		t.Fatal(err)
	}
	items, err = SearchQueueItems(ctx, q, "u1", "e")
	if err != nil || !items[0].LeaseClientUID.Valid || items[0].LeaseDeadline.Int64 != 99 || items[0].IssueEvent.Int64 != 4 ||
		!items[1].ExtractVersion.Valid || items[1].ExtractEvent.Int64 != 3 || items[1].IssueVersion.Valid {
		t.Fatalf("queue state = %+v, %v", items, err)
	}
	if err := DeleteSearchLease(gone, q, "u1", "v1", "b", "e"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSearchIssue(gone, q, "u1", "v1", "b", "e"); err != nil {
		t.Fatal(err)
	}
	if items, _ = SearchQueueItems(ctx, q, "u1", "e"); items[0].LeaseClientUID.Valid || items[0].IssueVersion.Valid {
		t.Fatalf("lease or issue left: %+v", items[0])
	}
	page, err := RecentExtracts(ctx, q, "u1", "e", 1<<62, "", 10)
	if err != nil || len(page) != 2 || page[1].BlobID.String != "blob" || page[1].KeyV1.Valid || page[1].KeyV2.String != "k2" || page[0].Version.Valid {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if page, _ := RecentExtracts(ctx, q, "u1", "e", 20, "b", 10); len(page) != 1 || page[0].LinkID != "a" {
		t.Fatalf("page after b = %+v", page)
	}
	if err := TrimRecentlyAccessed(gone, q, "u1", 2); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM recently_accessed WHERE user_id='u1' AND link_id IN ('x','t')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("kept newest = %d, %v", n, err)
	}
	if n, err := LastLinkEvent(ctx, q, "v1", "a"); err != nil || n != 0 {
		t.Fatalf("last event = %d, %v", n, err)
	}
}
