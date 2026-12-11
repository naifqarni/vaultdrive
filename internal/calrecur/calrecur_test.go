package calrecur

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func loc(t testing.TB, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// at is a wall-clock time in a zone (unambiguous times only).
func at(t testing.TB, tz string, y, m, d, hh, mm int) int64 {
	return time.Date(y, time.Month(m), d, hh, mm, 0, 0, loc(t, tz)).Unix()
}

// day is midnight UTC of a date: how full-day events are carried.
func day(y, m, d int) int64 {
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Unix()
}

func starts(occ []Occurrence) []int64 {
	out := make([]int64, len(occ))
	for i, o := range occ {
		out[i] = o.Start
	}
	return out
}

func fmtTimes(ts []int64) []string {
	out := make([]string, len(ts))
	for i, v := range ts {
		out[i] = time.Unix(v, 0).UTC().Format(time.RFC3339)
	}
	return out
}

func TestOccurrences(t *testing.T) {
	const P, NY, U = "Europe/Paris", "America/New_York", "UTC"
	far := day(2100, 1, 1)
	type tc struct {
		name           string
		ev             Event
		winStart, winE int64
		max            int
		want           []int64
	}
	partDay := func(tz string, start int64, durMin int64, rrule string, ex ...int64) Event {
		return Event{StartTime: start, EndTime: start + durMin*60, StartTZ: tz, EndTZ: tz, RRule: rrule, Exdates: ex}
	}
	cases := []tc{
		{
			name:     "single event in window",
			ev:       partDay(P, at(t, P, 2026, 5, 4, 9, 0), 60, ""),
			winStart: day(2026, 5, 1), winE: day(2026, 6, 1),
			want: []int64{at(t, P, 2026, 5, 4, 9, 0)},
		},
		{
			name:     "single event outside window",
			ev:       partDay(P, at(t, P, 2026, 5, 4, 9, 0), 60, ""),
			winStart: day(2026, 6, 1), winE: day(2026, 7, 1),
			want: nil,
		},
		{
			name:     "weekly MO,WE keeps 09:00 across Paris spring forward",
			ev:       partDay(P, at(t, P, 2026, 3, 23, 9, 0), 60, "FREQ=WEEKLY;BYDAY=MO,WE"),
			winStart: day(2026, 3, 20), winE: day(2026, 4, 3),
			want: []int64{at(t, P, 2026, 3, 23, 9, 0), at(t, P, 2026, 3, 25, 9, 0), at(t, P, 2026, 3, 30, 9, 0), at(t, P, 2026, 4, 1, 9, 0)},
		},
		{
			name:     "daily COUNT across New York fall back",
			ev:       partDay(NY, at(t, NY, 2026, 10, 30, 8, 30), 30, "FREQ=DAILY;COUNT=5"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, NY, 2026, 10, 30, 8, 30), at(t, NY, 2026, 10, 31, 8, 30), at(t, NY, 2026, 11, 1, 8, 30), at(t, NY, 2026, 11, 2, 8, 30), at(t, NY, 2026, 11, 3, 8, 30)},
		},
		{
			name:     "02:30 in the Paris DST gap moves to 03:30 CEST",
			ev:       partDay(P, at(t, P, 2026, 3, 28, 2, 30), 15, "FREQ=DAILY;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, P, 2026, 3, 28, 2, 30), at(t, U, 2026, 3, 29, 1, 30), at(t, P, 2026, 3, 30, 2, 30)},
		},
		{
			name:     "ambiguous 02:30 at Paris fall back takes the first one",
			ev:       partDay(P, at(t, P, 2026, 10, 24, 2, 30), 15, "FREQ=DAILY;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, P, 2026, 10, 24, 2, 30), at(t, U, 2026, 10, 25, 0, 30), at(t, P, 2026, 10, 26, 2, 30)},
		},
		{
			name:     "ambiguous 01:30 at New York fall back takes EDT",
			ev:       partDay(NY, at(t, NY, 2026, 10, 31, 1, 30), 15, "FREQ=DAILY;COUNT=2"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, NY, 2026, 10, 31, 1, 30), at(t, U, 2026, 11, 1, 5, 30)},
		},
		{
			name:     "monthly on the 31st skips short months",
			ev:       partDay(U, at(t, U, 2026, 1, 31, 10, 0), 60, "FREQ=MONTHLY;COUNT=5"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 31, 10, 0), at(t, U, 2026, 3, 31, 10, 0), at(t, U, 2026, 5, 31, 10, 0), at(t, U, 2026, 7, 31, 10, 0), at(t, U, 2026, 8, 31, 10, 0)},
		},
		{
			name:     "BYMONTHDAY=-1 is the last day of every month",
			ev:       partDay(U, at(t, U, 2026, 1, 31, 10, 0), 60, "FREQ=MONTHLY;BYMONTHDAY=-1;COUNT=4"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 31, 10, 0), at(t, U, 2026, 2, 28, 10, 0), at(t, U, 2026, 3, 31, 10, 0), at(t, U, 2026, 4, 30, 10, 0)},
		},
		{
			name:     "last Friday (-1FR)",
			ev:       partDay(P, at(t, P, 2026, 1, 30, 18, 0), 60, "FREQ=MONTHLY;BYDAY=-1FR;COUNT=4"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, P, 2026, 1, 30, 18, 0), at(t, P, 2026, 2, 27, 18, 0), at(t, P, 2026, 3, 27, 18, 0), at(t, P, 2026, 4, 24, 18, 0)},
		},
		{
			name:     "second Tuesday (2TU)",
			ev:       partDay(U, at(t, U, 2026, 1, 13, 12, 0), 60, "FREQ=MONTHLY;BYDAY=2TU;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 13, 12, 0), at(t, U, 2026, 2, 10, 12, 0), at(t, U, 2026, 3, 10, 12, 0)},
		},
		{
			name:     "BYSETPOS=-1 last weekday of the month",
			ev:       partDay(U, at(t, U, 2026, 1, 30, 12, 0), 60, "FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1;COUNT=4"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 30, 12, 0), at(t, U, 2026, 2, 27, 12, 0), at(t, U, 2026, 3, 31, 12, 0), at(t, U, 2026, 4, 30, 12, 0)},
		},
		{
			name:     "BYSETPOS=2 second weekend day",
			ev:       partDay(U, at(t, U, 2026, 2, 7, 12, 0), 60, "FREQ=MONTHLY;BYDAY=SA,SU;BYSETPOS=2;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			// Feb 2026: SA 7, SU 1 -> sorted 1,7 -> 7. Mar: SU 1, SA 7 -> 7. Apr: SA 4, SU 5 -> 5.
			want: []int64{at(t, U, 2026, 2, 7, 12, 0), at(t, U, 2026, 3, 7, 12, 0), at(t, U, 2026, 4, 5, 12, 0)},
		},
		{
			name:     "COUNT includes EXDATEd instances",
			ev:       partDay(U, at(t, U, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY;COUNT=5", at(t, U, 2026, 1, 3, 10, 0)),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 1, 10, 0), at(t, U, 2026, 1, 2, 10, 0), at(t, U, 2026, 1, 4, 10, 0), at(t, U, 2026, 1, 5, 10, 0)},
		},
		{
			name:     "EXDATE on DTSTART",
			ev:       partDay(U, at(t, U, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY;COUNT=2", at(t, U, 2026, 1, 1, 10, 0)),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 2, 10, 0)},
		},
		{
			name:     "UNTIL is inclusive",
			ev:       partDay(P, at(t, P, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY;UNTIL=20260105T090000Z"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, P, 2026, 1, 1, 10, 0), at(t, P, 2026, 1, 2, 10, 0), at(t, P, 2026, 1, 3, 10, 0), at(t, P, 2026, 1, 4, 10, 0), at(t, P, 2026, 1, 5, 10, 0)},
		},
		{
			name:     "UNTIL one second early drops the last",
			ev:       partDay(P, at(t, P, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY;UNTIL=20260105T085959Z"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, P, 2026, 1, 1, 10, 0), at(t, P, 2026, 1, 2, 10, 0), at(t, P, 2026, 1, 3, 10, 0), at(t, P, 2026, 1, 4, 10, 0)},
		},
		{
			name:     "UNTIL as a date includes that local day",
			ev:       partDay(NY, at(t, NY, 2026, 1, 1, 22, 0), 60, "FREQ=DAILY;UNTIL=20260103"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, NY, 2026, 1, 1, 22, 0), at(t, NY, 2026, 1, 2, 22, 0), at(t, NY, 2026, 1, 3, 22, 0)},
		},
		{
			name:     "INTERVAL=3 daily",
			ev:       partDay(U, at(t, U, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY;INTERVAL=3;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 1, 10, 0), at(t, U, 2026, 1, 4, 10, 0), at(t, U, 2026, 1, 7, 10, 0)},
		},
		{
			name:     "RFC 5545 WKST=MO example",
			ev:       partDay(NY, at(t, NY, 1997, 8, 5, 9, 0), 60, "FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=MO"),
			winStart: day(1997, 1, 1), winE: far,
			want: []int64{at(t, NY, 1997, 8, 5, 9, 0), at(t, NY, 1997, 8, 10, 9, 0), at(t, NY, 1997, 8, 19, 9, 0), at(t, NY, 1997, 8, 24, 9, 0)},
		},
		{
			name:     "RFC 5545 WKST=SU example",
			ev:       partDay(NY, at(t, NY, 1997, 8, 5, 9, 0), 60, "FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=SU"),
			winStart: day(1997, 1, 1), winE: far,
			want: []int64{at(t, NY, 1997, 8, 5, 9, 0), at(t, NY, 1997, 8, 17, 9, 0), at(t, NY, 1997, 8, 19, 9, 0), at(t, NY, 1997, 8, 31, 9, 0)},
		},
		{
			name:     "yearly last Sunday of March (BYMONTH + -1SU)",
			ev:       partDay(U, at(t, U, 2026, 3, 29, 10, 0), 60, "FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 3, 29, 10, 0), at(t, U, 2027, 3, 28, 10, 0), at(t, U, 2028, 3, 26, 10, 0)},
		},
		{
			name:     "yearly 20th Monday of the year (RFC example)",
			ev:       partDay(NY, at(t, NY, 1997, 5, 19, 9, 0), 60, "FREQ=YEARLY;BYDAY=20MO;COUNT=3"),
			winStart: day(1997, 1, 1), winE: far,
			want: []int64{at(t, NY, 1997, 5, 19, 9, 0), at(t, NY, 1998, 5, 18, 9, 0), at(t, NY, 1999, 5, 17, 9, 0)},
		},
		{
			name:     "yearly on Feb 29 only in leap years",
			ev:       partDay(U, at(t, U, 2024, 2, 29, 10, 0), 60, "FREQ=YEARLY;COUNT=3"),
			winStart: day(2024, 1, 1), winE: far,
			want: []int64{at(t, U, 2024, 2, 29, 10, 0), at(t, U, 2028, 2, 29, 10, 0), at(t, U, 2032, 2, 29, 10, 0)},
		},
		{
			name:     "yearly BYMONTH=1,7 on DTSTART's day",
			ev:       partDay(U, at(t, U, 2026, 1, 15, 10, 0), 60, "FREQ=YEARLY;BYMONTH=1,7;COUNT=4"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 15, 10, 0), at(t, U, 2026, 7, 15, 10, 0), at(t, U, 2027, 1, 15, 10, 0), at(t, U, 2027, 7, 15, 10, 0)},
		},
		{
			name:     "Friday the 13th (BYDAY + BYMONTHDAY)",
			ev:       partDay(U, at(t, U, 2026, 2, 13, 10, 0), 60, "FREQ=MONTHLY;BYDAY=FR;BYMONTHDAY=13;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 2, 13, 10, 0), at(t, U, 2026, 3, 13, 10, 0), at(t, U, 2026, 11, 13, 10, 0)},
		},
		{
			name:     "daily BYDAY filter (weekdays)",
			ev:       partDay(U, at(t, U, 2026, 1, 2, 10, 0), 60, "FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 2, 10, 0), at(t, U, 2026, 1, 5, 10, 0), at(t, U, 2026, 1, 6, 10, 0)},
		},
		{
			name:     "DTSTART not matching the rule still counts first",
			ev:       partDay(U, at(t, U, 2026, 1, 1, 10, 0), 60, "FREQ=WEEKLY;BYDAY=MO;COUNT=3"),
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{at(t, U, 2026, 1, 1, 10, 0), at(t, U, 2026, 1, 5, 10, 0), at(t, U, 2026, 1, 12, 10, 0)},
		},
		{
			name:     "COUNT=0 is empty",
			ev:       partDay(U, at(t, U, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY;COUNT=0"),
			winStart: day(2026, 1, 1), winE: far,
			want: nil,
		},
		{
			name:     "old unbounded daily series jumps to the window",
			ev:       partDay(P, at(t, P, 1990, 1, 1, 9, 0), 60, "FREQ=DAILY"),
			winStart: at(t, P, 2026, 6, 1, 0, 0), winE: at(t, P, 2026, 6, 3, 0, 0),
			want: []int64{at(t, P, 2026, 6, 1, 9, 0), at(t, P, 2026, 6, 2, 9, 0)},
		},
		{
			name:     "old unbounded monthly series with interval",
			ev:       partDay(U, at(t, U, 1980, 1, 15, 9, 0), 60, "FREQ=MONTHLY;INTERVAL=5"),
			winStart: day(2026, 1, 1), winE: day(2027, 1, 1),
			// Months since 1980-01: 2026-01 is 552 = 110*5+2, so 555 and 560.
			want: []int64{at(t, U, 2026, 4, 15, 9, 0), at(t, U, 2026, 9, 15, 9, 0)},
		},
		{
			name:     "old unbounded weekly series",
			ev:       partDay(U, at(t, U, 2001, 1, 1, 9, 0), 60, "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO"),
			winStart: day(2026, 6, 1), winE: day(2026, 6, 20),
			// 2001-01-01 and 2026-06-01 are 9282 days = 1326 weeks apart (even).
			want: []int64{at(t, U, 2026, 6, 1, 9, 0), at(t, U, 2026, 6, 15, 9, 0)},
		},
		{
			name:     "multi-day occurrence that started before the window overlaps it",
			ev:       partDay(U, at(t, U, 2026, 1, 5, 10, 0), 3*24*60, "FREQ=WEEKLY"),
			winStart: day(2026, 1, 14), winE: day(2026, 1, 15),
			want: []int64{at(t, U, 2026, 1, 12, 10, 0)},
		},
		{
			name:     "max caps the result",
			ev:       partDay(U, at(t, U, 2026, 1, 1, 10, 0), 60, "FREQ=DAILY"),
			winStart: day(2026, 1, 1), winE: far, max: 3,
			want: []int64{at(t, U, 2026, 1, 1, 10, 0), at(t, U, 2026, 1, 2, 10, 0), at(t, U, 2026, 1, 3, 10, 0)},
		},
		{
			name:     "full-day weekly",
			ev:       Event{StartTime: day(2026, 6, 1), EndTime: day(2026, 6, 2), FullDay: true, StartTZ: "Pacific/Auckland", RRule: "FREQ=WEEKLY;COUNT=3"},
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{day(2026, 6, 1), day(2026, 6, 8), day(2026, 6, 15)},
		},
		{
			name:     "full-day UNTIL date and EXDATE",
			ev:       Event{StartTime: day(2026, 6, 1), EndTime: day(2026, 6, 2), FullDay: true, RRule: "FREQ=DAILY;UNTIL=20260604", Exdates: []int64{day(2026, 6, 2)}},
			winStart: day(2026, 1, 1), winE: far,
			want: []int64{day(2026, 6, 1), day(2026, 6, 3), day(2026, 6, 4)},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Occurrences(c.ev, c.winStart, c.winE, c.max)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(starts(got), c.want) {
				t.Fatalf("got  %v\nwant %v", fmtTimes(starts(got)), fmtTimes(c.want))
			}
			dur := c.ev.EndTime - c.ev.StartTime
			for _, o := range got {
				if c.ev.FullDay && o.End-o.Start != dur {
					t.Errorf("full-day occurrence %v lasts %d s, want %d", fmtTimes([]int64{o.Start}), o.End-o.Start, dur)
				}
			}
		})
	}
}

func TestOccurrenceEndKeepsWallClockDuration(t *testing.T) {
	// A weekly 09:00-10:00 Paris meeting is 09:00-10:00 after the DST change.
	start := at(t, "Europe/Paris", 2026, 3, 23, 9, 0)
	ev := Event{StartTime: start, EndTime: start + 3600, StartTZ: "Europe/Paris", RRule: "FREQ=WEEKLY"}
	got, err := Occurrences(ev, day(2026, 3, 29), day(2026, 4, 5), 0)
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if want := at(t, "Europe/Paris", 2026, 3, 30, 10, 0); got[0].End != want {
		t.Fatalf("end %v, want %v", fmtTimes([]int64{got[0].End}), fmtTimes([]int64{want}))
	}
}

func TestOccurrencesErrors(t *testing.T) {
	base := Event{StartTime: day(2026, 1, 1), EndTime: day(2026, 1, 1) + 3600}
	for _, rr := range []string{
		"FREQ=YEARLY;BYYEARDAY=100",
		"FREQ=YEARLY;BYWEEKNO=20",
		"FREQ=HOURLY",
		"FREQ=DAILY;BYHOUR=9",
	} {
		ev := base
		ev.RRule = rr
		if _, err := Occurrences(ev, 0, day(2030, 1, 1), 0); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", rr, err)
		}
	}
	for _, rr := range []string{
		"BYDAY=MO",
		"FREQ=FORTNIGHTLY",
		"FREQ=DAILY;COUNT=3;UNTIL=20270101",
		"FREQ=WEEKLY;BYDAY=2MO",
		"FREQ=MONTHLY;BYMONTHDAY=0",
		"FREQ=MONTHLY;BYMONTHDAY=32",
		"FREQ=DAILY;INTERVAL=0",
		"FREQ=DAILY;UNTIL=2027",
		"FREQ=DAILY;FREQ=WEEKLY",
		"FREQ=DAILY;garbage",
	} {
		ev := base
		ev.RRule = rr
		if _, err := Occurrences(ev, 0, day(2030, 1, 1), 0); err == nil || errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want a parse error", rr, err)
		}
	}
	ev := base
	ev.StartTZ = "Mars/Olympus_Mons"
	if _, err := Occurrences(ev, 0, day(2030, 1, 1), 0); err == nil {
		t.Error("unknown time zone accepted")
	}
}

func TestHostileRulesTerminate(t *testing.T) {
	start := at(t, "UTC", 2026, 1, 1, 10, 0)
	for _, rr := range []string{
		"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30",                 // never matches
		"FREQ=MONTHLY;BYMONTHDAY=31;BYMONTH=4,6,9,11",         // never matches
		"FREQ=DAILY;COUNT=1000000",                            // huge COUNT
		"FREQ=YEARLY;BYDAY=MO,TU,WE,TH,FR,SA,SU;COUNT=999999", // many candidates per period
		"FREQ=DAILY;INTERVAL=1;BYDAY=5MO",                     // invalid, but must not hang
	} {
		ev := Event{StartTime: start, EndTime: start + 60, RRule: rr}
		t0 := time.Now()
		_, _ = Occurrences(ev, day(9000, 1, 1), day(9999, 12, 31), 0)
		_, _ = Occurrences(ev, 0, day(9999, 12, 31), 0)
		if d := time.Since(t0); d > 2*time.Second {
			t.Errorf("%s took %v", rr, d)
		}
	}
}

func TestBusySlots(t *testing.T) {
	const U = "UTC"
	rid := at(t, U, 2026, 6, 8, 10, 0)
	master := Event{UID: "a", StartTime: at(t, U, 2026, 6, 1, 10, 0), EndTime: at(t, U, 2026, 6, 1, 11, 0), RRule: "FREQ=WEEKLY;COUNT=3"}
	override := Event{UID: "a", StartTime: at(t, U, 2026, 6, 8, 14, 0), EndTime: at(t, U, 2026, 6, 8, 15, 0), RecurrenceID: &rid}
	otherUID := Event{UID: "b", StartTime: at(t, U, 2026, 6, 8, 10, 0), EndTime: at(t, U, 2026, 6, 8, 11, 0)}

	got := BusySlots([]Event{override, master, otherUID}, day(2026, 6, 1), day(2026, 6, 30), U)
	want := []Slot{
		{Start: at(t, U, 2026, 6, 1, 10, 0), End: at(t, U, 2026, 6, 1, 11, 0)},
		{Start: at(t, U, 2026, 6, 8, 10, 0), End: at(t, U, 2026, 6, 8, 11, 0)}, // UID b, not removed
		{Start: at(t, U, 2026, 6, 8, 14, 0), End: at(t, U, 2026, 6, 8, 15, 0)},
		{Start: at(t, U, 2026, 6, 15, 10, 0), End: at(t, U, 2026, 6, 15, 11, 0)},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if master.Exdates != nil {
		t.Fatal("BusySlots mutated its input")
	}

	// Full-day events are selected by the viewer's local dates and returned
	// as midnight-UTC floating dates.
	const AKL = "Pacific/Auckland"
	fd := Event{UID: "c", StartTime: day(2026, 6, 10), EndTime: day(2026, 6, 11), FullDay: true}
	viewStart, viewEnd := at(t, AKL, 2026, 6, 10, 0, 0), at(t, AKL, 2026, 6, 11, 0, 0)
	got = BusySlots([]Event{fd}, viewStart, viewEnd, AKL)
	if want := []Slot{{Start: day(2026, 6, 10), End: day(2026, 6, 11), FullDay: true}}; !slices.Equal(got, want) {
		t.Fatalf("full-day: got %+v want %+v", got, want)
	}
	if got[0].Type() != TypeFullDayIn {
		t.Fatalf("type %d", got[0].Type())
	}
	// The next Auckland day does not include it, although the instant window
	// (June 10 12:00Z - June 11 12:00Z) overlaps June 10 UTC.
	if got := BusySlots([]Event{fd}, viewEnd, at(t, AKL, 2026, 6, 12, 0, 0), AKL); len(got) != 0 {
		t.Fatalf("full-day leaked into next local day: %+v", got)
	}

	// Started before the window.
	long := Event{StartTime: day(2026, 6, 8), EndTime: day(2026, 6, 12), FullDay: true}
	part := Event{StartTime: at(t, AKL, 2026, 6, 9, 22, 0), EndTime: at(t, AKL, 2026, 6, 10, 2, 0), StartTZ: AKL}
	got = BusySlots([]Event{long, part}, viewStart, viewEnd, AKL)
	types := []int{}
	for _, s := range got {
		types = append(types, s.Type())
	}
	slices.Sort(types)
	if !slices.Equal(types, []int{TypePartialDayBefore, TypeFullDayBefore}) {
		t.Fatalf("types %v for %+v", types, got)
	}

	// Unsupported rule falls back to the first occurrence.
	odd := Event{StartTime: at(t, U, 2026, 6, 2, 9, 0), EndTime: at(t, U, 2026, 6, 2, 10, 0), RRule: "FREQ=YEARLY;BYYEARDAY=1"}
	if got := BusySlots([]Event{odd}, day(2026, 6, 1), day(2026, 7, 1), "Not/AZone"); len(got) != 1 || got[0].Start != odd.StartTime {
		t.Fatalf("fallback: %+v", got)
	}
}

func TestParseTrigger(t *testing.T) {
	good := map[string]Trigger{
		"-PT15M":    {Negative: true, Minutes: 15},
		"-P1D":      {Negative: true, Days: 1},
		"-P1W":      {Negative: true, Weeks: 1},
		"PT9H":      {Hours: 9},
		"-PT15H":    {Negative: true, Hours: 15},
		"+PT0S":     {},
		"-PT0M":     {Negative: true},
		"-P1DT2H":   {Negative: true, Days: 1, Hours: 2},
		"P2W3D":     {Weeks: 2, Days: 3},
		"-p6dt15h":  {Negative: true, Days: 6, Hours: 15},
		"PT1H30M5S": {Hours: 1, Minutes: 30, Seconds: 5},
	}
	for s, want := range good {
		got, err := ParseTrigger(s)
		if err != nil || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", s, got, err, want)
		}
		back, err := ParseTrigger(got.String())
		if err != nil || back != got {
			t.Errorf("%q: String %q does not round-trip", s, got.String())
		}
	}
	for _, s := range []string{"", "P", "PT", "-PT", "15M", "-15M", "PT1D", "P1H", "PT1M1M", "P99999999D", "P1DT", "P1D2", "--PT1M", "PTM", "P1Y"} {
		if _, err := ParseTrigger(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestAlarmTimes(t *testing.T) {
	const P = "Europe/Paris"
	// Part-day event on the Paris spring-forward day at 09:00 CEST.
	start := at(t, P, 2026, 3, 29, 9, 0)
	ev := Event{StartTime: start, EndTime: start + 3600, StartTZ: P}
	got := AlarmTimes(ev, []string{"-P1D", "-PT24H", "-PT15M", "bogus"}, day(2026, 3, 1), day(2026, 4, 1), "America/New_York")
	want := []Alarm{
		{Start: start, Fire: at(t, "UTC", 2026, 3, 28, 7, 0), Trigger: "-PT24H"}, // exact 24h: 08:00 CET
		{Start: start, Fire: at(t, P, 2026, 3, 28, 9, 0), Trigger: "-P1D"},       // nominal day: 09:00 CET
		{Start: start, Fire: start - 900, Trigger: "-PT15M"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("part-day:\n got %+v\nwant %+v", got, want)
	}

	// Full-day: triggers count from local midnight in the viewer's zone.
	fd := Event{StartTime: day(2026, 6, 10), EndTime: day(2026, 6, 11), FullDay: true}
	got = AlarmTimes(fd, []string{"-PT15H", "PT9H", "-P1W"}, day(2026, 5, 1), day(2026, 7, 1), P)
	mid := at(t, P, 2026, 6, 10, 0, 0)
	want = []Alarm{
		{Start: mid, Fire: at(t, P, 2026, 6, 3, 0, 0), Trigger: "-P1W"},
		{Start: mid, Fire: at(t, P, 2026, 6, 9, 9, 0), Trigger: "-PT15H"},
		{Start: mid, Fire: at(t, P, 2026, 6, 10, 9, 0), Trigger: "PT9H"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("full-day:\n got %+v\nwant %+v", got, want)
	}

	// Full-day across DST: "-PT15H" before March 29 is 09:00 CET on the 28th.
	fd2 := Event{StartTime: day(2026, 3, 29), EndTime: day(2026, 3, 30), FullDay: true}
	got = AlarmTimes(fd2, []string{"-PT15H"}, day(2026, 3, 1), day(2026, 4, 1), P)
	if len(got) != 1 || got[0].Fire != at(t, P, 2026, 3, 28, 9, 0) {
		t.Fatalf("full-day DST: %+v", got)
	}

	// Recurring: only fire times inside the window, including an occurrence
	// that starts just after the window end whose alarm fires inside it.
	r := at(t, P, 2026, 6, 1, 9, 0)
	weekly := Event{StartTime: r, EndTime: r + 3600, StartTZ: P, RRule: "FREQ=WEEKLY", Exdates: []int64{at(t, P, 2026, 6, 15, 9, 0)}}
	winStart, winEnd := at(t, P, 2026, 6, 8, 8, 50), at(t, P, 2026, 6, 22, 8, 50)
	got = AlarmTimes(weekly, []string{"-PT15M", "-P1D"}, winStart, winEnd, P)
	// June 8: -PT15M fires 08:45 (before window); -P1D fired June 7. June 15 is
	// excluded. June 22: -P1D fires June 21 (inside), -PT15M 08:45 June 22 (inside).
	want = []Alarm{
		{Start: at(t, P, 2026, 6, 22, 9, 0), Fire: at(t, P, 2026, 6, 21, 9, 0), Trigger: "-P1D"},
		{Start: at(t, P, 2026, 6, 22, 9, 0), Fire: at(t, P, 2026, 6, 22, 8, 45), Trigger: "-PT15M"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("recurring:\n got %+v\nwant %+v", got, want)
	}

	// Overrides via ApplyOverrides: the moved occurrence fires at its new time.
	rid := at(t, P, 2026, 6, 8, 9, 0)
	moved := Event{UID: "u", StartTime: at(t, P, 2026, 6, 8, 15, 0), EndTime: at(t, P, 2026, 6, 8, 16, 0), StartTZ: P, RecurrenceID: &rid}
	weekly.UID, weekly.Exdates = "u", nil
	var all []Alarm
	for _, e := range ApplyOverrides([]Event{weekly, moved}) {
		all = append(all, AlarmTimes(e, []string{"-PT15M"}, day(2026, 6, 8), day(2026, 6, 9), P)...)
	}
	if len(all) != 1 || all[0].Fire != at(t, P, 2026, 6, 8, 14, 45) {
		t.Fatalf("override: %+v", all)
	}
}
