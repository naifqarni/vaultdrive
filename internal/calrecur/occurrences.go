// Package calrecur expands calendar events from their cleartext metadata
// (the fields of Proton's CalendarEventMetadata) into concrete occurrences,
// for the server-side features that cannot decrypt event content: free/busy
// schedules and alarm (reminder) times.
//
// Recurrence follows RFC 5545 as Proton's web client applies it
// (packages/calendar/recurrence/recurring.ts): occurrences are generated on the
// wall clock of the start time zone, so a 09:00 weekly event stays at 09:00
// across DST changes; the end is start wall clock + duration, read in the
// start time zone again; EXDATEs and RECURRENCE-IDs match the occurrence's
// start instant. Full-day events are floating dates carried as midnight UTC.
//
// All loops are bounded (MaxIterations) so a hostile RRULE cannot pin a CPU.
package calrecur

import (
	"errors"
	"slices"
)

// Event is the cleartext metadata of one calendar event.
type Event struct {
	// StartTime and EndTime are unix seconds. For FullDay events they are
	// midnight UTC of the start date and of the exclusive end date.
	StartTime, EndTime int64
	// StartTZ and EndTZ are IANA time zone names ("" means UTC). Ignored for
	// FullDay events.
	StartTZ, EndTZ string
	FullDay        bool
	// RRule is an RFC 5545 RECUR value, e.g.
	// "FREQ=WEEKLY;BYDAY=MO,WE;UNTIL=20270101T000000Z"; empty for a single event.
	RRule string
	// Exdates are excluded occurrence starts, unix seconds (midnight UTC for
	// FullDay events).
	Exdates []int64
	UID     string
	// RecurrenceID, when set, marks this event as a single-edit exception that
	// replaces the occurrence of the same-UID series starting at that instant.
	RecurrenceID *int64
}

// Occurrence is one instance of an event, in unix seconds. For FullDay events
// Start and End are midnight UTC of the (floating) start date and of the
// exclusive end date.
type Occurrence struct {
	Start, End int64
}

const (
	// MaxIterations caps the periods plus candidate dates examined by one
	// Occurrences call.
	MaxIterations = 10000
	// DefaultMax is used when Occurrences is called with limit <= 0.
	DefaultMax = 1000
	// maxYear stops expansion at Proton's MAXIMUM_DATE year.
	maxYear = 9999
)

// ErrIterationLimit is returned, with the occurrences found so far, when an
// expansion hits MaxIterations.
var ErrIterationLimit = errors.New("calrecur: recurrence expansion iteration limit reached")

// Occurrences returns the occurrences of ev that overlap [winStart, winEnd)
// (a zero-length occurrence overlaps when it starts inside the window), in
// ascending order, at most limit of them (DefaultMax when limit <= 0).
//
// For FullDay events the window is compared with the floating dates as
// midnight UTC; callers that think in a viewer's time zone should pass that
// zone's wall clock as if it were UTC (BusySlots and AlarmTimes do).
//
// An RRULE using parts this package cannot expand yields an error wrapping
// ErrUnsupported; a malformed one, or an unknown StartTZ, yields another
// error. Either way callers can fall back to the first occurrence
// (StartTime..EndTime). If MaxIterations is hit, the occurrences found so far
// are returned together with ErrIterationLimit.
func Occurrences(ev Event, winStart, winEnd int64, limit int) ([]Occurrence, error) {
	if limit <= 0 {
		limit = DefaultMax
	}
	if !inRange(ev.StartTime) || !inRange(ev.EndTime) {
		return nil, errors.New("calrecur: event time out of range")
	}
	winStart, winEnd = clampTime(winStart), clampTime(winEnd)
	if winEnd <= winStart {
		return nil, nil
	}
	x, err := newExpander(ev)
	if err != nil {
		return nil, err
	}
	if ev.RRule == "" {
		s, e := x.at(x.startDay)
		if overlaps(s, e, winStart, winEnd) {
			return []Occurrence{{s, e}}, nil
		}
		return nil, nil
	}
	r, err := parseRule(ev.RRule)
	if err != nil {
		return nil, err
	}
	return x.expand(r, ev.Exdates, winStart, winEnd, limit)
}

// Supported instants: 0001-01-01 to 9999-12-31, as in Proton.
const (
	minUnix = -62135596800
	maxUnix = 253402300799
)

func inRange(t int64) bool { return t >= minUnix && t <= maxUnix }

func clampTime(t int64) int64 { return min(max(t, minUnix-86400*400), maxUnix+86400*400) }

func overlaps(s, e, winStart, winEnd int64) bool {
	if e > s {
		return s < winEnd && e > winStart
	}
	return s >= winStart && s < winEnd
}

// expander holds the event geometry in wall-clock terms.
type expander struct {
	wallLoc  locLike
	startDay int64 // local date of DTSTART, days since epoch
	tod      int64 // DTSTART seconds into the local day
	dur      int64 // seconds; whole days for FullDay
}

func newExpander(ev Event) (*expander, error) {
	x := &expander{}
	if ev.FullDay {
		x.wallLoc = locLike{}
	} else {
		loc, err := loadLocation(ev.StartTZ)
		if err != nil {
			return nil, err
		}
		x.wallLoc = locLike{loc}
	}
	wall := x.wallLoc.toWall(ev.StartTime)
	x.startDay = floorDiv(wall, 86400)
	x.tod = wall - x.startDay*86400
	x.dur = ev.EndTime - ev.StartTime
	if ev.FullDay {
		days := floorDiv(x.dur+86399, 86400)
		if days < 1 {
			days = 1
		}
		x.dur = days * 86400
	} else if x.dur < 0 {
		x.dur = 0
	}
	return x, nil
}

// at returns the occurrence starting on local date day.
func (x *expander) at(day int64) (start, end int64) {
	wall := day*86400 + x.tod
	start = x.wallLoc.toUnix(wall)
	// As in Proton's fillOccurrencesBetween: end = (local start + duration)
	// read in the start time zone.
	end = x.wallLoc.toUnix(wall + x.dur)
	if end < start {
		end = start
	}
	return start, end
}

func (x *expander) expand(r *rule, exdates []int64, winStart, winEnd int64, limit int) ([]Occurrence, error) {
	if r.hasCount && r.count == 0 {
		return nil, nil // ICAL.js ignores COUNT=0; Proton treats it as empty
	}
	ex := make(map[int64]struct{}, len(exdates))
	for _, d := range exdates {
		ex[d] = struct{}{}
	}
	endWallDay := floorDiv(x.wallLoc.toWall(winEnd), 86400) + 1

	var out []Occurrence
	produced := 0 // occurrences generated so far, for COUNT (EXDATEs count too)

	// accept handles one candidate local date; it reports whether expansion
	// must stop.
	accept := func(day int64) (stop bool) {
		wall := day*86400 + x.tod
		s, e := x.at(day)
		switch r.untilKind {
		case untilUTC:
			if s > r.untilUnix {
				return true
			}
		case untilDate:
			if day > r.untilDay {
				return true
			}
		case untilFloating:
			if wall > r.untilDay*86400+r.untilSec {
				return true
			}
		}
		produced++
		if r.hasCount && produced > r.count {
			return true
		}
		if s >= winEnd {
			return true
		}
		if _, skip := ex[s]; skip {
			return false
		}
		if overlaps(s, e, winStart, winEnd) {
			out = append(out, Occurrence{s, e})
			if len(out) >= limit {
				return true
			}
		}
		return false
	}

	// DTSTART is always the first instance (RFC 5545 3.8.5.3), even when it
	// does not match the rule.
	if accept(x.startDay) {
		return out, nil
	}

	g := newGenerator(r, x.startDay)
	k := int64(0)
	if !r.hasCount {
		// Without COUNT nothing before the window matters: jump close to it.
		target := floorDiv(x.wallLoc.toWall(winStart)-x.dur, 86400) - 2
		k = g.periodsBefore(target)
	}
	iterations := 0
	var buf []int64
	for ; ; k++ {
		iterations++
		if iterations > MaxIterations {
			return out, ErrIterationLimit
		}
		first, ok := g.periodStart(k)
		if !ok || first > endWallDay {
			return out, nil
		}
		buf = g.candidates(k, buf[:0])
		buf = applySetPos(buf, r.bySetPos)
		for _, day := range buf {
			iterations++
			if day <= x.startDay {
				continue
			}
			if accept(day) {
				return out, nil
			}
		}
	}
}

// generator produces the candidate local dates of each recurrence period.
type generator struct {
	r          *rule
	startDay   int64
	startY     int
	startM     int
	startD     int
	weekStart  int64 // first day of DTSTART's week (per WKST)
	startMonth int64 // DTSTART year*12 + month-1
}

func newGenerator(r *rule, startDay int64) *generator {
	y, m, d := daysToCivil(startDay)
	return &generator{
		r: r, startDay: startDay, startY: y, startM: m, startD: d,
		weekStart:  startDay - int64((weekdayOf(startDay)-r.wkst+7)%7),
		startMonth: int64(y)*12 + int64(m-1),
	}
}

// periodsBefore returns a period index whose periods all start no later than
// target, so expansion can begin there without missing occurrences.
func (g *generator) periodsBefore(target int64) int64 {
	if target <= g.startDay {
		return 0
	}
	iv := int64(g.r.interval)
	var k int64
	switch g.r.freq {
	case freqDaily:
		k = (target - g.startDay) / iv
	case freqWeekly:
		k = (target - g.weekStart) / (7 * iv)
	case freqMonthly:
		ty, tm, _ := daysToCivil(target)
		k = (int64(ty)*12 + int64(tm-1) - g.startMonth) / iv
	case freqYearly:
		ty, _, _ := daysToCivil(target)
		k = int64(ty-g.startY) / iv
	}
	if k > 0 {
		k--
	}
	return k
}

// periodStart returns the first local date of period k; ok is false once
// the period lies past 9999-12-31.
func (g *generator) periodStart(k int64) (int64, bool) {
	iv := int64(g.r.interval)
	var day int64
	switch g.r.freq {
	case freqDaily:
		day = g.startDay + k*iv
	case freqWeekly:
		day = g.weekStart + 7*k*iv
	case freqMonthly:
		mi := g.startMonth + k*iv
		if mi/12 > maxYear {
			return 0, false
		}
		day = civilToDays(int(mi/12), int(mi%12)+1, 1)
	case freqYearly:
		y := int64(g.startY) + k*iv
		if y > maxYear {
			return 0, false
		}
		day = civilToDays(int(y), 1, 1)
	}
	return day, day <= maxDay
}

func (g *generator) candidates(k int64, buf []int64) []int64 {
	r := g.r
	iv := int64(r.interval)
	switch r.freq {
	case freqDaily:
		day := g.startDay + k*iv
		y, m, d := daysToCivil(day)
		if g.monthOK(m) && monthDayOK(r.byMonthDay, d, daysIn(y, m)) && weekdayOK(r.byDay, weekdayOf(day)) {
			buf = append(buf, day)
		}
	case freqWeekly:
		ws := g.weekStart + 7*k*iv
		for i := int64(0); i < 7; i++ {
			day := ws + i
			wd := weekdayOf(day)
			if len(r.byDay) > 0 {
				if !weekdayOK(r.byDay, wd) {
					continue
				}
			} else if wd != weekdayOf(g.startDay) {
				continue
			}
			_, m, _ := daysToCivil(day)
			if g.monthOK(m) {
				buf = append(buf, day)
			}
		}
	case freqMonthly:
		mi := g.startMonth + k*iv
		y, m := int(mi/12), int(mi%12)+1
		if g.monthOK(m) {
			buf = g.inScope(buf, y, m, m)
		}
	case freqYearly:
		y := g.startY + int(k*iv)
		switch {
		case len(r.byMonth) > 0:
			months := slices.Clone(r.byMonth)
			slices.Sort(months)
			months = slices.Compact(months)
			for _, m := range months {
				buf = g.inScope(buf, y, m, m)
			}
		case len(r.byMonthDay) > 0 || len(r.byDay) > 0:
			buf = g.inScope(buf, y, 1, 12)
		default:
			if g.startD <= daysIn(y, g.startM) {
				buf = append(buf, civilToDays(y, g.startM, g.startD))
			}
		}
	}
	return buf
}

// inScope appends the matching dates of months m1..m2 of year y; that span
// is the scope BYDAY ordinals count in (a month, or the whole year for
// YEARLY without BYMONTH).
func (g *generator) inScope(buf []int64, y, m1, m2 int) []int64 {
	r := g.r
	if len(r.byMonthDay) == 0 && len(r.byDay) == 0 {
		// Plain MONTHLY / YEARLY+BYMONTH: DTSTART's day of month, skipping
		// months that are too short (RFC 5545: invalid dates are ignored).
		for m := m1; m <= m2; m++ {
			if g.startD <= daysIn(y, m) {
				buf = append(buf, civilToDays(y, m, g.startD))
			}
		}
		return buf
	}
	scopeStart := civilToDays(y, m1, 1)
	scopeEnd := civilToDays(y, m2, daysIn(y, m2)) + 1
	scopeLen := scopeEnd - scopeStart
	m, dom, dim := m1, 0, daysIn(y, m1)
	wd := (weekdayOf(scopeStart) + 6) % 7
	for day := scopeStart; day < scopeEnd; day++ {
		// Track month, day of month and weekday incrementally.
		dom++
		wd = (wd + 1) % 7
		if dom > dim {
			m, dom = m+1, 1
			dim = daysIn(y, m)
		}
		if !monthDayOK(r.byMonthDay, dom, dim) {
			continue
		}
		if len(r.byDay) > 0 {
			idx := day - scopeStart
			pos := int(idx/7) + 1
			neg := -(int((scopeLen-1-idx)/7) + 1)
			ok := false
			for _, bd := range r.byDay {
				if bd.weekday == wd && (bd.n == 0 || bd.n == pos || bd.n == neg) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		buf = append(buf, day)
	}
	return buf
}

func (g *generator) monthOK(m int) bool {
	return len(g.r.byMonth) == 0 || slices.Contains(g.r.byMonth, m)
}

func monthDayOK(list []int, d, dim int) bool {
	if len(list) == 0 {
		return true
	}
	for _, v := range list {
		if v > 0 && v == d || v < 0 && dim+v+1 == d {
			return true
		}
	}
	return false
}

func weekdayOK(list []byDay, wd int) bool {
	if len(list) == 0 {
		return true
	}
	for _, bd := range list {
		if bd.weekday == wd {
			return true
		}
	}
	return false
}

// applySetPos keeps the BYSETPOS-selected members of a sorted candidate set.
func applySetPos(days []int64, setPos []int) []int64 {
	if len(setPos) == 0 || len(days) == 0 {
		return days
	}
	n := len(days)
	picked := make([]int64, 0, len(setPos))
	for _, p := range setPos {
		i := p - 1
		if p < 0 {
			i = n + p
		}
		if i >= 0 && i < n {
			picked = append(picked, days[i])
		}
	}
	slices.Sort(picked)
	picked = slices.Compact(picked)
	return append(days[:0], picked...)
}
