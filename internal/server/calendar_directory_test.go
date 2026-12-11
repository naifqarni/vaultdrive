package server_test

import "testing"

func TestCalendarDirectoryEmpty(t *testing.T) {
	alice, _ := newAlice(t)
	r := alice.ok("GET", "/calendar/v1/directory?Type=2", nil)
	if cals, ok := r["Calendars"].([]any); !ok || len(cals) != 0 {
		t.Fatalf("directory: %v", r)
	}
}
