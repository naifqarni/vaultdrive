package server_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/mail"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// optionsMailer is a fakeMailer that also takes mail.Options, recording
// the List-Unsubscribe address of each message that has one.
type optionsMailer struct {
	fakeMailer
	unsubscribe chan string
}

func (m optionsMailer) SendWith(ctx context.Context, to, subject, body string, o mail.Options) error {
	m.unsubscribe <- o.ListUnsubscribe
	return m.Send(ctx, to, subject, body)
}

// An organization invitation is in the language the inviter chose when the
// invited person has not chosen one (mail_lang.go), with the link intact.
func TestMailLanguageOfInvitationFollowsInviter(t *testing.T) {
	mails := make(fakeMailer, 8)
	alice := newOrgAdmin(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	alice.ok("PUT", "/core/v4/organizations/name", J{"Name": "Acme"})
	alice.ok("PUT", "/core/v4/settings/locale", J{"Locale": "ar_SA"})
	alice.ok("POST", "/core/v4/members", J{"Name": "Ali", "MaxSpace": 1 << 20, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false,
		"Invitation": J{"Email": "ali@company.example", "Data": `{"Address":"ali@company.example","Revision":1}`, "Signature": "sig", "PrivateIntent": false}})
	m := mails.next(t)
	if m.subject != "دعوة للانضمام إلى «Acme» على Vault" || !strings.HasPrefix(m.body, "دعاك alice@") ||
		!strings.Contains(m.body, "يعمل الرابط لمدة 7 أيام. حسابك هو ali@company.example") {
		t.Fatalf("Arabic invitation: %+v", m)
	}
	joinToken(t, m) // the link is still there
}

// Reminders follow the server's language for members who never chose one,
// and each member's own choice over it.
func TestMailLanguageOfRemindersFollowsMember(t *testing.T) {
	mails := make(fakeMailer, 8)
	now := time.Now()
	var mu sync.Mutex
	alice, _ := newAliceWith(t, server.Config{Mailer: mails, PublicURL: "https://drive.example.com", Domain: "example.com", MailLanguage: "ar",
		Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	alice.ok("POST", "/core/v4/organizations/2fa/remind", nil)
	if m := mails.next(t); m.subject != "فعّل المصادقة الثنائية لحسابك على FSS" || !strings.Contains(m.body, "«الحساب وكلمة المرور»:\n\nhttps://account.example.com\n") {
		t.Fatalf("Arabic 2FA reminder: %+v", m)
	}
	alice.ok("PUT", "/core/v4/settings/locale", J{"Locale": "en_US"})
	alice.ok("POST", "/core/v4/organizations/members/without-recovery/remind", nil)
	if m := mails.next(t); m.subject != "Set up a way to recover your FSS account" {
		t.Fatalf("English recovery reminder for a member who chose English: %+v", m)
	}
}

// An activity digest to someone who chose Arabic is in Arabic, every line
// starting with an Arabic word so that it is laid out right to left, and
// carries the Activity page as its List-Unsubscribe address.
func TestActivityEmailInArabic(t *testing.T) {
	mails := optionsMailer{make(fakeMailer, 8), make(chan string, 8)}
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	alice, st, srv := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault", Domain: "example.test",
		PublicURL: "https://drive.vault.test", Now: clock})
	carol := &client{t: t, base: alice.base}
	for _, u := range []string{"alice@example.test", "carol@mail.test"} {
		name := strings.Split(u, "@")[0]
		if _, err := account.Create(st, account.Params{Name: name, Email: u, Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	for c, name := range map[*client]string{alice: "alice", carol: "carol"} {
		if status, res := c.login(name, "password "+name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	carol.ok("PUT", "/core/v4/settings/locale", J{"Locale": "ar_SA"})
	v, root := alice.bootstrap()
	carol.bootstrap()
	shared := alice.folder(v, root, "shared")
	inv := alice.invite(alice.newShare(v, shared), "carol@mail.test", 6)
	mails.next(t) // the invitation email, which has no options
	carol.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	carol.ok("PUT", "/drive/v2/activity/settings", J{"Types": []J{{"Type": "file_changed", "Stream": true, "Email": true}}, "EmailBatch": 3})
	if _, err := srv.SendActivityEmails(context.Background()); err != nil {
		t.Fatal(err)
	}
	alice.smallFile(v, shared, "report.pdf")
	alice.folder(v, shared, "plans")
	mu.Lock()
	now = now.Add(time.Minute) // the entries' own clock is the real one
	mu.Unlock()
	if n, err := srv.SendActivityEmails(context.Background()); err != nil || n != 1 {
		t.Fatalf("sent %d: %v", n, err)
	}
	m := mails.next(t)
	if m.to != "carol@mail.test" || m.subject != "نشاطان جديدان في مساحتك على Vault" {
		t.Fatalf("Arabic digest: %+v", m)
	}
	for _, want := range []string{"- قام alice (alice@example.test) برفع ملف (", "- قام alice (alice@example.test) بإنشاء مجلد (",
		"\n\nhttps://drive.vault.test/activity\n\n", "بتوقيت UTC)"} {
		if !strings.Contains(m.body, want) {
			t.Errorf("Arabic digest has no %q:\n%s", want, m.body)
		}
	}
	if strings.Contains(m.body, "report") || strings.Contains(m.body, "plans") {
		t.Errorf("an item name in the digest:\n%s", m.body)
	}
	select {
	case u := <-mails.unsubscribe:
		if u != "https://drive.vault.test/activity" {
			t.Errorf("List-Unsubscribe %q", u)
		}
	case <-time.After(5 * time.Second):
		t.Error("the digest was sent without options")
	}
}
