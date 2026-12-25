package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// TestPublicLinkEmailCodeDailyCaps: over 24 hours, kept in the database, a
// listed address is mailed at most 10 codes and may type 15 wrong ones, and
// a link takes 200 code requests and 50 wrong codes, after which it takes no
// code until the window ends or its owner saves the list again; the owner is
// mailed once (security review 2026-12-25, F7; public_email.go).
func TestPublicLinkEmailCodeDailyCaps(t *testing.T) {
	mails := make(fakeMailer, 16)
	clock := &testClock{t: time.Now()}
	alice, st, _ := newServerWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault", Now: clock.Now})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	if status, res := alice.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	v, root := alice.bootstrap()
	_, urlID, token := newPublicURL(t, alice, v, alice.folder(v, root, "restricted"), "abcdefghijkl")
	ep := "/drive/urls/" + token
	list := []string{"bob@mail.test", "carol@mail.test", "dan@mail.test"}
	alice.ok("PUT", ep+"/emails", J{"Emails": list})
	anon := &client{t: t, base: alice.base}
	db := st.SystemQ("test")
	set := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := func() int64 { return clock.Now().Unix() }
	audit := func(action, detail string) int {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action=? AND target LIKE ?`, action, "%urlID="+urlID+"%"+detail+"%").Scan(&n)
		return n
	}
	codeFor := func(email string) string {
		t.Helper()
		anon.ok("POST", ep+"/email-code", J{"Email": email})
		m := mails.next(t)
		c := sixDigits.FindString(m.subject)
		if m.to != email || c == "" {
			t.Fatalf("code email: %+v", m)
		}
		return c
	}
	wrongFor := func(c string) string {
		if c == "000000" {
			return "111111"
		}
		return "000000"
	}

	// Codes mailed to one address: the 10th today goes out, the 11th gets
	// the same answer and no mail. A day later it starts over.
	set(`UPDATE share_url_emails SET code_sends=9, code_window=? WHERE share_url_id=? AND email='bob@mail.test'`, now(), urlID)
	codeFor("bob@mail.test")
	if res := anon.ok("POST", ep+"/email-code", J{"Email": "bob@mail.test"}); res["ExpiresIn"].(float64) != 600 {
		t.Fatalf("answer past the daily codes: %v", res)
	}
	noMail(t, mails)
	if audit("drive.public_link_code_refused", "reason=address_daily") != 1 {
		t.Fatal("the dropped code is not audited")
	}
	clock.add(25 * time.Hour)
	bobCode := codeFor("bob@mail.test")

	// Wrong codes for one address, across its codes: past the 15th, its
	// right code no longer opens the link, and the answer is the usual one.
	set(`UPDATE share_url_emails SET code_fails=14, code_window=? WHERE share_url_id=? AND email='bob@mail.test'`, now(), urlID)
	anon.refused("POST", ep+"/email-code/verify", J{"Email": "bob@mail.test", "Code": wrongFor(bobCode)}, 422, 2001)
	anon.refused("POST", ep+"/email-code/verify", J{"Email": "bob@mail.test", "Code": bobCode}, 422, 2001)
	// Another listed address is not affected.
	carolCode := codeFor("carol@mail.test")
	if status, res := anon.call("POST", ep+"/email-code/verify", J{"Email": "carol@mail.test", "Code": carolCode}); status != 200 {
		t.Fatalf("carol's code: %d %v", status, res)
	}

	// The link's code requests, listed addresses or not.
	set(`UPDATE share_urls SET code_sends=200, code_window=? WHERE id=?`, now(), urlID)
	anon.refused("POST", ep+"/email-code", J{"Email": "dan@mail.test"}, 422, 2028)
	anon.refused("POST", ep+"/email-code", J{"Email": "nobody@mail.test"}, 422, 2028)
	noMail(t, mails)
	set(`UPDATE share_urls SET code_sends=0 WHERE id=?`, urlID)

	// The link's wrong codes, for any address: the 50th locks it, the owner
	// is mailed once, and from then on even a right code is refused.
	danCode := codeFor("dan@mail.test")
	set(`UPDATE share_urls SET code_fails=48, code_window=? WHERE id=?`, now(), urlID)
	anon.refused("POST", ep+"/email-code/verify", J{"Email": "nobody@mail.test", "Code": "123456"}, 422, 2001)
	anon.refused("POST", ep+"/email-code/verify", J{"Email": "dan@mail.test", "Code": wrongFor(danCode)}, 422, 2028)
	m := mails.next(t)
	if m.to != "alice@example.test" || !strings.Contains(m.subject, "locked") || strings.Contains(m.body, token) {
		t.Fatalf("owner notice: %+v", m)
	}
	if audit("drive.public_link_code_locked", "fails=50") != 1 {
		t.Fatal("the lock is not audited")
	}
	status, res := anon.call("POST", ep+"/email-code/verify", J{"Email": "dan@mail.test", "Code": danCode})
	if status != 422 || code(res) != 2028 || !strings.Contains(res["Error"].(string), "share it again") {
		t.Fatalf("a right code on a locked link: %d %v", status, res)
	}
	noMail(t, mails)

	// Saving the list again opens it.
	alice.ok("PUT", ep+"/emails", J{"Emails": list})
	danCode = codeFor("dan@mail.test")
	if status, res := anon.call("POST", ep+"/email-code/verify", J{"Email": "dan@mail.test", "Code": danCode}); status != 200 {
		t.Fatalf("after the owner saved the list: %d %v", status, res)
	}

	// So does the end of the window.
	set(`UPDATE share_urls SET code_fails=50, code_window=? WHERE id=?`, now(), urlID)
	anon.refused("POST", ep+"/email-code/verify", J{"Email": "dan@mail.test", "Code": "123456"}, 422, 2028)
	clock.add(25 * time.Hour)
	anon.refused("POST", ep+"/email-code/verify", J{"Email": "dan@mail.test", "Code": "123456"}, 422, 2001)
	var fails int
	db.QueryRow(`SELECT code_fails FROM share_urls WHERE id=?`, urlID).Scan(&fails)
	if fails != 1 {
		t.Fatalf("wrong codes after the window ended: %d, want 1", fails)
	}
}
