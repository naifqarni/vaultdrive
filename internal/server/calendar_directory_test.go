package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

func TestCalendarDirectoryEmpty(t *testing.T) {
	alice, _ := newAlice(t)
	r := alice.ok("GET", "/calendar/v1/directory?Type=2", nil)
	if cals, ok := r["Calendars"].([]any); !ok || len(cals) != 0 {
		t.Fatalf("directory: %v", r)
	}
}

// A calendar's public links (calendar_collab.go): none, making one is
// refused, and only its administrators may ask.
func TestCalendarPublicLinksNone(t *testing.T) {
	base, st, _ := newServerWith(t, server.Config{})
	alice := newPerson(t, st, base, "alice", "alice@example.test")
	bob := newPerson(t, st, base, "bob", "bob@example.test")
	calID, _ := alice.newCalendar("Team")
	r := alice.ok("GET", "/calendar/v1/"+calID+"/urls", nil)
	if l, ok := r["CalendarUrls"].([]any); !ok || len(l) != 0 {
		t.Fatalf("urls: %v", r)
	}
	alice.refused("POST", "/calendar/v1/"+calID+"/urls", J{"AccessLevel": 1, "CacheKeySalt": "x", "CacheKeyHash": "x", "EncryptedCacheKey": "x"}, 422, 2011)
	if st, _ := bob.call("GET", "/calendar/v1/"+calID+"/urls", nil); st < 400 {
		t.Fatalf("bob read alice's calendar links: %d", st)
	}
}
