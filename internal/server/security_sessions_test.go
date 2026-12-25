package server_test

import (
	"testing"
)

// Regression tests for the sign-in and session review (sec/sessions).

// Wrong second factors count against the account, not only the session:
// someone who knows the password cannot get five fresh guesses by signing
// in again each time.
func TestTwoFactorGuessesLimitedPerAccount(t *testing.T) {
	c, _ := newAlice(t)
	step := totpStep()
	secret, _ := enableTOTP(t, c, step)
	for i := 0; i < 2; i++ {
		l := c.as("", "")
		if status, res := l.login("alice", "correct horse"); status != 200 || !hasScope(res, "twofactor") {
			t.Fatalf("login %d: %d %v", i, status, res)
		}
		for j := 0; j < 5; j++ {
			l.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": "000000"}, 422, 8002)
		}
	}
	l := c.as("", "")
	if status, res := l.login("alice", "correct horse"); status != 200 {
		t.Fatalf("login: %d %v", status, res)
	}
	// Even the right code is refused until the window ends.
	l.refused("POST", "/auth/v4/2fa", J{"TwoFactorCode": totpAt(t, secret, step+1)}, 422, 2028)
	l.refused("GET", "/core/v4/users", nil, 403, 9101)
}
