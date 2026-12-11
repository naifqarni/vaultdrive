package server_test

import (
	"strings"
	"testing"
)

// GET/PUT/DELETE /drive/v2/chat/recovery: each user's chat recovery key,
// encrypted to their own key, kept as is and only for them.
func TestChatRecovery(t *testing.T) {
	alice, bob := twoUsers(t)
	const path = "/drive/v2/chat/recovery"
	blob := "-----BEGIN PGP MESSAGE-----\n\nwcBMA0x...\n-----END PGP MESSAGE-----\n"

	if r := alice.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("fresh user: %v", r)
	}
	saved := alice.ok("PUT", path, J{"KeyID": "Kq9xN2", "Blob": blob})["Recovery"].(J)
	if saved["KeyID"] != "Kq9xN2" || saved["Blob"] != blob || saved["UpdateTime"].(float64) <= 0 {
		t.Fatalf("saved: %v", saved)
	}
	got := alice.ok("GET", path, nil)["Recovery"].(J)
	if got["KeyID"] != "Kq9xN2" || got["Blob"] != blob {
		t.Fatalf("read back: %v", got)
	}
	// Replacing it keeps one row.
	alice.ok("PUT", path, J{"KeyID": "new", "Blob": blob})
	if got := alice.ok("GET", path, nil)["Recovery"].(J); got["KeyID"] != "new" {
		t.Fatalf("replaced: %v", got)
	}
	// Someone else's is their own.
	if r := bob.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("bob sees: %v", r)
	}

	for name, body := range map[string]J{
		"no key ID":     {"Blob": blob},
		"long key ID":   {"KeyID": strings.Repeat("k", 256), "Blob": blob},
		"newline in ID": {"KeyID": "a\nb", "Blob": blob},
		"bare key":      {"KeyID": "k", "Blob": "EsTc LW2K PGiF"},
		"too big":       {"KeyID": "k", "Blob": "-----BEGIN PGP MESSAGE-----\n" + strings.Repeat("A", 17<<10)},
	} {
		if status, _ := alice.call("PUT", path, body); status != 422 {
			t.Errorf("%s: status %d, want 422", name, status)
		}
	}

	alice.ok("DELETE", path, nil)
	if r := alice.ok("GET", path, nil); r["Recovery"] != nil {
		t.Fatalf("after delete: %v", r)
	}
	if status, _ := (&client{t: t, base: alice.base}).call("GET", path, nil); status != 401 {
		t.Fatalf("signed out: %d", status)
	}
}
