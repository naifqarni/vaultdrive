package server_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The operator sees the outbox without the messages' text, and can send a
// failed message again once the provider works, or discard it.
func TestAdminMailOutbox(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	m := &flakyMailer{fail: 1000}
	_, st, srv, a := newAdminServer(t, server.Config{Mailer: m, Now: clock})
	ctx := context.Background()

	failed, err := srv.EnqueueMail(ctx, "organization_invitation", "bob@elsewhere.test", "Join Acme", "secret link")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		srv.SendQueuedMail(ctx)
		mu.Lock()
		now = now.Add(7 * time.Hour)
		mu.Unlock()
	}
	waiting, err := srv.EnqueueMail(ctx, "share_invitation", "carol@elsewhere.test", "Shared", "another link")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE mail_outbox SET next_try=? WHERE id=?`, clock().Add(time.Hour).Unix(), waiting); err != nil {
		t.Fatal(err)
	}

	o := a.ok("GET", "/api/overview", nil)
	if mc := o["Mail"].(J); mc["failed"] != float64(1) || mc["waiting"] != float64(1) || o["MailConfigured"] != true {
		t.Fatalf("overview: %v", o)
	}
	list := a.ok("GET", "/api/mail?state=failed", nil)
	msgs := list["Messages"].([]any)
	if len(msgs) != 1 || list["Total"] != float64(1) {
		t.Fatalf("failed messages: %v", list)
	}
	e := msgs[0].(J)
	if e["To"] != "bob@elsewhere.test" || e["State"] != "failed" || e["CanRetry"] != true || e["LastError"] == "" || e["Attempts"] != float64(6) {
		t.Fatalf("failed message: %v", e)
	}
	for _, v := range e {
		if s, ok := v.(string); ok && strings.Contains(s, "secret link") {
			t.Fatal("the panel shows a message's text")
		}
	}
	if l := a.ok("GET", "/api/mail?q=carol", nil); l["Total"] != float64(1) || l["Messages"].([]any)[0].(J)["NextTry"] == nil {
		t.Fatalf("search: %v", l)
	}
	a.want(http.StatusBadRequest, "GET", "/api/mail?state=lost", nil)

	// Still failing: the retry reports the error, and the message waits again.
	id := strconv.FormatInt(failed, 10)
	if r := a.ok("POST", "/api/mail/"+id+"/retry", nil); r["Sent"] != false || r["LastError"] == "" {
		t.Fatalf("retry while the provider is down: %v", r)
	}
	// The provider is back: sent at once.
	m.mu.Lock()
	m.fail = 0
	m.mu.Unlock()
	if _, err := st.SystemQ("test").Exec(`UPDATE mail_outbox SET next_try=0 WHERE id=?`, failed); err != nil {
		t.Fatal(err)
	}
	if r := a.ok("POST", "/api/mail/"+id+"/retry", nil); r["Sent"] != true {
		t.Fatalf("retry: %v", r)
	}
	if _, sent := m.counts(); sent != 1 || m.sent[0].body != "secret link" {
		t.Fatalf("sent: %v", m.sent)
	}
	a.want(http.StatusConflict, "POST", "/api/mail/"+id+"/retry", nil)

	// Discard the waiting one: never sent.
	wid := strconv.FormatInt(waiting, 10)
	a.ok("DELETE", "/api/mail/"+wid, nil)
	a.want(http.StatusNotFound, "DELETE", "/api/mail/"+wid, nil)
	a.want(http.StatusNotFound, "POST", "/api/mail/x/retry", nil)
	if l := a.ok("GET", "/api/mail", nil); l["Total"] != float64(1) || l["Counts"].(J)["sent"] != float64(1) {
		t.Fatalf("outbox after: %v", l)
	}
	var n int
	st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action IN ('operator.mail_retry','operator.mail_discard')`).Scan(&n)
	if n != 3 {
		t.Fatalf("audit rows: %d", n)
	}
}

// Without a mailer the outbox only fills: the panel says so, and a retry
// is refused.
func TestAdminMailOutboxNoMailer(t *testing.T) {
	_, _, srv, a := newAdminServer(t, server.Config{})
	id, err := srv.EnqueueMail(context.Background(), "signup_code", "x@elsewhere.test", "Code", "123456")
	if err != nil {
		t.Fatal(err)
	}
	if l := a.ok("GET", "/api/mail", nil); l["MailConfigured"] != false || l["Counts"].(J)["waiting"] != float64(1) {
		t.Fatalf("outbox: %v", l)
	}
	a.want(http.StatusConflict, "POST", "/api/mail/"+strconv.FormatInt(id, 10)+"/retry", nil)
}

// A sign-up or shared-link code is never shown in the panel, and a failed
// one is not kept to be sent again: the code has expired by then.
func TestAdminMailOutboxHidesCodes(t *testing.T) {
	now := time.Now()
	var mu sync.Mutex
	m := &flakyMailer{fail: 1000}
	_, st, srv, a := newAdminServer(t, server.Config{Mailer: m, Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	ctx := context.Background()
	id, err := srv.EnqueueMail(ctx, "signup_code", "x@elsewhere.test", "Your vaultdrive verification code: 493817", "Your code is 493817")
	if err != nil {
		t.Fatal(err)
	}
	if l := a.ok("GET", "/api/mail", nil); strings.Contains(l["Messages"].([]any)[0].(J)["Subject"].(string), "493817") {
		t.Fatalf("the panel shows a code: %v", l)
	}
	for i := 0; i < 7; i++ {
		srv.SendQueuedMail(ctx)
		mu.Lock()
		now = now.Add(7 * time.Hour)
		mu.Unlock()
	}
	e := a.ok("GET", "/api/mail?state=failed", nil)["Messages"].([]any)[0].(J)
	if strings.Contains(e["Subject"].(string), "493817") || e["CanRetry"] != false {
		t.Fatalf("failed code message: %v", e)
	}
	var body string
	st.SystemQ("test").QueryRow(`SELECT body FROM mail_outbox WHERE id=?`, id).Scan(&body)
	if body != "" {
		t.Fatalf("a failed code message kept its text: %q", body)
	}
	a.want(http.StatusConflict, "POST", "/api/mail/"+strconv.FormatInt(id, 10)+"/retry", nil)
}

// Subjects of mail about a user's items carry what the client revealed for
// that email: a file's or calendar's name, an event's title. Those are
// end-to-end encrypted everywhere else, so the operator's panel leaves them
// out.
func TestAdminMailHidesItemNames(t *testing.T) {
	_, _, srv, a := newAdminServer(t, server.Config{Mailer: &flakyMailer{fail: 1000}})
	ctx := context.Background()
	for _, kind := range []string{"share_invitation", "share_invitation_external", "calendar_invitation", "calendar_share_invitation"} {
		if _, err := srv.EnqueueMail(ctx, kind, "bob@elsewhere.test", `alice@example.test shared "Merger plan.pdf" with you`, "text"); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range a.ok("GET", "/api/mail", nil)["Messages"].([]any) {
		if s := m.(J)["Subject"].(string); strings.Contains(s, "Merger") {
			t.Fatalf("the panel shows an item's name in the subject of a %v: %q", m.(J)["Kind"], s)
		}
	}
}
