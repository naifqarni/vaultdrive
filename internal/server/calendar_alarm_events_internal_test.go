package server

import (
	"fmt"
	"testing"
)

// Past alarmLoopWriteMax in all, each member with changes gets an equal
// share of the soonest of their changes, deletions before creations.
func TestLimitAlarmChanges(t *testing.T) {
	var changes []alarmChange
	for m := 0; m < 30; m++ {
		for i := 0; i < 30; i++ {
			for _, action := range []int{calActionDelete, calActionCreate} {
				changes = append(changes, alarmChange{key: alarmObject(fmt.Sprintf("m%02d", m), "ev", int64(1000+i*60+action), "-PT15M"), action: action})
			}
		}
	}
	out := limitAlarmChanges(changes)
	per := alarmLoopWriteMax / 30
	if len(out) != 30*per || len(out) > alarmLoopWriteMax {
		t.Fatalf("%d entries", len(out))
	}
	count := map[string]int{}
	seenCreate := false
	for _, ch := range out {
		member, _, fire, _, _ := parseAlarmObject(ch.key)
		count[member]++
		if ch.action == calActionCreate {
			seenCreate = true
		} else if seenCreate {
			t.Fatal("a deletion after a creation")
		}
		if fire >= 1000+int64(per/2+1)*60 {
			t.Fatalf("%s fires at %d: not among the soonest", ch.key, fire)
		}
	}
	for m, n := range count {
		if n != per {
			t.Fatalf("member %s: %d entries, want %d", m, n, per)
		}
	}

	// Under the bounds, everything is kept.
	few := changes[:10]
	if out := limitAlarmChanges(few); len(out) != 10 {
		t.Fatalf("%d of 10 changes kept", len(out))
	}
	// One member: alarmLoopMemberMax.
	if out := limitAlarmChanges(changes[:60]); len(out) != alarmLoopMemberMax {
		t.Fatalf("%d entries for one member", len(out))
	}
}
