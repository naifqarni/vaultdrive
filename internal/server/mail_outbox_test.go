package server_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// flakyMailer fails the first sends, then delivers.
type flakyMailer struct {
	mu    sync.Mutex
	fail  int
	sent  []sentMail
	tries int
}

func (f *flakyMailer) Send(_ context.Context, to, subject, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries++
	if f.fail > 0 {
		f.fail--
		return errors.New("mail provider is down")
	}
	f.sent = append(f.sent, sentMail{to, subject, body})
	return nil
}

func (f *flakyMailer) counts() (tries, sent int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tries, len(f.sent)
}

// A message the mail provider refuses stays in the outbox and is sent by a
// later run, once its pause is over; its text is erased when it is sent.
func TestMailOutboxRetries(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	m := &flakyMailer{fail: 2}
	_, st, srv := newServerWith(t, server.Config{Mailer: m, Now: clock})
	ctx := context.Background()

	id, err := srv.EnqueueMail(ctx, "test", "bob@elsewhere.test", "Hello", "secret link")
	if err != nil {
		t.Fatal(err)
	}
	run := func(wantSent int) {
		t.Helper()
		n, err := srv.SendQueuedMail(ctx)
		if err != nil || n != wantSent {
			t.Fatalf("sent %d, want %d: %v", n, wantSent, err)
		}
	}
	run(0) // first try fails
	run(0) // not due again yet: no second try
	if tries, _ := m.counts(); tries != 1 {
		t.Fatalf("tries before the pause is over: %d", tries)
	}
	advance(2 * time.Minute)
	run(0) // second try fails
	advance(6 * time.Minute)
	run(1) // third try delivers
	run(0)
	if tries, sent := m.counts(); tries != 3 || sent != 1 || m.sent[0].body != "secret link" {
		t.Fatalf("tries %d, sent %d", tries, sent)
	}
	var state, attempts int
	var body string
	if err := st.SystemQ("test").QueryRow(`SELECT state, attempts, body FROM mail_outbox WHERE id=?`, id).Scan(&state, &attempts, &body); err != nil {
		t.Fatal(err)
	}
	if state != 1 || attempts != 3 || body != "" {
		t.Fatalf("row after sending: state %d, attempts %d, body %q", state, attempts, body)
	}
	// Finished rows go after a week.
	advance(8 * 24 * time.Hour)
	run(0)
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM mail_outbox`).Scan(&n)
	if n != 0 {
		t.Fatalf("rows left: %d", n)
	}
}

// A message that keeps failing is given up. Its text is kept, for the
// operator to send it again (operator_mail.go), until the row goes after mailKeep.
func TestMailOutboxGivesUp(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	var mu sync.Mutex
	m := &flakyMailer{fail: 1000}
	_, st, srv := newServerWith(t, server.Config{Mailer: m, Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	ctx := context.Background()
	id, err := srv.EnqueueMail(ctx, "test", "bob@elsewhere.test", "Hello", "secret link")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := srv.SendQueuedMail(ctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		now = now.Add(7 * time.Hour)
		mu.Unlock()
	}
	var state, attempts int
	var body, lastErr string
	if err := st.SystemQ("test").QueryRow(`SELECT state, attempts, body, last_error FROM mail_outbox WHERE id=?`, id).Scan(&state, &attempts, &body, &lastErr); err != nil {
		t.Fatal(err)
	}
	if tries, _ := m.counts(); state != 2 || attempts != 6 || tries != 6 || body != "secret link" || lastErr == "" {
		t.Fatalf("state %d, attempts %d, tries %d, body %q, error %q", state, attempts, tries, body, lastErr)
	}
}

// Two nodes that pick the same message send it once.
func TestMailOutboxSendsOnce(t *testing.T) {
	m := &flakyMailer{}
	_, _, srv := newServerWith(t, server.Config{Mailer: m})
	ctx := context.Background()
	if _, err := srv.EnqueueMail(ctx, "test", "bob@elsewhere.test", "Hello", "text"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); srv.SendQueuedMail(ctx) }()
	}
	wg.Wait()
	if tries, sent := m.counts(); tries != 1 || sent != 1 {
		t.Fatalf("tries %d, sent %d", tries, sent)
	}
}

// The outbox gauges tell the operator that mail is stuck before people
// notice invitations and codes missing (docs/monitoring.md).
func TestMailOutboxMetrics(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	m := &flakyMailer{fail: 1000}
	_, _, srv := newServerWith(t, server.Config{Mailer: m, Now: clock})
	ctx := context.Background()
	for range 2 {
		if _, err := srv.EnqueueMail(ctx, "test", "bob@elsewhere.test", "Hello", "text"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := srv.SendQueuedMail(ctx); err != nil {
		t.Fatal(err)
	}
	advance(10 * time.Minute)
	out := scrape(t, srv)
	for series, want := range map[string]string{
		"vaultdrive_mail_outbox_waiting":                    "2",
		"vaultdrive_mail_outbox_oldest_waiting_seconds":     "600",
		"vaultdrive_mail_outbox_gave_up":                    "0",
		`vaultdrive_mail_total{kind="test",result="retry"}`: "2",
	} {
		if got := metricValue(out, series); got != want {
			t.Errorf("%s = %q, want %s", series, got, want)
		}
	}
	if v := metricValue(out, "vaultdrive_database_size_bytes"); v == "" || v == "0" {
		t.Errorf("vaultdrive_database_size_bytes = %q", v)
	}
	// Past the last pause the messages are given up.
	for range 6 {
		advance(7 * time.Hour)
		if _, err := srv.SendQueuedMail(ctx); err != nil {
			t.Fatal(err)
		}
	}
	advance(time.Minute) // past the totals cache
	out = scrape(t, srv)
	for series, want := range map[string]string{
		"vaultdrive_mail_outbox_waiting":                      "0",
		"vaultdrive_mail_outbox_oldest_waiting_seconds":       "0",
		"vaultdrive_mail_outbox_gave_up":                      "2",
		`vaultdrive_mail_total{kind="test",result="gave_up"}`: "2",
	} {
		if got := metricValue(out, series); got != want {
			t.Errorf("%s = %q, want %s", series, got, want)
		}
	}
}
