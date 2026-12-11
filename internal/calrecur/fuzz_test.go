package calrecur

import (
	"errors"
	"slices"
	"testing"
)

var fuzzZones = []string{"UTC", "Europe/Paris", "America/New_York", "Pacific/Auckland", "Australia/Lord_Howe", "Asia/Kolkata"}

// checkWindowConsistency verifies that expanding a sub-window (which may take
// the skip-ahead path) gives exactly the occurrences of a full expansion that
// overlap it.
func checkWindowConsistency(t *testing.T, ev Event, full []Occurrence, ws, we int64) {
	t.Helper()
	got, err := Occurrences(ev, ws, we, 100000)
	if err != nil {
		t.Fatalf("sub-window error %v", err)
	}
	var want []Occurrence
	for _, o := range full {
		if overlaps(o.Start, o.End, ws, we) {
			want = append(want, o)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rrule %q window [%d,%d): got %v want %v", ev.RRule, ws, we, fmtTimes(starts(got)), fmtTimes(starts(want)))
	}
}

func TestSkipAheadConsistency(t *testing.T) {
	rules := []string{
		"FREQ=DAILY", "FREQ=DAILY;INTERVAL=3", "FREQ=DAILY;BYDAY=MO,FR", "FREQ=DAILY;BYMONTHDAY=1,-1",
		"FREQ=WEEKLY", "FREQ=WEEKLY;INTERVAL=2;BYDAY=TU,SU;WKST=SU", "FREQ=WEEKLY;BYDAY=SA,SU;BYMONTH=6",
		"FREQ=MONTHLY", "FREQ=MONTHLY;INTERVAL=7", "FREQ=MONTHLY;BYDAY=-1FR", "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-2",
		"FREQ=MONTHLY;BYMONTHDAY=31", "FREQ=YEARLY", "FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU", "FREQ=YEARLY;BYDAY=20MO",
		"FREQ=YEARLY;INTERVAL=2;BYMONTHDAY=29", "FREQ=DAILY;UNTIL=20290101T000000Z",
	}
	for _, tz := range fuzzZones {
		for _, rr := range rules {
			for _, fullDay := range []bool{false, true} {
				start := day(2024, 1, 31) + 9*3600 + 1800
				ev := Event{StartTime: start, EndTime: start + 5400, StartTZ: tz, RRule: rr}
				if fullDay {
					ev.StartTime, ev.EndTime = day(2024, 1, 31), day(2024, 2, 2)
				}
				fullEnd := day(2031, 1, 1)
				full, err := Occurrences(ev, ev.StartTime, fullEnd, 100000)
				if err != nil {
					t.Fatalf("%s %s: %v", tz, rr, err)
				}
				for ws := day(2027, 1, 1); ws < day(2030, 1, 1); ws += 37*86400 + 3333 {
					checkWindowConsistency(t, ev, full, ws, ws+11*86400)
				}
			}
		}
	}
}

func FuzzOccurrences(f *testing.F) {
	f.Add("FREQ=WEEKLY;BYDAY=MO,WE;UNTIL=20270101T000000Z", int64(1774256400), uint32(60), uint8(1), false, int64(0), uint32(86400*30))
	f.Add("FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1;COUNT=10", int64(1769774400), uint32(30), uint8(2), false, int64(86400*400), uint32(86400*60))
	f.Add("FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30", int64(1767225600), uint32(1440), uint8(0), true, int64(0), uint32(1<<31))
	f.Add("FREQ=DAILY;COUNT=5;INTERVAL=2", int64(-62135596800), uint32(1), uint8(3), false, int64(-1), uint32(5))
	f.Add("RRULE:FREQ=YEARLY;BYDAY=-1SU,2MO;BYMONTH=3,10;WKST=SU", int64(1767225600), uint32(90), uint8(4), false, int64(86400*3650), uint32(86400*365))
	f.Fuzz(func(t *testing.T, rr string, start int64, durMin uint32, tz uint8, fullDay bool, winOff int64, winLen uint32) {
		ev := Event{StartTime: start, EndTime: start + int64(durMin%(60*24*400))*60, StartTZ: fuzzZones[int(tz)%len(fuzzZones)], RRule: rr, FullDay: fullDay}
		if fullDay {
			ev.StartTime = floorDiv(start, 86400) * 86400
			ev.EndTime = ev.StartTime + int64(durMin%400+1)*86400
		}
		ev.Exdates = []int64{ev.StartTime + 86400, ev.StartTime + 7*86400}
		ws := ev.StartTime + winOff%(86400*365*200)
		we := ws + int64(winLen)
		const limit = 200
		occ, err := Occurrences(ev, ws, we, limit)
		if err != nil && !errors.Is(err, ErrIterationLimit) {
			if occ != nil {
				t.Fatalf("error %v with occurrences", err)
			}
			return
		}
		if len(occ) > limit {
			t.Fatalf("%d occurrences > limit", len(occ))
		}
		for i, o := range occ {
			if o.End < o.Start {
				t.Fatalf("end before start: %+v", o)
			}
			if !overlaps(o.Start, o.End, clampTime(ws), clampTime(we)) {
				t.Fatalf("occurrence %+v outside window [%d,%d)", o, ws, we)
			}
			if i > 0 && o.Start <= occ[i-1].Start {
				t.Fatalf("not strictly ascending at %d: %v", i, starts(occ))
			}
			if slices.Contains(ev.Exdates, o.Start) && ev.RRule != "" {
				t.Fatalf("EXDATE %d returned", o.Start)
			}
		}
		_ = BusySlots([]Event{ev}, ws, we, ev.StartTZ)
		_ = AlarmTimes(ev, []string{"-PT15M", "-P1D", "PT9H"}, ws, we, "Europe/Paris")
	})
}

func FuzzParseTrigger(f *testing.F) {
	for _, s := range []string{"-PT15M", "-P1D", "PT9H", "-PT15H", "-P1W", "P2W3DT1H2M3S", "+PT0S", "PT"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		tr, err := ParseTrigger(s)
		if err != nil {
			return
		}
		back, err := ParseTrigger(tr.String())
		if err != nil || back != tr {
			t.Fatalf("%q -> %+v -> %q -> %+v, %v", s, tr, tr.String(), back, err)
		}
	})
}
