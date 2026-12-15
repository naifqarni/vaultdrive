package server_test

import (
	"regexp"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

var sixDigits = regexp.MustCompile(`\b\d{6}\b`)

// Security review item 11: with a mailer configured, external sign-up needs
// a code mailed to the address being registered, in Proton's human
// verification flow (9001 with the email method, then the token headers).
func TestExternalSignupEmailVerification(t *testing.T) {
	mails := make(fakeMailer, 8)
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	signup := func(email string, headers map[string]string) (int, J) {
		status, _, res, _ := c.callJSON("POST", "/core/v4/users/external",
			J{"Email": email, "Type": 1, "Auth": verifierFor(t, c, "pw")}, headers)
		return status, res
	}

	// No token: the app is asked to verify by email.
	status, res := signup("carol@mail.test", nil)
	if status != 422 || code(res) != 9001 {
		t.Fatalf("sign-up without verification: %d %v", status, res)
	}
	if m := res["Details"].(J)["HumanVerificationMethods"].([]any); len(m) != 1 || m[0] != "email" {
		t.Fatalf("verification methods: %v", res["Details"])
	}

	// The server mails a code; codes go only to outside addresses.
	c.refused("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "x@drive.test"}}, 422, 2001)
	c.refused("POST", "/core/v4/users/code", J{"Type": "sms", "Destination": J{"Phone": "+1555"}}, 422, 2001)
	c.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "Carol@mail.test"}})
	m := mails.next(t)
	if m.to != "carol@mail.test" {
		t.Fatalf("code sent to %s", m.to)
	}
	code6 := sixDigits.FindString(m.subject)
	if code6 == "" || sixDigits.FindString(m.body) != code6 {
		t.Fatalf("no code in the email: %q %q", m.subject, m.body)
	}

	// A wrong code, or a code for another address, does not pass.
	c.refused("PUT", "/core/v4/users/check", J{"Token": "carol@mail.test:000000", "TokenType": "email", "Type": 1}, 422, 12087)
	if code6 != "000000" {
		hv := map[string]string{"x-pm-human-verification-token": "mallory@mail.test:" + code6, "x-pm-human-verification-token-type": "email"}
		if status, res := signup("carol@mail.test", hv); status != 422 || code(res) != 12087 {
			t.Fatalf("token for another address: %d %v", status, res)
		}
	}
	// The right code checks out without being spent, then signs up once.
	c.ok("PUT", "/core/v4/users/check", J{"Token": "carol@mail.test:" + code6, "TokenType": "email", "Type": 1})
	hv := map[string]string{"x-pm-human-verification-token": "carol@mail.test:" + code6, "x-pm-human-verification-token-type": "email"}
	if status, res := signup("carol@mail.test", hv); status != 200 {
		t.Fatalf("verified sign-up: %d %v", status, res)
	}
	c.refused("PUT", "/core/v4/users/check", J{"Token": "carol@mail.test:" + code6, "TokenType": "email", "Type": 1}, 422, 2500)

	// The body form of the token works too, and a code is single-use.
	c.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "dave@mail.test"}})
	dave := sixDigits.FindString(mails.next(t).subject)
	status, _, res, _ = c.callJSON("POST", "/core/v4/users/external", J{"Email": "dave@mail.test", "Type": 1, "Auth": verifierFor(t, c, "pw"),
		"Token": "dave@mail.test:" + dave, "TokenType": "email"}, nil)
	if status != 200 {
		t.Fatalf("sign-up with a body token: %d %v", status, res)
	}

	// Too many wrong codes lock the address out for a while.
	c.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "erin@mail.test"}})
	erin := sixDigits.FindString(mails.next(t).subject)
	wrong := "111111"
	if erin == wrong {
		wrong = "222222"
	}
	for i := 0; i < 5; i++ {
		c.refused("PUT", "/core/v4/users/check", J{"Token": "erin@mail.test:" + wrong, "TokenType": "email", "Type": 1}, 422, 12087)
	}
	c.refused("PUT", "/core/v4/users/check", J{"Token": "erin@mail.test:" + erin, "TokenType": "email", "Type": 1}, 422, 2028)
}

// Without a mailer, external sign-up works as before: no code is asked for.
func TestExternalSignupWithoutMailer(t *testing.T) {
	c, _ := newServerCfg(t, server.Config{AllowSignup: true})
	c.ok("POST", "/core/v4/users/code", J{"Type": "email", "Destination": J{"Address": "carol@mail.test"}})
	c.ok("POST", "/core/v4/users/external", J{"Email": "carol@mail.test", "Type": 1, "Auth": verifierFor(t, c, "pw")})
}

// One client cannot have sign-up codes mailed to many addresses: after
// maxEmailCodeSendsIP sends from one address, more are refused (2028).
func TestSignupCodeSendsLimitedPerClient(t *testing.T) {
	mails := make(fakeMailer, 32)
	c, _ := newServerCfg(t, server.Config{AllowSignup: true, Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	send := func(i int) (int, J) {
		status, _, res, _ := c.callJSON("POST", "/core/v4/users/code",
			J{"Type": "email", "Destination": J{"Address": "stranger" + string(rune('a'+i)) + "@mail.test"}}, nil)
		return status, res
	}
	for i := 0; i < 10; i++ {
		if status, res := send(i); status != 200 {
			t.Fatalf("send %d: %d %v", i, status, res)
		}
	}
	if status, res := send(10); status != 422 || code(res) != 2028 {
		t.Fatalf("send 11 from one client: %d %v, want 422 2028", status, res)
	}
}
