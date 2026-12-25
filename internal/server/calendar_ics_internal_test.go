package server

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// icsLines unfolds content lines; blank lines are dropped.
func TestICSLinesUnfold(t *testing.T) {
	got := icsLines(" lead\r\nA:1\r\n 2\r\n\t3\r\n\r\n 4\nB:x\rC:y\n")
	want := []string{" lead", "A:1234", "B:x", "C:y"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("icsLines: %q", got)
	}
}

// A feed of one line folded hundreds of thousands of times (a hostile
// subscription, at most maxSubscriptionBytes) is read in linear time: the
// unfolded line used to be copied again for every fold, which took minutes
// of CPU for a 2 MB feed.
func TestICSLinesLongFold(t *testing.T) {
	body := "BEGIN:VCALENDAR\nX-A:" + strings.Repeat("\n a", 700_000) + "\nEND:VCALENDAR\n"
	start := time.Now()
	lines := icsLines(body)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("unfolding %d bytes took %v", len(body), d)
	}
	if len(lines) != 3 || len(lines[1]) != len("X-A:")+700_000 {
		t.Fatalf("%d lines", len(lines))
	}
	if _, err := parseFeed([]byte(body)); err != nil {
		t.Fatal(err)
	}
}
