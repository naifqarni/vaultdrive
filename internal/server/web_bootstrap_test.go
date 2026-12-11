package server_test

import (
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// The Drive web client calls these while starting up and crashes on a 404
// from some of them (found with the real client, see e2e/).
func TestWebBootstrapRoutes(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/payments/v6/plans/entitlements", "/core/v4/users/apps"} {
		if status, _ := c.call("GET", path, nil); status != 401 {
			t.Fatalf("%s without a session: %d", path, status)
		}
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatal(res)
	}
	lists := map[string][]string{
		"/core/v4/users/invitations":       {"UserInvitations"},
		"/importer/v1/importers":           {"Importers"},
		"/mail/v4/forwardings/outgoing":    {"OutgoingAddressForwardings"},
		"/mail/v4/forwardings/incoming":    {"IncomingAddressForwardings"},
		"/oauth-token/v1/tokens":           {"Tokens"},
		"/importer/v1/sync":                {"Syncs"},
		"/account/v1/access/incoming":      {"DelegatedAccesses"},
		"/account/v1/access/outgoing":      {"DelegatedAccesses"},
		"/core/v4/groups":                  {"Groups"},
		"/core/v4/groups/members/internal": {"Memberships"},
		"/payments/v4/invoices":            {"Invoices"},
		"/payments/v5/invoices":            {"Invoices"},
		"/calendar/v1":                     {"Calendars"},
	}
	for path, keys := range lists {
		out := c.ok("GET", path, nil)
		for _, k := range keys {
			if l, ok := out[k].([]any); !ok || len(l) != 0 {
				t.Fatalf("%s: %s = %v, want an empty list", path, k, out[k])
			}
		}
	}
	var apps []string
	for _, a := range c.ok("GET", "/core/v4/users/apps", nil)["Apps"].([]any) {
		apps = append(apps, a.(J)["Product"].(string))
	}
	if strings.Join(apps, ",") != "Drive,Calendar,Docs" {
		t.Fatalf("users/apps: %v", apps)
	}
	if ms := c.ok("GET", "/mail/v4/settings", nil)["MailSettings"].(J); ms["RecipientLimit"].(float64) != 100 {
		t.Fatalf("mail settings: %v", ms)
	}
	if out := c.ok("GET", "/payments/v6/subscription/latest", nil); out["Subscription"] != nil {
		t.Fatalf("latest subscription: %v", out)
	}
	if out := c.ok("GET", "/core/v4/addresses/allowAddressDeletion", nil); out["AddressDeletion"].(J)["Allow"] != false {
		t.Fatalf("address deletion: %v", out)
	}
	if out := c.ok("GET", "/core/v4/referrals/info?b2c2b=true", nil); out["Currency"] != "USD" || out["RefereeRewardType"] != "fixed" || out["MaxRewardAmount"] != float64(0) {
		t.Fatalf("referral info: %v", out)
	}
	if out := c.ok("GET", "/core/v4/system/config", nil); out["Config"] == nil {
		t.Fatalf("system config: %v", out)
	}
	c.uid = ""
	// Called by the public link page, without a session (routes in web_shared.go).
	if out := c.ok("GET", "/payments/v4/plans", nil); len(out["Plans"].([]any)) != 0 {
		t.Fatalf("plans: %v", out)
	}
	if out := c.ok("GET", "/payments/v5/status", nil); out["VendorStates"] == nil {
		t.Fatalf("payment status: %v", out)
	}
	c.ok("GET", "/payments/v4/plans/default", nil)
	c.ok("POST", "/feature/v2/frontend/client/metrics", J{"metrics": []any{}})
}

// The Account app polls the event loops of Mail, Contacts and Calendar. They
// answer with a cursor that never has news.
func TestOtherAppEventLoops(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if status, _ := c.call("GET", "/mail/v6/events/latest", nil); status != 401 {
		t.Fatalf("without a session: %d", status)
	}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatal(res)
	}
	for _, app := range []string{"mail", "contacts", "calendar"} {
		for _, v := range []string{"v4", "v5", "v6"} {
			latest := c.ok("GET", "/"+app+"/"+v+"/events/latest", nil)
			id, _ := latest["EventID"].(string)
			if id == "" {
				t.Fatalf("%s %s latest: %v", app, v, latest)
			}
			next := c.ok("GET", "/"+app+"/"+v+"/events/"+id, nil)
			if next["EventID"] != id || next["More"].(float64) != 0 || next["Refresh"].(float64) != 0 {
				t.Fatalf("%s %s events: %v", app, v, next)
			}
		}
	}
}
