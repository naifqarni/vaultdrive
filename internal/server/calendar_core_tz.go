package server

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	// The Calendar routes answer from Go's own copy of the time zone
	// database, so they do not depend on the zoneinfo files of the host.
	_ "time/tzdata"
)

// Time zones for the Calendar client: the list it may offer, and VTIMEZONE
// components that describe a zone's rules for events sent to other
// calendars (invitations, exports).

// maxVtimezonesPerRequest is GET_VTIMEZONES_API_LIMIT, the batch size of
// the client.
const maxVtimezonesPerRequest = 10

var (
	calendarTimezonesOnce sync.Once
	calendarTimezonesList []string
)

// calendarTimezones is calendarTimezoneNames without the zones Go does not
// know.
func calendarTimezones() []string {
	calendarTimezonesOnce.Do(func() {
		for _, name := range calendarTimezoneNames {
			if _, err := time.LoadLocation(name); err == nil {
				calendarTimezonesList = append(calendarTimezonesList, name)
			}
		}
	})
	return calendarTimezonesList
}

// getCalendarTimezones answers the client's getAllowedTimeZones: it keeps
// the zones it can parse and offers only those.
func (s *Server) getCalendarTimezones(c *ctx) (J, error) {
	return J{"Timezones": calendarTimezones()}, nil
}

// getVtimezones answers getVtimezones (Timezones[]=tzid, at most ten): a
// VTIMEZONE for each zone Go knows. Unknown zones and UTC are left out, as
// the client never asks for UTC and reads only the zones it gets.
func (s *Server) getVtimezones(c *ctx) (J, error) {
	q := c.r.URL.Query()
	tzids := append(q["Timezones[]"], q["Timezones"]...)
	if len(tzids) > maxVtimezonesPerRequest {
		return nil, errf(422, codeInvalidValue, fmt.Sprintf("At most %d time zones per request", maxVtimezonesPerRequest))
	}
	out := J{}
	now := time.Now()
	for _, tzid := range tzids {
		if tzid == "" || strings.EqualFold(tzid, "UTC") {
			continue
		}
		if v, ok := vtimezone(tzid, now); ok {
			out[tzid] = v
		}
	}
	return J{"Timezones": out}, nil
}

// tzTransition is a change of a zone's UTC offset: at is the first instant
// of the new offset; from and to are offsets in seconds.
type tzTransition struct {
	at       time.Time
	from, to int
	name     string
}

// tzTransitions lists a zone's offset changes in [from, to).
func tzTransitions(loc *time.Location, from, to time.Time) []tzTransition {
	var out []tzTransition
	offset := func(t time.Time) int { _, o := t.In(loc).Zone(); return o }
	const step = 24 * time.Hour
	prev := offset(from)
	for t := from; t.Before(to); t = t.Add(step) {
		next := t.Add(step)
		o := offset(next)
		if o == prev {
			continue
		}
		lo, hi := t, next
		for hi.Sub(lo) > time.Second {
			mid := lo.Add(hi.Sub(lo) / 2).Truncate(time.Second)
			if mid.Equal(lo) {
				break
			}
			if offset(mid) == prev {
				lo = mid
			} else {
				hi = mid
			}
		}
		name, _ := hi.In(loc).Zone()
		if hi.Before(to) && !hi.Before(from) {
			out = append(out, tzTransition{at: hi, from: prev, to: o, name: name})
		}
		prev = o
	}
	return out
}

// icsOffset formats an offset as TZOFFSETFROM and TZOFFSETTO want it.
func icsOffset(sec int) string {
	sign := "+"
	if sec < 0 {
		sign, sec = "-", -sec
	}
	h, m, s := sec/3600, sec/60%60, sec%60
	if s != 0 {
		return fmt.Sprintf("%s%02d%02d%02d", sign, h, m, s)
	}
	return fmt.Sprintf("%s%02d%02d", sign, h, m)
}

// localStart is a transition's DTSTART: the wall time just before it, in
// the offset it leaves.
func (t tzTransition) localStart() time.Time {
	return t.at.UTC().Add(time.Duration(t.from) * time.Second)
}

const icsLocal = "20060102T150405"

var icsDays = [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// tzRule is a yearly rule: in month, on the n-th weekday (n -1: the last),
// on a fixed day of the month when monthDay is not 0, or on the first
// weekday on or after day onOrAfter when that is not 0 (tzdata's
// "Sun>=2").
type tzRule struct {
	month     time.Month
	weekday   time.Weekday
	n         int
	monthDay  int
	onOrAfter int
}

func (r tzRule) rrule() string {
	if r.monthDay != 0 {
		return fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;BYMONTHDAY=%d", r.month, r.monthDay)
	}
	if r.onOrAfter != 0 {
		days := make([]string, 7)
		for i := range days {
			days[i] = fmt.Sprint(r.onOrAfter + i)
		}
		return fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;BYDAY=%s;BYMONTHDAY=%s", r.month, icsDays[r.weekday], strings.Join(days, ","))
	}
	return fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;BYDAY=%d%s", r.month, r.n, icsDays[r.weekday])
}

// day is the rule's day in a year.
func (r tzRule) day(year int) int {
	if r.monthDay != 0 {
		return r.monthDay
	}
	if r.onOrAfter != 0 {
		d := time.Date(year, r.month, r.onOrAfter, 0, 0, 0, 0, time.UTC)
		return r.onOrAfter + (int(r.weekday)-int(d.Weekday())+7)%7
	}
	if r.n < 0 {
		last := time.Date(year, r.month+1, 0, 0, 0, 0, 0, time.UTC)
		return last.Day() - (int(last.Weekday())-int(r.weekday)+7)%7
	}
	first := time.Date(year, r.month, 1, 0, 0, 0, 0, time.UTC)
	return 1 + (int(r.weekday)-int(first.Weekday())+7)%7 + 7*(r.n-1)
}

// fitRule finds a yearly rule that gives every one of starts (one per
// year, same month and wall time).
func fitRule(starts []time.Time) (tzRule, bool) {
	first := starts[0]
	for _, s := range starts {
		if s.Month() != first.Month() || s.Hour() != first.Hour() || s.Minute() != first.Minute() || s.Second() != first.Second() {
			return tzRule{}, false
		}
	}
	latest := 0
	for _, s := range starts {
		latest = max(latest, s.Day())
	}
	candidates := []tzRule{
		{month: first.Month(), weekday: first.Weekday(), n: (first.Day()-1)/7 + 1},
		{month: first.Month(), weekday: first.Weekday(), n: -1},
		{month: first.Month(), monthDay: first.Day()},
	}
	if latest > 7 && latest <= time.Date(2001, first.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		candidates = append(candidates, tzRule{month: first.Month(), weekday: first.Weekday(), onOrAfter: latest - 6})
	}
next:
	for _, r := range candidates {
		for _, s := range starts {
			if s.Weekday() != r.weekday && r.monthDay == 0 || r.day(s.Year()) != s.Day() {
				continue next
			}
		}
		return r, true
	}
	return tzRule{}, false
}

// vtimezoneYears is how many years from now the rules are checked against.
const vtimezoneYears = 5

// vtimezone describes a zone as of now: its current yearly rules (one
// STANDARD and one DAYLIGHT component with an RRULE from 1970), its fixed
// offset when it no longer changes, or, for zones whose changes follow no
// yearly rule, each change of the coming years as an RDATE.
func vtimezone(tzid string, now time.Time) (string, bool) {
	loc, err := time.LoadLocation(tzid)
	if err != nil {
		return "", false
	}
	year := now.UTC().Year()
	from := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(year+vtimezoneYears, 1, 1, 0, 0, 0, 0, time.UTC)
	trans := tzTransitions(loc, from, until)

	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\r\n") }
	line("BEGIN:VTIMEZONE")
	line("TZID:" + tzid)
	component := func(kind, name string, fromOff, toOff int, start time.Time, extra ...string) {
		line("BEGIN:" + kind)
		line("TZNAME:" + name)
		line("TZOFFSETFROM:" + icsOffset(fromOff))
		line("TZOFFSETTO:" + icsOffset(toOff))
		line("DTSTART:" + start.Format(icsLocal))
		for _, e := range extra {
			line(e)
		}
		line("END:" + kind)
	}
	kindOf := func(t tzTransition) string {
		if t.to > t.from {
			return "DAYLIGHT"
		}
		return "STANDARD"
	}

	switch {
	case len(trans) == 0:
		name, off := from.In(loc).Zone()
		component("STANDARD", name, off, off, time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC))
	case len(trans) == 2*vtimezoneYears && yearlyRules(trans, component, kindOf):
		// Two changes a year, by rules: yearlyRules wrote them.
	default:
		// No yearly rule: list the changes. Group them by what they do.
		type key struct {
			from, to int
			name     string
		}
		groups := map[key][]time.Time{}
		var order []key
		for _, t := range trans {
			k := key{t.from, t.to, t.name}
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			groups[k] = append(groups[k], t.localStart())
		}
		for _, k := range order {
			starts := groups[k]
			sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
			var extra []string
			if len(starts) > 1 {
				dates := make([]string, 0, len(starts)-1)
				for _, s := range starts[1:] {
					dates = append(dates, s.Format(icsLocal))
				}
				extra = append(extra, "RDATE:"+strings.Join(dates, ","))
			}
			component(kindOf(tzTransition{from: k.from, to: k.to}), k.name, k.from, k.to, starts[0], extra...)
		}
	}
	line("END:VTIMEZONE")
	return b.String(), true
}

// yearlyRules writes the two components of a zone that changes twice a
// year by fixed rules, and reports whether trans follows such rules.
func yearlyRules(trans []tzTransition, component func(kind, name string, from, to int, start time.Time, extra ...string), kindOf func(tzTransition) string) bool {
	var up, down []tzTransition
	for _, t := range trans {
		if t.to > t.from {
			up = append(up, t)
		} else {
			down = append(down, t)
		}
	}
	if len(up) != vtimezoneYears || len(down) != vtimezoneYears {
		return false
	}
	type fitted struct {
		t    tzTransition
		rule tzRule
	}
	var out []fitted
	for _, group := range [][]tzTransition{down, up} {
		starts := make([]time.Time, len(group))
		for i, t := range group {
			if t.from != group[0].from || t.to != group[0].to {
				return false
			}
			starts[i] = t.localStart()
		}
		rule, ok := fitRule(starts)
		if !ok {
			return false
		}
		out = append(out, fitted{group[0], rule})
	}
	for _, f := range out {
		s := f.t.localStart()
		start := time.Date(1970, f.rule.month, f.rule.day(1970), s.Hour(), s.Minute(), s.Second(), 0, time.UTC)
		component(kindOf(f.t), f.t.name, f.t.from, f.t.to, start, "RRULE:"+f.rule.rrule())
	}
	return true
}
