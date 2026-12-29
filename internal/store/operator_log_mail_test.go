package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestOperatorLogAndMail(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	seq0, hash0, err := OperatorLogHead(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := OperatorLogFrom(ctx, q, seq0+1, 10); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("no entries = %#v, %v", list, err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	for i, name := range []string{"ann", "bob"} {
		err := st.TxContext(ctx, func(tx *sql.Tx) error {
			seq, prev, err := NextOperatorLogSeq(gone, tx)
			if err != nil {
				return err
			}
			if seq != seq0+int64(i)+1 {
				t.Errorf("seq = %d", seq)
			}
			if i == 0 && prev != hash0 {
				t.Errorf("prev = %q, want %q", prev, hash0)
			}
			return AddOperatorLogEntry(gone, tx, OperatorLogEntry{Seq: seq, Time: 1, OperatorID: "o", OperatorName: name,
				Action: "operator.test", Target: "t=" + name, PrevHash: prev, Hash: "h" + name})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seq, hash, err := OperatorLogHead(ctx, q); err != nil || seq != seq0+2 || hash != "hbob" {
		t.Fatalf("head = %d %q, %v", seq, hash, err)
	}
	if list, err := OperatorLogFrom(ctx, q, seq0+1, 10); err != nil || len(list) != 2 || list[1].PrevHash != "hann" {
		t.Fatalf("from = %#v, %v", list, err)
	}
	total, page, err := OperatorLogPage(ctx, q, OperatorLogFilter{Name: "bob", ActionLike: `nomatch%`, TargetLike: `%nomatch%`}, 10, 0)
	if err != nil || total != 1 || len(page) != 1 || page[0].OperatorName != "bob" || page[0].PrevHash != "" {
		t.Fatalf("page = %d %#v, %v", total, page, err)
	}
	if total, _, _ := OperatorLogPage(ctx, q, OperatorLogFilter{Name: "x", ActionLike: `operator.%`, TargetLike: `%nomatch%`}, 10, 0); total != 2 {
		t.Fatalf("by action = %d", total)
	}

	if counts, err := MailCounts(ctx, q); err != nil || len(counts) != 0 {
		t.Fatalf("no mail = %v, %v", counts, err)
	}
	if _, _, _, err := OutboxMailState(ctx, q, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no message: %v", err)
	}
	if _, err := MailLastError(ctx, q, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no message: %v", err)
	}
	id, err := EnqueueMail(gone, q, QueuedMail{Kind: "k", Recipient: "Ann@X.test", Subject: "s", Body: "b", Now: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EnqueueMail(gone, q, QueuedMail{Kind: "k", Recipient: "bob@x.test", Subject: "s", Body: "b", Now: 6}); err != nil {
		t.Fatal(err)
	}
	if err := MailGaveUp(gone, q, id, 2, "boom", 7, true); err != nil {
		t.Fatal(err)
	}
	if counts, _ := MailCounts(ctx, q); counts[0] != 1 || counts[2] != 1 {
		t.Fatalf("counts = %v", counts)
	}
	total, msgs, err := MailPage(ctx, q, MailFilter{HasState: true, State: 2, RecipientLike: "%ann%"}, 10, 0)
	if err != nil || total != 1 || len(msgs) != 1 || msgs[0].ID != id || msgs[0].HasText || msgs[0].LastError != "boom" {
		t.Fatalf("page = %d %#v, %v", total, msgs, err)
	}
	if total, msgs, _ := MailPage(ctx, q, MailFilter{}, 1, 0); total != 2 || len(msgs) != 1 || msgs[0].ID == id {
		t.Fatalf("newest first = %d %#v", total, msgs)
	}
	if ok, err := RestartMail(gone, q, id, 0, 0, 8); err != nil || ok {
		t.Fatalf("restart from the wrong state: %v, %v", ok, err)
	}
	if ok, err := RestartMail(gone, q, id, 2, 0, 8); err != nil || !ok {
		t.Fatalf("restart: %v, %v", ok, err)
	}
	if _, state, _, err := OutboxMailState(ctx, q, id); err != nil || state != 0 {
		t.Fatalf("state = %d, %v", state, err)
	}
	if err := DeleteMail(gone, q, id); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := OutboxMailState(ctx, q, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
}
