package calrecur

import (
	"fmt"
	"sync"
	"time"
	_ "time/tzdata" // IANA database even on hosts without /usr/share/zoneinfo
)

// Civil dates are handled as days since 1970-01-01 (proleptic Gregorian),
// which keeps the expansion loop free of time.Time allocations.

func civilToDays(y, m, d int) int64 {
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Unix() / 86400
}

func daysToCivil(days int64) (y, m, d int) {
	t := time.Unix(days*86400, 0).UTC()
	return t.Year(), int(t.Month()), t.Day()
}

// weekdayOf returns 0 = Sunday ... 6 = Saturday.
func weekdayOf(days int64) int {
	return int(((days+4)%7 + 7) % 7)
}

func daysIn(y, m int) int {
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

var locCache sync.Map // name -> *time.Location

// loadLocation resolves an IANA name; "" means UTC. Only valid names are
// cached, so the cache is bounded by the size of the tz database.
func loadLocation(name string) (*time.Location, error) {
	if name == "" || name == "UTC" {
		return time.UTC, nil
	}
	if v, ok := locCache.Load(name); ok {
		return v.(*time.Location), nil
	}
	if len(name) > 64 {
		return nil, fmt.Errorf("calrecur: bad time zone %q", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("calrecur: bad time zone %q: %w", name, err)
	}
	locCache.Store(name, loc)
	return loc, nil
}

func offsetAt(unix int64, loc *time.Location) int64 {
	_, off := time.Unix(unix, 0).In(loc).Zone()
	return int64(off)
}

// wallToUnix converts a wall-clock time (expressed as seconds since the epoch
// as if the wall clock were UTC) in loc to a real instant, following RFC 5545
// section 3.3.5: a time inside a DST gap is read with the offset in force
// before the gap (so 02:30 on a spring-forward night becomes 03:30), and an
// ambiguous time in the fall-back overlap resolves to its first occurrence.
// Go's time.Date does not guarantee either choice.
func wallToUnix(wall int64, loc *time.Location) int64 {
	if loc == time.UTC {
		return wall
	}
	offBefore := offsetAt(wall-86400, loc)
	offAfter := offsetAt(wall+86400, loc)
	offHere := offsetAt(wall, loc)
	best, found := int64(0), false
	for _, off := range [3]int64{offBefore, offHere, offAfter} {
		u := wall - off
		if offsetAt(u, loc) != off {
			continue
		}
		if !found || u < best {
			best, found = u, true
		}
	}
	if found {
		return best
	}
	return wall - offBefore
}

// unixToWall is the inverse: the wall clock of an instant in loc, as fake-UTC
// seconds.
func unixToWall(unix int64, loc *time.Location) int64 {
	return unix + offsetAt(unix, loc)
}

// maxDay is 9999-12-31, Proton's MAXIMUM_DATE.
var maxDay = civilToDays(maxYear, 12, 31)

// locLike converts between instants and wall clocks; a nil loc is UTC, which
// is how floating full-day dates are carried.
type locLike struct{ loc *time.Location }

func (l locLike) toWall(unix int64) int64 {
	if l.loc == nil {
		return unix
	}
	return unixToWall(unix, l.loc)
}

func (l locLike) toUnix(wall int64) int64 {
	if l.loc == nil {
		return wall
	}
	return wallToUnix(wall, l.loc)
}
