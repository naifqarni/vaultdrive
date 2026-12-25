package server_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Sharing invitations follow the recipient's language, else the sharer's,
// keeping the link, the item name the client sent and the sharer's note.
func TestShareInvitationEmailsInArabic(t *testing.T) {
	mails := make(fakeMailer, 4)
	alice, st, _ := newServerWith(t, server.Config{Mailer: mails, BrandName: "Vault", Domain: "example.test",
		PublicURL: "https://drive.vault.test"})
	for _, u := range []string{"alice@example.test", "carol@mail.test"} {
		name := strings.Split(u, "@")[0]
		if _, err := account.Create(st, account.Params{Name: name, Email: u, Password: []byte("password " + name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := alice.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	alice.ok("PUT", "/core/v4/settings/locale", J{"Locale": "ar_SA"})
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "shared")
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)["ID"]
	shareID := alice.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr, "RootLinkID": shared, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp", "Name": "s"})["Share"].(J)["ID"].(string)
	sp := "/drive/v2/shares/" + shareID

	// dave has no account: alice's Arabic.
	alice.ok("POST", sp+"/external-invitations", J{"ExternalInvitation": J{"InviterAddressID": addr, "InviteeEmail": "dave@mail.test",
		"Permissions": 4, "ExternalInvitationSignature": "sig"}, "EmailDetails": J{"Message": "تفضل", "ItemName": "الخطة"}})
	m := mails.next(t)
	if m.subject != "يريد alice@example.test مشاركة «الخطة» معك" || !strings.HasPrefix(m.body, "يريد alice@example.test مشاركة «الخطة» معك على Vault") ||
		!strings.Contains(m.body, "\n\nhttps://account.vault.test/drive/signup?email=dave%40mail.test\n\n") || !strings.Contains(m.body, "> تفضل") {
		t.Fatalf("Arabic external invitation: %+v", m)
	}

	// carol chose English: her own choice wins over alice's.
	carol := &client{t: t, base: alice.base}
	if status, res := carol.login("carol", "password carol"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	carol.ok("PUT", "/core/v4/settings/locale", J{"Locale": "en_GB"})
	kp := base64.StdEncoding.EncodeToString([]byte("kp"))
	inv := alice.ok("POST", sp+"/invitations", J{"Invitation": J{"InviterEmail": "alice@example.test", "InviteeEmail": "carol@mail.test",
		"Permissions": 4, "KeyPacket": kp, "KeyPacketSignature": "kps"}})["Invitation"].(J)
	if m := mails.next(t); m.subject != "alice@example.test shared an item with you" || !strings.Contains(m.body, "https://drive.vault.test/shared-with-me") {
		t.Fatalf("English invitation for carol: %+v", m)
	}
	carol.ok("PUT", "/core/v4/settings/locale", J{"Locale": "ar_SA"})
	alice.ok("POST", sp+"/invitations/"+inv["InvitationID"].(string)+"/sendemail", nil)
	if m := mails.next(t); m.subject != "شارك alice@example.test عنصرًا معك" || !strings.Contains(m.body, "\n\nhttps://drive.vault.test/shared-with-me\n\n") {
		t.Fatalf("Arabic invitation for carol: %+v", m)
	}
}

// A sign-up code on an Arabic server is in Arabic, and its subject still
// ends with the code, which the operator panel hides.
func TestSignupCodeEmailInArabic(t *testing.T) {
	mails := make(fakeMailer, 8)
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Mailer: mails, Domain: "drive.test", BrandName: "Vault", MailLanguage: "ar"})
	c.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "carol@mail.test"}})
	m := mails.next(t)
	code6 := sixDigits.FindString(m.subject)
	if !strings.HasPrefix(m.subject, "رمز التحقق الخاص بك من Vault: ") || code6 == "" || !strings.HasSuffix(m.subject, ": "+code6) ||
		!strings.Contains(m.body, "    "+code6+"\n") || !strings.HasPrefix(m.body, "رمز التحقق الخاص بك هو:") {
		t.Fatalf("Arabic sign-up code: %+v", m)
	}
}
