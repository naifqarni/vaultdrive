package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The overview counts one organization's members, limits and settings for
// its administrators, and nothing of any other organization.
func TestOrganizationOverview(t *testing.T) {
	mails := make(fakeMailer, 8)
	alice, st := newAliceWith(t, server.Config{Mailer: mails, Domain: "drive.test", BrandName: "Vault"})
	giveOrgKey(t, alice, "correct horse", "Acme")

	ov := alice.ok("GET", "/core/v4/organizations/overview", nil)["Overview"].(J)
	if ov["Name"] != "Acme" || ov["KeyReady"] != true {
		t.Fatalf("overview of a new organization: %v", ov)
	}
	seats := ov["Seats"].(J)
	if seats["Used"].(float64) != 1 || seats["Max"].(float64) < 1 {
		t.Fatalf("seats: %v", seats)
	}
	members := ov["Members"].(J)
	if members["Active"].(float64) != 1 || members["Admins"].(float64) != 1 || members["Invited"].(float64) != 0 {
		t.Fatalf("members: %v", members)
	}
	sec := ov["Security"].(J)
	if sec["TwoFactorRequired"].(float64) != 0 || sec["WithoutTwoFactor"].(float64) != 1 || sec["WithoutRecovery"].(float64) != 1 {
		t.Fatalf("security: %v", sec)
	}
	if ov["Domain"] != nil || ov["SSO"].(J)["Available"] != false || ov["SCIM"].(J)["Enabled"] != false {
		t.Fatalf("setup state: domain %v, sso %v, scim %v", ov["Domain"], ov["SSO"], ov["SCIM"])
	}
	if sh := ov["Sharing"].(J); sh["Policy"].(float64) != 0 || sh["Guests"].(float64) != 0 || sh["LinkedOrganizations"].(float64) != 0 {
		t.Fatalf("sharing: %v", sh)
	}
	if st := ov["Storage"].(J); st["Max"].(float64) <= 0 || st["Used"].(float64) != 0 {
		t.Fatalf("storage: %v", st)
	}
	// The subscription: the server's plan, and no license on an unlicensed server.
	if sub := ov["Subscription"].(J); sub["Plan"] == "" || sub["Title"] == "" || sub["License"] != nil {
		t.Fatalf("subscription: %v", sub)
	}
	if wm := ov["Policies"].(J)["Watermark"].(J); wm["Enabled"] != false || wm["Locked"] != false {
		t.Fatalf("watermark before any: %v", wm)
	}

	// An invitation takes a seat and is counted as invited, not as an active account.
	alice.ok("POST", "/core/v4/members", J{"Name": "Ali", "MaxSpace": 1 << 20, "MaxVPN": 0, "MaxAI": 0, "TemporaryPassword": false,
		"Invitation": J{"Email": "ali@company.example", "Data": `{"Address":"ali@company.example","Revision":1}`, "Signature": "sig", "PrivateIntent": false}})
	alice.ok("PUT", "/core/v4/organizations/sharing-policy", J{"ExternalSharing": 2})
	alice.ok("PUT", "/core/v4/organizations/require2fa", J{"Require": 2})
	alice.ok("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(J{"Locked": true})})
	ov = alice.ok("GET", "/core/v4/organizations/overview", nil)["Overview"].(J)
	if ov["Seats"].(J)["Used"].(float64) != 2 {
		t.Fatalf("seats after an invitation: %v", ov["Seats"])
	}
	members = ov["Members"].(J)
	if members["Active"].(float64) != 1 || members["Invited"].(float64) != 1 {
		t.Fatalf("members after an invitation: %v", members)
	}
	if ov["Security"].(J)["WithoutTwoFactor"].(float64) != 1 {
		t.Fatalf("an invitation counted as an account without two-factor: %v", ov["Security"])
	}
	if ov["Sharing"].(J)["Policy"].(float64) != 2 || ov["Security"].(J)["TwoFactorRequired"].(float64) != 2 {
		t.Fatalf("policies after changing them: sharing %v, security %v", ov["Sharing"], ov["Security"])
	}
	if wm := ov["Policies"].(J)["Watermark"].(J); wm["Enabled"] != true || wm["Locked"] != true {
		t.Fatalf("watermark after setting it: %v", wm)
	}

	// Another organization's administrator sees only their own organization.
	mallory := newPerson(t, st, alice, "mallory", "mallory@rival.test")
	giveOrgKey(t, mallory, "password mallory", "Rival")
	mo := mallory.ok("GET", "/core/v4/organizations/overview", nil)["Overview"].(J)
	if mo["Name"] != "Rival" || mo["Seats"].(J)["Used"].(float64) != 1 || mo["Members"].(J)["Invited"].(float64) != 0 ||
		mo["Sharing"].(J)["Policy"].(float64) != 0 || mo["Security"].(J)["TwoFactorRequired"].(float64) != 0 ||
		mo["Policies"].(J)["Watermark"].(J)["Enabled"] != false {
		t.Fatalf("another organization's overview shows Acme: %v", mo)
	}
}
