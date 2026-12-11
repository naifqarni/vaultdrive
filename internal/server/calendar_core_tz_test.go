package server

import (
	"strings"
	"testing"
	"time"
)

// The yearly rules of VTIMEZONE components, for the kinds of rule tzdata
// uses: the n-th and the last weekday of a month, and the first weekday on
// or after a day.
func TestCalendarVtimezoneRules(t *testing.T) {
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	for tzid, wants := range map[string][]string{
		"America/New_York": {"DTSTART:19700308T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU\r\n", "DTSTART:19701101T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=1SU\r\n"},
		"Australia/Sydney": {"BEGIN:DAYLIGHT\r\nTZNAME:AEDT\r\nTZOFFSETFROM:+1000\r\nTZOFFSETTO:+1100\r\nDTSTART:19701004T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=1SU\r\n"},
		"Asia/Jerusalem":   {"DTSTART:19700327T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=FR;BYMONTHDAY=23,24,25,26,27,28,29\r\n", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\n"},
		"America/Santiago": {"TZOFFSETTO:-0300\r\nDTSTART:19700906T000000\r\nRRULE:FREQ=YEARLY;BYMONTH=9;BYDAY=SU;BYMONTHDAY=2,3,4,5,6,7,8\r\n"},
		"Asia/Kolkata":     {"TZOFFSETFROM:+0530\r\nTZOFFSETTO:+0530\r\nDTSTART:19700101T000000\r\nEND:STANDARD\r\n"},
	} {
		v, ok := vtimezone(tzid, now)
		if !ok {
			t.Fatalf("%s: unknown", tzid)
		}
		for _, want := range wants {
			if !strings.Contains(v, want) {
				t.Errorf("%s lacks %q:\n%s", tzid, want, v)
			}
		}
	}
	if _, ok := vtimezone("Nowhere/Land", now); ok {
		t.Fatal("unknown zone described")
	}
	// Every zone offered gets a description.
	for _, tzid := range calendarTimezones() {
		if v, ok := vtimezone(tzid, now); !ok || !strings.HasSuffix(v, "END:VTIMEZONE\r\n") {
			t.Fatalf("%s: %q", tzid, v)
		}
	}
}
