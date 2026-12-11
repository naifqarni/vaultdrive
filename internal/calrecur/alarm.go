package calrecur

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Trigger is a parsed RFC 5545 duration as used by VALARM TRIGGER (relative to
// the event start), e.g. "-PT15M", "-P1D", "-P1W", "PT9H", "-PT15H".
type Trigger struct {
	Negative                             bool
	Weeks, Days, Hours, Minutes, Seconds int64
}

const maxTriggerPart = 10_000_000

// ParseTrigger parses an iCalendar duration: [+|-]P[nW][nD][T[nH][nM][nS]].
// Weeks may be combined with other units (ICAL.js accepts that too).
func ParseTrigger(s string) (Trigger, error) {
	var t Trigger
	bad := fmt.Errorf("calrecur: bad trigger %q", s)
	in := strings.ToUpper(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(in, "-"):
		t.Negative, in = true, in[1:]
	case strings.HasPrefix(in, "+"):
		in = in[1:]
	}
	if !strings.HasPrefix(in, "P") {
		return t, bad
	}
	in = in[1:]
	inTime, got := false, false
	seen := map[byte]bool{}
	for in != "" {
		if in[0] == 'T' {
			if inTime {
				return t, bad
			}
			inTime, in = true, in[1:]
			if in == "" {
				return t, bad
			}
			continue
		}
		i := 0
		for i < len(in) && in[i] >= '0' && in[i] <= '9' {
			i++
		}
		if i == 0 || i == len(in) || i > 8 {
			return t, bad
		}
		n, _ := strconv.ParseInt(in[:i], 10, 64)
		if n > maxTriggerPart {
			return t, bad
		}
		unit := in[i]
		key := unit
		if inTime {
			key = unit + 32 // distinguish M (minutes) from a date-part M
		}
		if seen[key] {
			return t, bad
		}
		seen[key] = true
		switch {
		case !inTime && unit == 'W':
			t.Weeks = n
		case !inTime && unit == 'D':
			t.Days = n
		case inTime && unit == 'H':
			t.Hours = n
		case inTime && unit == 'M':
			t.Minutes = n
		case inTime && unit == 'S':
			t.Seconds = n
		default:
			return t, bad
		}
		got = true
		in = in[i+1:]
	}
	if !got {
		return t, bad
	}
	return t, nil
}

func (t Trigger) sign() int64 {
	if t.Negative {
		return -1
	}
	return 1
}

// nominalDays is the signed day part (weeks and days are nominal: they move
// the wall clock, so "-P1D" fires at the same local time the day before even
// across a DST change).
func (t Trigger) nominalDays() int64 { return t.sign() * (t.Weeks*7 + t.Days) }

// exactSeconds is the signed time part, an exact duration.
func (t Trigger) exactSeconds() int64 {
	return t.sign() * (t.Hours*3600 + t.Minutes*60 + t.Seconds)
}

// String formats the trigger canonically ("-PT15M", "-P1W", "PT0S").
func (t Trigger) String() string {
	var b strings.Builder
	if t.Negative {
		b.WriteByte('-')
	}
	b.WriteByte('P')
	if t.Weeks != 0 {
		fmt.Fprintf(&b, "%dW", t.Weeks)
	}
	if t.Days != 0 {
		fmt.Fprintf(&b, "%dD", t.Days)
	}
	if t.Hours != 0 || t.Minutes != 0 || t.Seconds != 0 || (t.Weeks == 0 && t.Days == 0) {
		b.WriteByte('T')
		if t.Hours != 0 {
			fmt.Fprintf(&b, "%dH", t.Hours)
		}
		if t.Minutes != 0 {
			fmt.Fprintf(&b, "%dM", t.Minutes)
		}
		if t.Seconds != 0 || (t.Hours == 0 && t.Minutes == 0) {
			fmt.Fprintf(&b, "%dS", t.Seconds)
		}
	}
	return b.String()
}

// Alarm is one reminder occurrence.
type Alarm struct {
	// Start is the instant the event occurrence starts; for a full-day event,
	// local midnight of its date in the viewer's time zone.
	Start int64
	// Fire is when the reminder goes off. This is what Proton's CalendarAlarm
	// calls Occurrence; the client derives the event start back from
	// Occurrence - Trigger (getNextEventTime).
	Fire int64
	// Trigger is the trigger string as given.
	Trigger string
}

// AlarmTimes returns the reminders of ev whose fire time lies in
// [winStart, winEnd), sorted by fire time (then occurrence, then trigger).
//
// For part-day events a trigger is applied to the occurrence start: its
// weeks/days on the wall clock of StartTZ, its hours/minutes/seconds as an
// exact duration (RFC 5545 3.3.6). Full-day events are floating, so the
// trigger is applied wholly on the viewer's wall clock from local midnight
// of the date: "-PT15H" fires at 09:00 the day before, "PT9H" at 09:00 on
// the day, as the client's notification editor means them.
//
// Invalid triggers are skipped. An RRULE that cannot be expanded falls back
// to the event's first occurrence. Exceptions should be resolved beforehand
// with ApplyOverrides.
func AlarmTimes(ev Event, triggers []string, winStart, winEnd int64, viewerTZ string) []Alarm {
	winStart, winEnd = clampTime(winStart), clampTime(winEnd)
	if winEnd <= winStart {
		return nil
	}
	type parsed struct {
		raw string
		t   Trigger
	}
	var trs []parsed
	var maxBefore, maxAfter int64 // how far before/after the start a trigger can fire
	for _, raw := range triggers {
		t, err := ParseTrigger(raw)
		if err != nil {
			continue
		}
		trs = append(trs, parsed{raw, t})
		off := t.nominalDays()*86400 + t.exactSeconds()
		maxBefore = max(maxBefore, -off)
		maxAfter = max(maxAfter, off)
	}
	if len(trs) == 0 {
		return nil
	}
	// Occurrence starts that can produce a fire time in the window, with
	// two days of slack for DST shifts and full-day time-zone offsets.
	const slack = 2 * 86400
	lo, hi := clampTime(winStart-maxAfter-slack), clampTime(winEnd+maxBefore+slack)

	var viewer locLike
	if loc, err := loadLocation(viewerTZ); err == nil && loc != time.UTC {
		viewer = locLike{loc}
	}
	var startLoc locLike
	if !ev.FullDay {
		if loc, err := loadLocation(ev.StartTZ); err == nil && loc != time.UTC {
			startLoc = locLike{loc}
		}
	}

	var occ []Occurrence
	if ev.FullDay {
		occ = occurrencesOrFirst(ev, viewer.toWall(lo), viewer.toWall(hi), DefaultMax)
	} else {
		occ = occurrencesOrFirst(ev, lo, hi, DefaultMax)
	}

	var out []Alarm
	for _, o := range occ {
		for _, p := range trs {
			var start, fire int64
			if ev.FullDay {
				wall := o.Start // floating midnight
				start = viewer.toUnix(wall)
				fire = viewer.toUnix(wall + p.t.nominalDays()*86400 + p.t.exactSeconds())
			} else {
				start = o.Start
				fire = start
				if d := p.t.nominalDays(); d != 0 {
					fire = startLoc.toUnix(startLoc.toWall(start) + d*86400)
				}
				fire += p.t.exactSeconds()
			}
			if fire >= winStart && fire < winEnd {
				out = append(out, Alarm{Start: start, Fire: fire, Trigger: p.raw})
			}
		}
	}
	slices.SortFunc(out, func(a, b Alarm) int {
		return cmp.Or(cmp.Compare(a.Fire, b.Fire), cmp.Compare(a.Start, b.Start), cmp.Compare(a.Trigger, b.Trigger))
	})
	return slices.Compact(out)
}
