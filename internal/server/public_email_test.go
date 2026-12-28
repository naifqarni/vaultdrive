package server_test

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/srpmod"
)

// newPublicURL shares folder and makes a public link on it with password.
func newPublicURL(t *testing.T, c *client, v, folder, password string) (shareID, urlID, token string) {
	t.Helper()
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	shareID = c.ok("POST", "/drive/volumes/"+v+"/shares", J{"AddressID": addr["ID"], "RootLinkID": folder, "ShareKey": "sk",
		"SharePassphrase": "sp", "SharePassphraseSignature": "sps", "PassphraseKeyPacket": "pkp", "NameKeyPacket": "nkp",
		"Name": "New Share"})["Share"].(J)["ID"].(string)
	salt := make([]byte, 10)
	rand.Read(salt)
	vauth, err := srp.NewAuthForVerifier([]byte(password), srpmod.Signed, salt)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := vauth.GenerateVerifier(2048)
	if err != nil {
		t.Fatal(err)
	}
	url := c.ok("POST", "/drive/shares/"+shareID+"/urls", J{"CreatorEmail": addr["Email"], "Permissions": 4, "Flags": 2,
		"UrlPasswordSalt": base64.StdEncoding.EncodeToString(salt), "SharePasswordSalt": "c2FsdA==",
		"SRPVerifier": base64.StdEncoding.EncodeToString(verifier), "SRPModulusID": srpmod.ID,
		"SharePassphraseKeyPacket": "kp", "Password": "encrypted-password"})["ShareURL"].(J)
	return shareID, url["ShareURLID"].(string), url["Token"].(string)
}

// publicLoginWith is publicLogin with extra headers on both calls.
func publicLoginWith(c *client, token, password string, h map[string]string) (int, J) {
	c.t.Helper()
	status, _, info, _ := c.callJSON("GET", "/drive/urls/"+token+"/info", nil, h)
	if status != 200 {
		return status, info
	}
	auth, err := srp.NewAuth(int(info["Version"].(float64)), "", []byte(password), info["UrlPasswordSalt"].(string),
		info["Modulus"].(string), info["ServerEphemeral"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	proofs, err := auth.GenerateProofs(2048)
	if err != nil {
		c.t.Fatal(err)
	}
	status, _, res, _ := c.callJSON("POST", "/drive/urls/"+token+"/auth", J{"SRPSession": info["SRPSession"],
		"ClientEphemeral": base64.StdEncoding.EncodeToString(proofs.ClientEphemeral),
		"ClientProof":     base64.StdEncoding.EncodeToString(proofs.ClientProof)}, h)
	if status == 200 {
		c.uid, c.tok = res["UID"].(string), res["AccessToken"].(string)
	}
	return status, res
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (k *testClock) Now() time.Time { k.mu.Lock(); defer k.mu.Unlock(); return k.t }
func (k *testClock) add(d time.Duration) {
	k.mu.Lock()
	k.t = k.t.Add(d)
	k.mu.Unlock()
}

func noMail(t *testing.T, mails fakeMailer) {
	t.Helper()
	select {
	case m := <-mails:
		t.Fatalf("unexpected email to %s: %q", m.to, m.subject)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestPublicLinkEmailCodes: a public link restricted to email addresses
// opens only after a code sent to one of them is verified
// (internal/server/public_email.go).
func TestPublicLinkEmailCodes(t *testing.T) {
	mails := make(fakeMailer, 16)
	clock := &testClock{t: time.Now()}
	alice, st, _ := newServerWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault", Now: clock.Now})
	for _, p := range []account.Params{
		{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20},
		{Name: "dave", Email: "dave@example.test", Password: []byte("password dave"), MaxSpace: 1 << 20},
		{Name: "erin", Email: "Erin@mail.test", Password: []byte("password erin"), MaxSpace: 1 << 20},
	} {
		if _, err := account.Create(st, p); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	shared := alice.folder(v, root, "restricted")
	const password = "abcdefghijkl"
	shareID, urlID, token := newPublicURL(t, alice, v, shared, password)
	ep := "/drive/urls/" + token + "/emails"
	audit := func(action string) int {
		var n int
		st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action=? AND target COLLATE "C" ILIKE ?`, action, "%urlID="+urlID+"%").Scan(&n)
		return n
	}

	// The owner reads and sets the list; addresses are trimmed and lowered.
	if res := alice.ok("GET", ep, nil); len(res["Emails"].([]any)) != 0 || res["Available"] != true {
		t.Fatalf("emails at first: %v", res)
	}
	anon := &client{t: t, base: alice.base}
	if res := anon.ok("GET", "/drive/urls/"+token+"/email-code", nil); res["EmailCodeRequired"] != false {
		t.Fatalf("status of an open link: %v", res)
	}
	alice.refused("PUT", ep, J{"Emails": []string{"not an address"}}, 422, 2001)
	res := alice.ok("PUT", ep, J{"Emails": []string{" Bob@Mail.test", "carol@mail.test", "bob@mail.test", "erin@mail.test", "frank@mail.test"}})
	if got := res["Emails"].([]any); len(got) != 4 || got[0] != "bob@mail.test" {
		t.Fatalf("emails set: %v", got)
	}

	// A visitor without a grant learns nothing about the link.
	if res := anon.ok("GET", "/drive/urls/"+token+"/email-code", nil); res["EmailCodeRequired"] != true || res["Verified"] != false {
		t.Fatalf("status of a restricted link: %v", res)
	}
	if status, res := anon.call("GET", "/drive/urls/"+token+"/info", nil); status != 422 || code(res) != 200700 ||
		res["Details"].(J)["EmailCodeRequired"] != true {
		t.Fatalf("info without a grant: %d %v", status, res)
	}
	anon.refused("POST", "/drive/urls/"+token+"/auth", J{"SRPSession": "x", "ClientEphemeral": "", "ClientProof": ""}, 422, 200700)

	// An address not on the list gets the same answer, but no email.
	if res := anon.ok("POST", "/drive/urls/"+token+"/email-code", J{"Email": "mallory@mail.test"}); res["ExpiresIn"].(float64) != 600 {
		t.Fatalf("code answer: %v", res)
	}
	noMail(t, mails)
	if audit("drive.public_link_code_refused") != 1 {
		t.Fatal("refused code request not audited")
	}
	anon.refused("POST", "/drive/urls/"+token+"/email-code", J{"Email": "nope"}, 422, 2001)

	// A listed address gets a code; a wrong code fails, the right one grants.
	anon.ok("POST", "/drive/urls/"+token+"/email-code", J{"Email": "BOB@mail.test"})
	m := mails.next(t)
	bobCode := sixDigits.FindString(m.subject)
	if m.to != "bob@mail.test" || bobCode == "" || !strings.Contains(m.body, bobCode) || !strings.Contains(m.subject, "Vault") {
		t.Fatalf("code email: %+v", m)
	}
	if audit("drive.public_link_code_sent") != 1 {
		t.Fatal("code send not audited")
	}
	wrong := "000000"
	if bobCode == wrong {
		wrong = "111111"
	}
	anon.refused("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "bob@mail.test", "Code": wrong}, 422, 2001)
	anon.refused("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "carol@mail.test", "Code": bobCode}, 422, 2001)
	status, hdr, res, _ := anon.callJSON("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "bob@mail.test", "Code": bobCode}, nil)
	if status != 200 || res["Email"] != "bob@mail.test" {
		t.Fatalf("verify: %d %v", status, res)
	}
	grant := res["VerificationToken"].(string)
	if _, _, res, _ := anon.callJSON("GET", "/drive/urls/"+token+"/email-code", nil, map[string]string{"x-vd-link-verification": grant}); res["Verified"] != true {
		t.Fatalf("status with a grant: %v", res)
	}
	if ck := hdr.Get("Set-Cookie"); !strings.HasPrefix(ck, "vd-link-"+token+"="+grant) || !strings.Contains(ck, "HttpOnly") {
		t.Fatalf("grant cookie: %q", ck)
	}
	if audit("drive.public_link_code_verified") != 1 || audit("drive.public_link_code_failed") != 2 {
		t.Fatal("verification not audited")
	}
	// A code is spent by its use.
	anon.refused("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "bob@mail.test", "Code": bobCode}, 422, 2001)

	// With the grant, in the header or the cookie, the link opens as usual.
	bob := &client{t: t, base: alice.base}
	if status, res := publicLoginWith(bob, token, password, map[string]string{"x-vd-link-verification": grant}); status != 200 ||
		res["Share"].(J)["LinkID"] != shared {
		t.Fatalf("public auth with grant: %d %v", status, res)
	}
	bob.ok("GET", "/drive/unauth/v2/volumes/"+v+"/folders/"+shared+"/children", nil)
	bob.ok("GET", "/drive/urls/"+token, nil)
	cookie := &client{t: t, base: alice.base}
	if status, res := publicLoginWith(cookie, token, password, map[string]string{"Cookie": "vd-link-" + token + "=" + grant}); status != 200 {
		t.Fatalf("public auth with grant cookie: %d %v", status, res)
	}
	// The watermark routes follow the restriction: nothing for a visitor
	// without a grant (no policy, no entry in the owner's audit log); the
	// grant, or the link session opened with it, passes.
	wm := "/drive/urls/" + token + "/watermark"
	anon.refused("GET", wm, nil, 422, 200700)
	anon.refused("POST", wm+"/events", J{"Action": "download"}, 422, 200700)
	var views int
	st.DB.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action IN ('drive.file_view','drive.file_download','drive.file_print')`).Scan(&views)
	if views != 0 {
		t.Fatalf("a visitor without a grant wrote %d audit entries", views)
	}
	bob.ok("GET", wm, nil)
	bob.ok("POST", wm+"/events", J{"Action": "view"})
	if status, _, res, _ := anon.callJSON("GET", wm, nil, map[string]string{"x-vd-link-verification": grant}); status != 200 {
		t.Fatalf("watermark with a grant: %d %v", status, res)
	}

	// A grant is for one link only, and a made-up one is no grant.
	if status, res := publicLoginWith(&client{t: t, base: alice.base}, token, password,
		map[string]string{"x-vd-link-verification": "forged"}); status != 422 || code(res) != 200700 {
		t.Fatalf("forged grant: %d %v", status, res)
	}

	// Signed-in users: the owner and users with a listed address pass;
	// anyone else needs a code too, even through the token routes.
	alice.ok("GET", "/drive/urls/"+token, nil)
	dave := &client{t: t, base: alice.base}
	if status, res := dave.login("dave", "password dave"); status != 200 {
		t.Fatalf("dave login: %v", res)
	}
	dave.refused("GET", "/drive/urls/"+token, nil, 422, 200700)
	dave.refused("GET", "/drive/urls/"+token+"/info", nil, 422, 200700)
	dave.refused("POST", "/drive/urls/"+token+"/links/fetch_metadata", J{"LinkIDs": []string{shared}}, 422, 200700)
	dave.refused("GET", "/drive/urls/"+token+"/links/"+shared+"/path", nil, 422, 200700)
	erin := &client{t: t, base: alice.base}
	if status, res := erin.login("erin", "password erin"); status != 200 {
		t.Fatalf("erin login: %v", res)
	}
	erin.ok("GET", "/drive/urls/"+token, nil)
	erin.ok("GET", "/drive/urls/"+token+"/info", nil)
	// An organization admin (dave, of his own organization) may not give his
	// own account an outside address: he would claim frank's mail and what
	// is shared with it. Turning that off takes his password.
	dave.refused("POST", "/core/v4/members/me/addresses", J{"Local": "frank", "Domain": "mail.test"}, 422, 2011)
	if res := dave.ok("GET", "/core/v4/organizations/settings", nil); res["SelfOutsideAddressesDisabled"] != true {
		t.Fatalf("settings: %v", res)
	}
	dave.refused("PUT", "/core/v4/organizations/settings", J{"SelfOutsideAddressesDisabled": false}, 403, 9101)
	dave.ok("PUT", "/core/v4/users/unlock", dave.proof("password dave"))
	dave.ok("PUT", "/core/v4/organizations/settings", J{"SelfOutsideAddressesDisabled": false})
	// Even then the address, attached without proving the mailbox is his,
	// does not stand in for the mailbox: he still needs a code,
	dave.ok("POST", "/core/v4/members/me/addresses", J{"Local": "frank", "Domain": "mail.test"})
	dave.refused("GET", "/drive/urls/"+token, nil, 422, 200700)
	dave.refused("GET", "/drive/urls/"+token+"/info", nil, 422, 200700)
	// and no one outside his organization reaches him at it: sharing with
	// frank@mail.test means frank.
	alice.refused("POST", "/drive/v2/shares/"+shareID+"/invitations", inviteBody("alice@example.test", "frank@mail.test", 4), 422, 2501)

	// A code expires after 10 minutes.
	anon.ok("POST", "/drive/urls/"+token+"/email-code", J{"Email": "carol@mail.test"})
	carolCode := sixDigits.FindString(mails.next(t).subject)
	clock.add(11 * time.Minute)
	anon.refused("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "carol@mail.test", "Code": carolCode}, 422, 2001)

	// Five wrong tries burn a code.
	anon.ok("POST", "/drive/urls/"+token+"/email-code", J{"Email": "carol@mail.test"})
	carolCode = sixDigits.FindString(mails.next(t).subject)
	wrong = "000000"
	if carolCode == wrong {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		anon.refused("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "carol@mail.test", "Code": wrong}, 422, 2001)
	}
	anon.refused("POST", "/drive/urls/"+token+"/email-code/verify", J{"Email": "carol@mail.test", "Code": carolCode}, 422, 2001)

	// One address gets at most five codes in a while.
	for i := 0; i < 5; i++ {
		anon.ok("POST", "/drive/urls/"+token+"/email-code", J{"Email": "frank@mail.test"})
		mails.next(t)
	}
	anon.refused("POST", "/drive/urls/"+token+"/email-code", J{"Email": "frank@mail.test"}, 422, 2028)

	// Taking bob off the list closes his session and voids his grant.
	alice.ok("PUT", ep, J{"Emails": []string{"carol@mail.test"}})
	bob.refused("GET", "/drive/unauth/v2/volumes/"+v+"/folders/"+shared+"/children", nil, 422, 2501)
	if status, res := publicLoginWith(&client{t: t, base: alice.base}, token, password,
		map[string]string{"x-vd-link-verification": grant}); status != 422 || code(res) != 200700 {
		t.Fatalf("grant of a removed address: %d %v", status, res)
	}
	var n int
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action='drive.public_link_emails_change' AND actor_user<>''`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("owner changes audited: %d %v", n, err)
	}

	// Lifting the restriction opens the link to anyone with the password.
	alice.ok("PUT", ep, J{"Emails": []string{}})
	anon.refused("POST", "/drive/urls/"+token+"/email-code", J{"Email": "carol@mail.test"}, 422, 2011)
	if status, res := publicLogin(&client{t: t, base: alice.base}, token, password); status != 200 {
		t.Fatalf("public auth after lifting: %d %v", status, res)
	}

	// Others cannot read or change the list; deleting the link drops it.
	dave.refused("GET", ep, nil, 422, 2501)
	dave.refused("PUT", ep, J{"Emails": []string{"dave@example.test"}}, 422, 2501)
	anon.refused("GET", ep, nil, 401, 401)
	alice.ok("PUT", ep, J{"Emails": []string{"carol@mail.test"}})
	alice.ok("DELETE", "/drive/shares/"+shareID+"/urls/"+urlID, nil)
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM share_url_emails WHERE share_url_id=?`, urlID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("restriction left after delete: %d %v", n, err)
	}
	// So does unsharing the item, which takes its links with it: the list
	// goes before the link, since row-level security reaches it through
	// the link.
	shareID2, urlID2, token2 := newPublicURL(t, alice, v, alice.folder(v, root, "unshared"), password)
	alice.ok("PUT", "/drive/urls/"+token2+"/emails", J{"Emails": []string{"carol@mail.test"}})
	alice.ok("DELETE", "/drive/shares/"+shareID2+"?Force=1", nil)
	if err := st.SystemQ("test").QueryRow(`SELECT COUNT(*) FROM share_url_emails WHERE share_url_id=?`, urlID2).Scan(&n); err != nil || n != 0 {
		t.Fatalf("restriction left after unsharing: %d %v", n, err)
	}
}

// Without a mail server, links cannot be restricted: no code could arrive.
func TestPublicLinkEmailCodesNeedMailer(t *testing.T) {
	alice, v, root := setup(t)
	_, _, token := newPublicURL(t, alice, v, alice.folder(v, root, "f"), "abcdefghijkl")
	ep := "/drive/urls/" + token + "/emails"
	if res := alice.ok("GET", ep, nil); res["Available"] != false {
		t.Fatalf("available without a mailer: %v", res)
	}
	alice.refused("PUT", ep, J{"Emails": []string{"bob@mail.test"}}, 422, 2011)
	alice.ok("PUT", ep, J{"Emails": []string{}})
	(&client{t: t, base: alice.base}).ok("GET", "/drive/urls/"+token+"/info", nil)
}
