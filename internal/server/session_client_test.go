package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// The Account app's sessions list shows LocalizedClientName in its App
// column; it comes from the x-pm-appversion of the app given the tokens.
func TestSessionListNamesApp(t *testing.T) {
	c, st := newServer(t)
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	status, login := c.login("alice", "correct horse")
	if status != 200 {
		t.Fatal(login)
	}
	sessions := func() J {
		t.Helper()
		_, _, res, _ := c.callJSON("GET", "/auth/v4/sessions", nil, nil)
		list := res["Sessions"].([]any)
		if len(list) != 1 {
			t.Fatalf("sessions: %v", res)
		}
		return list[0].(J)
	}
	if s := sessions(); s["LocalizedClientName"] != "" {
		t.Fatalf("no app version yet, got %v", s)
	}

	_, _, ref, _ := c.callJSON("POST", "/auth/v4/refresh",
		J{"UID": c.uid, "RefreshToken": login["RefreshToken"], "GrantType": "refresh_token"},
		map[string]string{"x-pm-appversion": "web-drive@5.2.0.4"})
	c.tok = ref["AccessToken"].(string)
	s := sessions()
	if s["LocalizedClientName"] != "vaultdrive Drive for web" || s["ClientID"] != "WebDrive" {
		t.Fatalf("after drive refresh: %v", s)
	}
}

func TestClientName(t *testing.T) {
	for in, want := range map[string][2]string{
		"web-account@5.0.300.1": {"WebAccount", "vaultdrive Account for web"},
		"windows-drive@1.12.0":  {"WindowsDrive", "vaultdrive Drive for Windows"},
		"macos-drive@2.0.1":     {"macOSDrive", "vaultdrive Drive for macOS"},
		"ios-drive@1.70.0":      {"iOSDrive", "vaultdrive Drive for iOS"},
		"android-drive@2.20.0":  {"AndroidDrive", "vaultdrive Drive for Android"},
		"web-docs@5.0.0":        {"WebDocs", "vaultdrive Docs for web"},
		"rclone@1.0":            {"", "rclone"},
		"Other":                 {"", "Other"},
	} {
		id, name := server.ClientName("vaultdrive", in)
		if id != want[0] || name != want[1] {
			t.Errorf("%s: got %q %q, want %q %q", in, id, name, want[0], want[1])
		}
	}
}

func TestClientNameBrand(t *testing.T) {
	if _, name := server.ClientName("Acme Cloud", "web-drive@5.0"); name != "Acme Cloud Drive for web" {
		t.Fatal(name)
	}
}
