package server_test

import "testing"

// TestWebSharedRoutes covers the routes the Drive web app reaches through
// Proton's shared packages (docs/inventory/web-shared-api.txt).
func TestWebSharedRoutes(t *testing.T) {
	c, _, _ := setup(t)

	// Password check-ins (account_password_reminder.go, TestPasswordCheckIns):
	// answering one takes the password; putting it off does not.
	c.refused("POST", "/auth/v4/reminder", nil, 422, 2001)
	c.refused("POST", "/auth/v4/reminder", J{"ClientEphemeral": "", "ClientProof": "", "SRPSession": ""}, 422, 8002)
	c.ok("DELETE", "/auth/v4/reminder", nil)

	if got := c.ok("GET", "/account/v1/session-verifications", nil)["SessionVerificationRequests"].([]any); len(got) != 0 {
		t.Fatalf("session verifications: %v", got)
	}
	for _, action := range []string{"approve", "deny"} {
		if status, body := c.call("POST", "/account/v1/session-verifications/nope/"+action, J{}); status != 422 || body["Code"].(float64) != 2501 {
			t.Fatalf("%s unknown request: %d %v", action, status, body)
		}
	}

	// Every account owns its organization, so members/me is the owner.
	if m := c.ok("GET", "/core/v4/members/me", nil)["Member"].(J); m["Role"].(float64) != 2 || m["Self"].(float64) != 1 {
		t.Fatalf("members/me: %v", m)
	}

	if got := c.ok("GET", "/payments/v4/plans?Currency=USD", nil)["Plans"].([]any); len(got) != 0 {
		t.Fatalf("plans: %v", got)
	}
	st := c.ok("GET", "/payments/v5/status", nil)["VendorStates"].(J)
	if st["Card"].(float64) != 0 || st["Paypal"].(float64) != 0 || st["InApp"].(float64) != 0 {
		t.Fatalf("payment status: %v", st)
	}
	if init := c.ok("GET", "/payments/v5/init", nil); init["User"] != nil {
		t.Fatalf("payments init: %v", init)
	}
	if status, _ := c.call("GET", "/payments/v5/web-configuration", nil); status != 422 {
		t.Fatalf("web-configuration: %d", status)
	}

	if e := c.ok("GET", "/kt/epochs?SinceEpochID=0", nil); e["Total"].(float64) != 0 || len(e["Epochs"].([]any)) != 0 {
		t.Fatalf("kt epochs: %v", e)
	}
	if status, body := c.call("GET", "/kt/v1/epochs/1/proof?Identifier=alice@example.test&Revision=1", nil); status != 422 || body["Code"].(float64) != 2501 {
		t.Fatalf("kt proof: %d %v", status, body)
	}
}
