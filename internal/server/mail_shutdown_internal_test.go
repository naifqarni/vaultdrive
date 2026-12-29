package server

import (
	"context"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// cancellingMailer fails a send because its worker is shutting down.
type cancellingMailer struct{ cancel context.CancelFunc }

func (m cancellingMailer) Send(ctx context.Context, to, subject, body string) error {
	m.cancel()
	return ctx.Err()
}

// A worker shutting down mid-send neither gives up on the message nor
// drops a short-lived code's text, even on its last try.
func TestMailShutdownMidSendKeepsMessage(t *testing.T) {
	st := pgtest.Open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := New(Config{DataDir: t.TempDir(), PublicURL: "https://drive.vault.test", Mailer: cancellingMailer{cancel}}, st)
	if err != nil {
		t.Fatal(err)
	}
	var kind string
	for k := range mailSecretSubject {
		kind = k
		break
	}
	id, err := s.enqueueMail(context.Background(), kind, "a@x.test", "code", "123456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE mail_outbox SET attempts=? WHERE id=?`, len(mailRetry), id); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.deliverMail(ctx, id); ok || err == nil {
		t.Fatalf("deliver = %v, %v", ok, err)
	}
	m, err := store.WaitingMailByID(context.Background(), st.DB, id, mailWaiting)
	if err != nil || m.Body != "123456" {
		t.Fatalf("after a cut-short try = %+v, %v (still waiting, text kept)", m, err)
	}
	// A worker that is already shutting down does not claim it.
	if ok, err := s.deliverMail(ctx, id); ok || err == nil {
		t.Fatalf("deliver after shutdown = %v, %v", ok, err)
	}
	if m2, _ := store.WaitingMailByID(context.Background(), st.DB, id, mailWaiting); m2.Attempts != m.Attempts {
		t.Fatalf("attempts went from %d to %d after shutdown", m.Attempts, m2.Attempts)
	}
}
