package server_test

import (
	"testing"
)

func authLogEvents(t *testing.T, c *client) []J {
	t.Helper()
	res := c.ok("GET", "/core/v4/logs/auth?Page=0&PageSize=10", nil)
	var out []J
	for _, l := range res["Logs"].([]any) {
		out = append(out, l.(J))
	}
	if total := res["Total"].(float64); int(total) < len(out) {
		t.Fatalf("Total %v below the %d logs on the page", total, len(out))
	}
	return out
}

func eventsOf(logs []J) []float64 {
	var out []float64
	for _, l := range logs {
		out = append(out, l["Event"].(float64))
	}
	return out
}

// The Security and privacy page of the Account app reads the user's own
// security log; it answered "Unknown endpoint", shown as an error toast.
func TestAuthLogs(t *testing.T) {
	c, _ := newAlice(t)

	// Off by default (LogAuth 0): nothing, not an error.
	if logs := authLogEvents(t, c); len(logs) != 0 {
		t.Fatalf("logs while off: %v", logs)
	}
	if s := c.ok("GET", "/core/v4/settings", nil)["UserSettings"].(J); s["_AuthLogsClearedAfter"] != nil {
		t.Fatalf("server-only setting sent to the client: %v", s)
	}

	// Basic: sign-ins and failures, newest first, without the IP address.
	c.ok("PUT", "/core/v4/settings/logauth", J{"LogAuth": 1})
	other := c.as("", "")
	if status, _ := other.login("alice", "wrong password"); status == 200 {
		t.Fatal("wrong password accepted")
	}
	other.login("alice", "correct horse")
	other.ok("DELETE", "/auth/v4/sessions/"+other.uid, nil)
	logs := authLogEvents(t, c)
	got := eventsOf(logs)
	// The first sign-in (newAlice) is in the audit log too.
	want := []float64{71, 1, 0, 1}
	if len(got) != len(want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events %v, want %v", got, want)
		}
	}
	if logs[2]["Description"] != "Sign in failure (wrong password)" || logs[0]["Description"] != "Session revoked" {
		t.Fatalf("descriptions: %v", logs)
	}
	if logs[2]["Status"] != "failure" || logs[1]["Status"] != "success" || logs[0]["IP"] != nil {
		t.Fatalf("logs: %v", logs)
	}

	// Advanced: with the IP address.
	c.ok("PUT", "/core/v4/settings/logauth", J{"LogAuth": 2})
	if ip, _ := authLogEvents(t, c)[0]["IP"].(string); ip == "" {
		t.Fatalf("no IP with advanced logs: %v", authLogEvents(t, c)[0])
	}

	// Paging.
	page := c.ok("GET", "/core/v4/logs/auth?Page=1&PageSize=3", nil)
	if n := len(page["Logs"].([]any)); n != 1 || page["Total"].(float64) != 4 {
		t.Fatalf("second page: %v", page)
	}

	// Wipe: older entries are gone for the user, new ones still come.
	c.ok("DELETE", "/core/v4/logs/auth", nil)
	if logs := authLogEvents(t, c); len(logs) != 0 {
		t.Fatalf("logs after wipe: %v", logs)
	}

	again := c.as("", "")
	if status, _ := again.login("alice", "wrong again"); status == 200 {
		t.Fatal("wrong password accepted")
	}
	if got := eventsOf(authLogEvents(t, c)); len(got) != 1 || got[0] != 0 {
		t.Fatalf("after wipe: %v", got)
	}
}

func TestBreachesAnswerEmpty(t *testing.T) {
	c, _ := newAlice(t)
	res := c.ok("GET", "/account/v4/breaches", nil)
	if res["IsEligible"] != false || res["Count"] != 0.0 || len(res["Breaches"].([]any)) != 0 || len(res["Samples"].([]any)) != 0 {
		t.Fatalf("breaches: %v", res)
	}
	if res := c.ok("GET", "/account/v4/breaches/unread/count", nil); res["Count"] != 0.0 {
		t.Fatalf("unread: %v", res)
	}
}
