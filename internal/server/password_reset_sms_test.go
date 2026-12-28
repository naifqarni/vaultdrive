package server_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// fakeSMS is a text message provider that keeps what it is asked to send.
type fakeSMS chan sentSMS

type sentSMS struct{ to, text string }

func (f fakeSMS) Send(_ context.Context, to, text string) error {
	f <- sentSMS{to, text}
	return nil
}

func (f fakeSMS) next(t *testing.T) sentSMS {
	t.Helper()
	select {
	case m := <-f:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no text message sent")
		return sentSMS{}
	}
}

func (f fakeSMS) none(t *testing.T) {
	t.Helper()
	select {
	case m := <-f:
		t.Fatalf("unexpected text message to %s: %s", m.to, m.text)
	case <-time.After(200 * time.Millisecond):
	}
}

const alicePhone = "+966501234567"

var (
	smsResetCodeRE = regexp.MustCompile(`reset code is (\d{8})\.`)
	smsPhoneCodeRE = regexp.MustCompile(`recovery phone is (\d{6})\.`)
)

func smsServer(t *testing.T, cfg server.Config) (*client, *client, fakeMailer, fakeSMS, *store.Store) {
	t.Helper()
	mails, texts := make(fakeMailer, 16), make(fakeSMS, 16)
	cfg.Mailer, cfg.SMS, cfg.Domain, cfg.BrandName = mails, texts, "example.test", "Vault"
	c, st := newAliceWith(t, cfg)
	return c, &client{t: t, base: c.base}, mails, texts, st
}

// verifyAlicePhone gives alice a verified recovery phone, as the web
// client does: the number, then 9001 on verify/phone, a code by text
// message, and verify/phone again with the code.
func verifyAlicePhone(t *testing.T, c *client, texts fakeSMS) {
	t.Helper()
	st := c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": "+966 50 123 4567"}, c.proof("correct horse")))["UserSettings"].(J)
	if p := st["Phone"].(J); p["Value"] != alicePhone || p["Status"] != 0.0 {
		t.Fatalf("phone: %v", p)
	}
	status, _, res, _ := c.callJSON("POST", "/core/v4/verify/phone", nil, nil)
	if status != 422 || code(res) != 9001 || fmt.Sprint(res["Details"].(J)["HumanVerificationMethods"]) != "[sms]" {
		t.Fatalf("verify phone: %d %v", status, res)
	}
	c.ok("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}})
	m := texts.next(t)
	match := smsPhoneCodeRE.FindStringSubmatch(m.text)
	if m.to != alicePhone || match == nil {
		t.Fatalf("phone code: %+v", m)
	}
	hv := map[string]string{"x-pm-human-verification-token": alicePhone + ":000000", "x-pm-human-verification-token-type": "sms"}
	if status, _, res, _ := c.callJSON("POST", "/core/v4/verify/phone", nil, hv); status != 422 || code(res) != 12087 {
		t.Fatalf("wrong phone code: %d %v", status, res)
	}
	hv["x-pm-human-verification-token"] = alicePhone + ":" + match[1]
	if status, _, res, _ := c.callJSON("POST", "/core/v4/verify/phone", nil, hv); status != 200 || res["UserSettings"].(J)["Phone"].(J)["Status"] != 1.0 {
		t.Fatalf("verify phone: %d %v", status, res)
	}
	// Spent.
	if status, _, _, _ := c.callJSON("POST", "/core/v4/verify/phone", nil, hv); status != 200 {
		t.Fatalf("verified phone again: %d", status)
	}
}

// smsResetReady gives alice a verified recovery phone with "Allow recovery
// by phone" on.
func smsResetReady(t *testing.T, c *client, texts fakeSMS) {
	t.Helper()
	verifyAlicePhone(t, c, texts)
	c.ok("PUT", "/core/v4/users/lock", nil)
	c.refused("PUT", "/core/v4/settings/phone/reset", J{"Reset": 1}, 403, 9101)
	st := c.ok("PUT", "/core/v4/settings/phone/reset", merge(J{"Reset": 1}, c.proof("correct horse")))["UserSettings"].(J)
	if p := st["Phone"].(J); p["Reset"] != 1.0 || p["VDResetAvailable"] != true {
		t.Fatalf("phone: %v", p)
	}
}

func smsResetCode(t *testing.T, texts fakeSMS) string {
	t.Helper()
	m := texts.next(t)
	match := smsResetCodeRE.FindStringSubmatch(m.text)
	if m.to != alicePhone || match == nil {
		t.Fatalf("reset text: %+v", m)
	}
	return match[1]
}

func TestPasswordResetBySMS(t *testing.T) {
	c, anon, mails, texts, st := smsServer(t, server.Config{SMSReset: true})
	methods := func(name string) string {
		t.Helper()
		m := anon.ok("GET", "/core/v4/users/reset?Username="+name, nil)
		delete(m, "Code")
		return fmt.Sprint(m)
	}
	nobody := methods("nobody")
	if m := methods("alice"); m != nobody || !strings.Contains(m, "Methods:[sms mnemonic]") || !strings.Contains(m, "Phone: ") {
		t.Fatalf("methods: %v %v", m, nobody)
	}
	// Not before the owner turns it on.
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
	texts.none(t)

	smsResetReady(t, c, texts)
	if m := methods("alice@example.test"); m != nobody {
		t.Fatalf("methods: %v %v", m, nobody)
	}
	// Unknown accounts, other numbers, and email (off here) get nothing.
	anon.ok("POST", "/core/v4/reset", J{"Username": "nobody", "Method": "phone"})
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone", "Phone": "+971501234567"})
	texts.none(t)
	anon.refused("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"}, 422, 2011)

	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone", "Phone": "00966501234567"})
	code := smsResetCode(t, texts)
	anon.refused("GET", "/core/v4/reset/alice/00000000", nil, 422, 2001)
	anon.refused("GET", "/core/v4/reset/nobody/"+code, nil, 422, 2001)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	if fmt.Sprint(info["Methods"]) != "[sms]" || len(info["UserKeys"].([]any)) != 1 {
		t.Fatalf("reset info: %v", info)
	}
	body, newKey := newResetKeys(t, anon, info, "new password")
	anon.refused("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": "12345678"}), 422, 2001)
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	anon.refused("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}), 422, 2001)

	// Everyone is signed out, the phone is told, and no recovery email was
	// set, so no mail.
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("old session after the reset: %d", status)
	}
	if m := texts.next(t); m.to != alicePhone || !strings.Contains(m.text, "was reset") {
		t.Fatalf("notice: %+v", m)
	}
	mails.none(t)
	var action string
	if err := st.SystemQ("test").QueryRow(`SELECT action FROM audit_events WHERE action COLLATE "C" ILIKE 'account.password_reset%'`).Scan(&action); err != nil || action != "account.password_reset_sms" {
		t.Fatalf("audit: %q %v", action, err)
	}

	if status, res := c.login("alice", "new password"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	if k, err := c.unlockUserKey("new password"); err != nil || k.GetFingerprint() != newKey.GetFingerprint() {
		t.Fatalf("new key: %v", err)
	}
}

// After a reset by text message the verified recovery email is told; the
// second factor stays on.
func TestPasswordResetBySMSNoticeAndSecondFactor(t *testing.T) {
	c, anon, mails, texts, _ := smsServer(t, server.Config{SMSReset: true})
	c.ok("PUT", "/core/v4/settings/email", merge(J{"Email": "alice@recovery.test"}, c.proof("correct horse")))
	c.ok("POST", "/core/v4/verify/send", J{"Type": "recovery_email"})
	token := verifyLink.FindStringSubmatch(mails.next(t).body)[1]
	anon.ok("POST", "/core/v4/verify/validate", J{"JWT": token})
	smsResetReady(t, c, texts)
	enableTOTPWith(t, c, "correct horse", totpStep())

	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
	code := smsResetCode(t, texts)
	info := anon.ok("GET", "/core/v4/reset/alice/"+code, nil)
	body, _ := newResetKeys(t, anon, info, "new password")
	anon.ok("POST", "/core/v4/keys/reset", merge(body, J{"Username": "alice", "Token": code}))
	if m := mails.next(t); m.to != "alice@recovery.test" || m.subject != "Your Vault password was reset" || !strings.Contains(m.body, "text message") {
		t.Fatalf("mail: %+v", m)
	}
	texts.next(t)
	status, res := c.login("alice", "new password")
	if status != 200 || res["2FA"].(J)["Enabled"] == 0.0 {
		t.Fatalf("login after the reset: %d %v", status, res)
	}
	if st, _ := c.call("GET", "/core/v4/users", nil); st == 200 {
		t.Fatal("signed in without the second factor")
	}
}

func TestPasswordResetBySMSCodeTries(t *testing.T) {
	c, anon, _, texts, _ := smsServer(t, server.Config{SMSReset: true})
	smsResetReady(t, c, texts)
	anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
	code := smsResetCode(t, texts)
	for range 5 {
		anon.refused("GET", "/core/v4/reset/alice/99999999", nil, 422, 2001)
	}
	if status, _ := anon.call("GET", "/core/v4/reset/alice/"+code, nil); status == 200 {
		t.Fatal("the right code worked after five wrong ones")
	}
}

// Without a provider, or with the option off, nothing is sent and the
// switch is not offered.
func TestPasswordResetBySMSOff(t *testing.T) {
	t.Run("option off", func(t *testing.T) {
		c, anon, _, texts, _ := smsServer(t, server.Config{})
		anon.refused("GET", "/core/v4/users/reset?Username=alice", nil, 422, 2029)
		anon.refused("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"}, 422, 2011)
		// A number can be stored, but no code is sent to verify it: the
		// phone has no other use here.
		c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": alicePhone}, c.proof("correct horse")))
		c.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}}, 422, 2001)
		c.refused("POST", "/core/v4/verify/phone", nil, 422, 2011)
		texts.none(t)
		c.refused("PUT", "/core/v4/settings/phone/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
		if p := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J)["Phone"].(J); p["VDResetAvailable"] != false || p["Reset"] != 0.0 || p["Status"] != 0.0 {
			t.Fatalf("phone: %v", p)
		}
	})
	t.Run("no provider", func(t *testing.T) {
		c, _ := newAliceWith(t, server.Config{SMSReset: true, EmailReset: true, Mailer: make(fakeMailer, 4)})
		anon := &client{t: t, base: c.base}
		if m := anon.ok("GET", "/core/v4/users/reset?Username=alice", nil); fmt.Sprint(m["Methods"]) != "[email mnemonic]" {
			t.Fatalf("methods: %v", m)
		}
		anon.refused("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"}, 422, 2011)
		c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": alicePhone}, c.proof("correct horse")))
		c.refused("POST", "/core/v4/verify/phone", nil, 422, 2011)
		c.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}}, 422, 2001)
	})
}

func TestPasswordResetBySMSRefusals(t *testing.T) {
	exec := func(t *testing.T, st *store.Store, q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	setup := func(t *testing.T, cfg server.Config) (*client, *client, fakeSMS, *store.Store) {
		cfg.SMSReset = true
		c, anon, _, texts, st := smsServer(t, cfg)
		smsResetReady(t, c, texts)
		return c, anon, texts, st
	}

	t.Run("managed member", func(t *testing.T) {
		c, anon, texts, st := setup(t, server.Config{})
		c.ok("GET", "/core/v4/members/me", nil)
		exec(t, st, `UPDATE org_members SET private=0`)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		texts.none(t)
		if p := c.ok("PUT", "/core/v4/settings/phone/reset", J{"Reset": 0})["UserSettings"].(J)["Phone"].(J); p["VDResetAvailable"] != false {
			t.Fatalf("offered to a managed member: %v", p)
		}
		c.refused("PUT", "/core/v4/settings/phone/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
	})
	t.Run("organization admin", func(t *testing.T) {
		c, anon, texts, st := setup(t, server.Config{})
		c.ok("GET", "/core/v4/members/me", nil)
		exec(t, st, `UPDATE organizations SET private_key='key'`)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		texts.none(t)
	})
	t.Run("suspended", func(t *testing.T) {
		_, anon, texts, st := setup(t, server.Config{})
		exec(t, st, `UPDATE users SET suspended=1 WHERE name='alice'`)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		texts.none(t)
	})
	// A new number is unverified, turns the option off, and voids codes.
	t.Run("phone changed", func(t *testing.T) {
		c, anon, texts, _ := setup(t, server.Config{})
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		code := smsResetCode(t, texts)
		p := c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": "+966509999999"}, c.proof("correct horse")))["UserSettings"].(J)["Phone"].(J)
		if p["Status"] != 0.0 || p["Reset"] != 0.0 {
			t.Fatalf("phone: %v", p)
		}
		c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": alicePhone}, c.proof("correct horse")))
		anon.refused("GET", "/core/v4/reset/alice/"+code, nil, 422, 2001)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		texts.none(t)
	})
	t.Run("turned off and on", func(t *testing.T) {
		c, anon, texts, _ := setup(t, server.Config{})
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		code := smsResetCode(t, texts)
		c.ok("PUT", "/core/v4/settings/phone/reset", J{"Reset": 0})
		c.ok("PUT", "/core/v4/settings/phone/reset", merge(J{"Reset": 1}, c.proof("correct horse")))
		anon.refused("GET", "/core/v4/reset/alice/"+code, nil, 422, 2001)
	})
	// A code redeems only for the channel it was sent through: a newer code
	// by text message replaces one by email.
	t.Run("one channel", func(t *testing.T) {
		_, anon, texts, _ := setup(t, server.Config{EmailReset: true})
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		first := smsResetCode(t, texts)
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		second := smsResetCode(t, texts)
		anon.refused("GET", "/core/v4/reset/alice/"+first, nil, 422, 2001)
		anon.ok("GET", "/core/v4/reset/alice/"+second, nil)
		// The email channel has no address for alice: its request leaves
		// the text message's code alone.
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "email"})
		anon.ok("GET", "/core/v4/reset/alice/"+second, nil)
	})
	t.Run("account limit hides", func(t *testing.T) {
		_, anon, texts, _ := setup(t, server.Config{})
		for range 3 {
			anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
			texts.next(t)
		}
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice@example.test", "Method": "phone"})
		texts.none(t)
	})
	// The whole server's hourly cap: past it nothing is sent, with the same
	// answer as for any username. Verification codes have their own budget.
	t.Run("hourly cap", func(t *testing.T) {
		_, anon, texts, _ := setup(t, server.Config{SMSMaxPerHour: 2})
		for range 2 {
			anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
			texts.next(t)
		}
		anon.ok("POST", "/core/v4/reset", J{"Username": "alice", "Method": "phone"})
		anon.ok("POST", "/core/v4/reset", J{"Username": "nobody", "Method": "phone"})
		texts.none(t)
	})
	t.Run("countries", func(t *testing.T) {
		c, _, _, _, _ := smsServer(t, server.Config{SMSReset: true, SMSAllowedPrefixes: []string{"+971"}})
		c.refused("PUT", "/core/v4/settings/phone", merge(J{"Phone": alicePhone}, c.proof("correct horse")), 422, 2001)
		c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": "+971501234567"}, c.proof("correct horse")))
	})
	// Codes to verify a phone go only to the account's own number, for a
	// signed-in account.
	t.Run("phone codes", func(t *testing.T) {
		c, anon, _, texts, _ := smsServer(t, server.Config{SMSReset: true})
		c.refused("PUT", "/core/v4/settings/phone", merge(J{"Phone": "call me"}, c.proof("correct horse")), 422, 2001)
		c.refused("PUT", "/core/v4/settings/phone", merge(J{"Phone": "0501234567"}, c.proof("correct horse")), 422, 2001)
		c.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}}, 422, 2001)
		c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": alicePhone}, c.proof("correct horse")))
		c.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": "+971501234567"}}, 422, 2001)
		anon.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}}, 422, 2001)
		texts.none(t)
		for range 3 {
			c.ok("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}})
			texts.next(t)
		}
		c.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}}, 422, 2028)
		// Turning the option on needs a verified phone.
		c.refused("PUT", "/core/v4/settings/phone/reset", merge(J{"Reset": 1}, c.proof("correct horse")), 422, 2011)
	})
}

// Parallel requests for verification codes can't overrun the per-account
// limit (security review: the limit is taken before the message is sent).
func TestRecoveryPhoneCodesInParallel(t *testing.T) {
	c, _, _, texts, _ := smsServer(t, server.Config{SMSReset: true})
	c.ok("PUT", "/core/v4/settings/phone", merge(J{"Phone": alicePhone}, c.proof("correct horse")))
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.call("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": alicePhone}})
		}()
	}
	wg.Wait()
	for range 3 {
		texts.next(t)
	}
	texts.none(t)
}
