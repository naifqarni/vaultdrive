package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Removing a second factor ends the account's other sessions, as a new
// password does: the session that removed it stays, every other one ends.
// The operator removing every factor (vaultdrive user disable-2fa) ends
// them all, the user not being the one who asked.
func TestTwoFactorRemovalEndsSessions(t *testing.T) {
	c, st := newAlice(t)
	for _, path := range []string{"/core/v4/settings/2fa/totp", "/core/v4/settings/2fa"} {
		other := c.as("", "")
		if status, res := other.login("alice", "correct horse"); status != 200 {
			t.Fatalf("second session: %d %v", status, res)
		}
		step := totpStep()
		secret, _ := enableTOTP(t, c, step)
		other.ok("GET", "/core/v4/users", nil)
		c.ok("PUT", "/core/v4/users/password", merge(c.proof("correct horse"), J{"TwoFactorCode": totpAt(t, secret, step+1)}))
		c.ok("PUT", path, nil)
		if status, _ := other.call("GET", "/core/v4/users", nil); status != 401 {
			t.Fatalf("%s: another session still works: %d", path, status)
		}
		c.ok("GET", "/core/v4/users", nil)
	}

	step := totpStep()
	enableTOTP(t, c, step)
	c.ok("GET", "/core/v4/users", nil)
	if err := server.DisableTwoFactor(st, "alice"); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.call("GET", "/core/v4/users", nil); status != 401 {
		t.Fatalf("a session after the operator removed the factors: %d", status)
	}
}
