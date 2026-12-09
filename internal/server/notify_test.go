package server_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

type sentMail struct{ to, subject, body string }

type fakeMailer chan sentMail

func (f fakeMailer) Send(_ context.Context, to, subject, body string) error {
	f <- sentMail{to, subject, body}
	return nil
}

func (f fakeMailer) next(t *testing.T) sentMail {
	t.Helper()
	select {
	case m := <-f:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no email sent")
		return sentMail{}
	}
}

func (f fakeMailer) none(t *testing.T) {
	t.Helper()
	select {
	case m := <-f:
		t.Fatalf("unexpected email to %s: %s", m.to, m.subject)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestInvitationEmails(t *testing.T) {
	mails := make(fakeMailer, 4)
	alice, st, _ := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault", Domain: "example.test",
		PublicURL: "https://drive.vault.test"})
	for _, u := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: u, Email: u + "@example.test", Password: []byte("password " + u), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	// carol signed up with her own email address, which receives mail.
	if _, err := account.Create(st, account.Params{Name: "carol", Email: "carol@mail.test", Password: []byte("password carol"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "shared")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "s"})["Share"].(J)["ID"].(string)
	sp := "/drive/v2/shares/" + shareID
	kp := base64.StdEncoding.EncodeToString([]byte("kp"))

	// Someone without an account gets a sign-up link on the account app.
	ext := alice.ok("POST", sp+"/external-invitations", J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": "dave@mail.test",
		"Permissions": 4, "ExternalInvitationSignature": "sig"}, "EmailDetails": J{"Message": "for you", "ItemName": "Plans"}})["ExternalInvitation"].(J)
	m := mails.next(t)
	if m.to != "dave@mail.test" || !strings.Contains(m.subject, `"Plans"`) ||
		!strings.Contains(m.body, "https://account.vault.test/drive/signup?email=dave%40mail.test") ||
		!strings.Contains(m.body, "> for you") || !strings.Contains(m.body, "on Vault") {
		t.Fatalf("external invitation email: %+v", m)
	}
	alice.ok("POST", sp+"/external-invitations/"+ext["ExternalInvitationID"].(string)+"/sendemail", nil)
	if m := mails.next(t); m.to != "dave@mail.test" {
		t.Fatalf("resent: %+v", m)
	}

	// Someone with an account and a real address gets a link to the drive app.
	inv := alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "carol@mail.test",
		"Permissions": 4, "KeyPacket": kp, "KeyPacketSignature": "kps"}})["Invitation"].(J)
	m = mails.next(t)
	if m.to != "carol@mail.test" || !strings.Contains(m.body, "https://drive.vault.test/shared-with-me") || !strings.Contains(m.subject, "an item") {
		t.Fatalf("invitation email: %+v", m)
	}
	alice.ok("POST", sp+"/invitations/"+inv["InvitationID"].(string)+"/sendemail", nil)
	if m := mails.next(t); m.to != "carol@mail.test" {
		t.Fatalf("resent: %+v", m)
	}

	// Addresses on the server's own domain receive no mail.
	alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "bob@example.test",
		"Permissions": 4, "KeyPacket": kp, "KeyPacketSignature": "kps"}})
	mails.none(t)
}
