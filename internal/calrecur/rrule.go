package calrecur

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrUnsupported is wrapped by every error returned for a rule that parses
// but uses a part this package does not expand (BYYEARDAY, BYWEEKNO, BYHOUR,
// HOURLY frequency, ...). Callers can treat such events as non-recurring.
var ErrUnsupported = errors.New("calrecur: unsupported recurrence rule")

type freq int

const (
	freqDaily freq = iota
	freqWeekly
	freqMonthly
	freqYearly
)

// weekday follows time.Weekday numbering: Sunday = 0.
var dayCodes = map[string]int{"SU": 0, "MO": 1, "TU": 2, "WE": 3, "TH": 4, "FR": 5, "SA": 6}

type byDay struct {
	n       int // ordinal, 0 = every such weekday in the period
	weekday int
}

type untilKind int

const (
	untilNone     untilKind = iota
	untilUTC                // UNTIL=YYYYMMDDTHHMMSSZ: an instant
	untilFloating           // UNTIL=YYYYMMDDTHHMMSS: wall clock in the start time zone
	untilDate               // UNTIL=YYYYMMDD: inclusive through that local date
)

type rule struct {
	freq     freq
	interval int
	count    int // 0 = unbounded (COUNT=0 is reported via countZero)
	hasCount bool

	untilKind untilKind
	untilUnix int64 // untilUTC
	untilDay  int64 // untilFloating, untilDate: days since epoch of the local date
	untilSec  int64 // untilFloating: seconds into the local day

	byDay      []byDay
	byMonthDay []int
	byMonth    []int
	bySetPos   []int
	wkst       int
}

func (r *rule) hasOrdinalByDay() bool {
	for _, d := range r.byDay {
		if d.n != 0 {
			return true
		}
	}
	return false
}

func unsupported(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUnsupported}, args...)...)
}

// maxRuleLen bounds the RRULE text so parsing stays cheap.
const maxRuleLen = 1024

// parseRule parses an RFC 5545 RECUR value such as
// "FREQ=WEEKLY;BYDAY=MO,WE;UNTIL=20270101T000000Z". A leading "RRULE:" is
// accepted. Part names are case-insensitive.
func parseRule(s string) (*rule, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxRuleLen {
		return nil, fmt.Errorf("calrecur: rrule too long")
	}
	if len(s) >= 6 && strings.EqualFold(s[:6], "RRULE:") {
		s = s[6:]
	}
	r := &rule{interval: 1, wkst: 1}
	seen := map[string]bool{}
	hasFreq := false
	for _, part := range strings.Split(s, ";") {
		if part == "" {
			continue
		}
		name, val, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("calrecur: malformed rrule part %q", part)
		}
		name = strings.ToUpper(strings.TrimSpace(name))
		val = strings.ToUpper(strings.TrimSpace(val))
		if seen[name] {
			return nil, fmt.Errorf("calrecur: duplicate rrule part %s", name)
		}
		seen[name] = true
		var err error
		switch name {
		case "FREQ":
			hasFreq = true
			switch val {
			case "DAILY":
				r.freq = freqDaily
			case "WEEKLY":
				r.freq = freqWeekly
			case "MONTHLY":
				r.freq = freqMonthly
			case "YEARLY":
				r.freq = freqYearly
			case "SECONDLY", "MINUTELY", "HOURLY":
				return nil, unsupported("FREQ=%s", val)
			default:
				return nil, fmt.Errorf("calrecur: bad FREQ %q", val)
			}
		case "INTERVAL":
			r.interval, err = atoiRange(val, 1, 100000)
		case "COUNT":
			r.count, err = atoiRange(val, 0, 1000000)
			r.hasCount = true
		case "UNTIL":
			err = r.parseUntil(val)
		case "BYDAY":
			err = r.parseByDay(val)
		case "BYMONTHDAY":
			r.byMonthDay, err = intList(val, -31, 31)
		case "BYMONTH":
			r.byMonth, err = intList(val, 1, 12)
		case "BYSETPOS":
			r.bySetPos, err = intList(val, -366, 366)
		case "WKST":
			d, ok := dayCodes[val]
			if !ok {
				return nil, fmt.Errorf("calrecur: bad WKST %q", val)
			}
			r.wkst = d
		case "BYYEARDAY", "BYWEEKNO", "BYHOUR", "BYMINUTE", "BYSECOND", "RSCALE", "SKIP":
			return nil, unsupported("%s", name)
		default:
			if strings.HasPrefix(name, "X-") {
				continue
			}
			return nil, fmt.Errorf("calrecur: unknown rrule part %q", name)
		}
		if err != nil {
			return nil, err
		}
	}
	if !hasFreq {
		return nil, fmt.Errorf("calrecur: rrule without FREQ")
	}
	if r.hasCount && r.untilKind != untilNone {
		return nil, fmt.Errorf("calrecur: COUNT and UNTIL are mutually exclusive")
	}
	if r.hasOrdinalByDay() && (r.freq == freqDaily || r.freq == freqWeekly) {
		return nil, fmt.Errorf("calrecur: BYDAY ordinals need FREQ=MONTHLY or YEARLY")
	}
	if r.freq == freqWeekly && len(r.byMonthDay) > 0 {
		return nil, fmt.Errorf("calrecur: BYMONTHDAY not allowed with FREQ=WEEKLY")
	}
	return r, nil
}

func atoiRange(s string, lo, hi int) (int, error) {
	if s == "" || len(s) > 8 {
		return 0, fmt.Errorf("calrecur: bad number %q", s)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("calrecur: number %q out of range [%d,%d]", s, lo, hi)
	}
	return n, nil
}

const maxListLen = 64

func intList(s string, lo, hi int) ([]int, error) {
	parts := strings.Split(s, ",")
	if len(parts) > maxListLen {
		return nil, fmt.Errorf("calrecur: list too long")
	}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := atoiRange(strings.TrimPrefix(p, "+"), lo, hi)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, fmt.Errorf("calrecur: zero is not a valid value")
		}
		out = append(out, n)
	}
	return out, nil
}

func (r *rule) parseByDay(s string) error {
	parts := strings.Split(s, ",")
	if len(parts) > maxListLen {
		return fmt.Errorf("calrecur: BYDAY too long")
	}
	for _, p := range parts {
		if len(p) < 2 {
			return fmt.Errorf("calrecur: bad BYDAY %q", p)
		}
		wd, ok := dayCodes[p[len(p)-2:]]
		if !ok {
			return fmt.Errorf("calrecur: bad BYDAY %q", p)
		}
		n := 0
		if num := p[:len(p)-2]; num != "" {
			v, err := atoiRange(strings.TrimPrefix(num, "+"), -53, 53)
			if err != nil || v == 0 {
				return fmt.Errorf("calrecur: bad BYDAY ordinal %q", p)
			}
			n = v
		}
		r.byDay = append(r.byDay, byDay{n: n, weekday: wd})
	}
	return nil
}

func (r *rule) parseUntil(s string) error {
	bad := fmt.Errorf("calrecur: bad UNTIL %q", s)
	if len(s) < 8 {
		return bad
	}
	y, err1 := strconv.Atoi(s[0:4])
	m, err2 := strconv.Atoi(s[4:6])
	d, err3 := strconv.Atoi(s[6:8])
	if err1 != nil || err2 != nil || err3 != nil || m < 1 || m > 12 || d < 1 || d > daysIn(y, m) || y < 1 {
		return bad
	}
	day := civilToDays(y, m, d)
	if len(s) == 8 {
		r.untilKind, r.untilDay = untilDate, day
		return nil
	}
	rest := s[8:]
	utc := strings.HasSuffix(rest, "Z")
	rest = strings.TrimSuffix(rest, "Z")
	if len(rest) != 7 || rest[0] != 'T' {
		return bad
	}
	hh, e1 := strconv.Atoi(rest[1:3])
	mm, e2 := strconv.Atoi(rest[3:5])
	ss, e3 := strconv.Atoi(rest[5:7])
	if e1 != nil || e2 != nil || e3 != nil || hh > 23 || mm > 59 || ss > 60 || hh < 0 || mm < 0 || ss < 0 {
		return bad
	}
	sec := int64(hh*3600 + mm*60 + ss)
	if utc {
		r.untilKind, r.untilUnix = untilUTC, day*86400+sec
	} else {
		r.untilKind, r.untilDay, r.untilSec = untilFloating, day, sec
	}
	return nil
}
