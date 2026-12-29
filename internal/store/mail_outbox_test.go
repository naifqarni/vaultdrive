package store

import (
	"context"
	"errors"
	"testing"
)

func TestMailOutbox(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	const waiting, sent, gaveUp = 0, 1, 2
	if ids, err := DueMail(ctx, q, waiting, 100, 10); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("no mail = %#v, %v", ids, err)
	}
	if _, err := WaitingMailByID(ctx, q, 1, waiting); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	// Writes go through even when the request has ended.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	plain, err := EnqueueMail(gone, q, QueuedMail{Kind: "k", Recipient: "a@x", Subject: "s", Body: "b", Now: 10})
	if err != nil {
		t.Fatal(err)
	}
	withOpts, err := EnqueueMail(gone, q, QueuedMail{Kind: "k", Recipient: "b@x", Subject: "s", Body: "b", Options: `{"ReplyTo":"r"}`, Now: 11})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EnqueueMail(gone, q, QueuedMail{Kind: "k", Recipient: "c@x", Subject: "s", MIME: []byte("From: x"), Now: 12})
	if err != nil {
		t.Fatal(err)
	}
	m, err := WaitingMailByID(ctx, q, plain, waiting)
	if err != nil || m.Recipient != "a@x" || m.Options != "" || m.MIME != nil || m.NextTry != 10 || m.Attempts != 0 {
		t.Fatalf("plain = %+v, %v", m, err)
	}
	if m, _ := WaitingMailByID(ctx, q, withOpts, waiting); m.Options != `{"ReplyTo":"r"}` {
		t.Fatalf("options = %q", m.Options)
	}
	if m, _ := WaitingMailByID(ctx, q, raw, waiting); string(m.MIME) != "From: x" || m.Body != "" {
		t.Fatalf("raw = %+v", m)
	}
	if ids, err := DueMail(ctx, q, waiting, 11, 10); err != nil || len(ids) != 2 || ids[0] != plain {
		t.Fatalf("due = %v, %v", ids, err)
	}
	if ok, err := ClaimMail(gone, q, plain, waiting, 0, 50); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if ok, err := ClaimMail(gone, q, plain, waiting, 0, 50); err != nil || ok {
		t.Fatalf("second claim = %v, %v (another worker has it)", ok, err)
	}
	if err := MailSent(gone, q, plain, sent, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := WaitingMailByID(ctx, q, plain, waiting); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sent mail still waiting: %v", err)
	}
	if err := RetryMailAt(gone, q, withOpts, 99, "busy"); err != nil {
		t.Fatal(err)
	}
	if m, _ := WaitingMailByID(ctx, q, withOpts, waiting); m.NextTry != 99 {
		t.Fatalf("retry at = %d", m.NextTry)
	}
	if err := MailGaveUp(gone, q, withOpts, gaveUp, "down", 30, false); err != nil {
		t.Fatal(err)
	}
	if err := MailGaveUp(gone, q, raw, gaveUp, "down", 40, true); err != nil {
		t.Fatal(err)
	}
	var body string
	var mime []byte
	if err := q.QueryRowContext(ctx, `SELECT body, mime FROM mail_outbox WHERE id=?`, withOpts).Scan(&body, &mime); err != nil || body != "b" {
		t.Fatalf("kept text = %q, %v", body, err)
	}
	if err := q.QueryRowContext(ctx, `SELECT body, mime FROM mail_outbox WHERE id=?`, raw).Scan(&body, &mime); err != nil || body != "" || mime != nil {
		t.Fatalf("dropped text = %q %q, %v", body, mime, err)
	}
	if err := DeleteFinishedMail(gone, q, waiting, 35); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM mail_outbox`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("left = %d, %v (only the one finished at 40)", n, err)
	}
}
