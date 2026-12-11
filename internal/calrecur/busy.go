package calrecur

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

// Busy slot types, the Type query parameter of
// GET /calendar/v1/{email}/busy-schedule (BUSY_TIME_SLOT_TYPE in the client).
// The client asks for all four and merges them.
const (
	TypePartialDayIn     = 0 // part-day, starts inside the window
	TypePartialDayBefore = 1 // part-day, starts before the window
	TypeFullDayIn        = 2 // full-day, start date inside the window
	TypeFullDayBefore    = 3 // full-day, start date before the window
)

// Slot is one busy interval, unix seconds.
//
// Part-day slots are real instants. Full-day slots are floating dates sent as
// midnight UTC of the start date and of the exclusive end date: the client
// (getBusyScheduledEvent -> fromUTCDateToLocalFakeUTCDate(date, isAllDay=true))
// draws all-day slots without any time-zone conversion, and subtracts a
// little from End so the slot ends on the previous (last) day.
type Slot struct {
	Start, End   int64
	FullDay      bool
	StartsBefore bool // the occurrence starts before the requested window
}

// Type returns the slot's BUSY_TIME_SLOT_TYPE.
func (s Slot) Type() int {
	t := TypePartialDayIn
	if s.FullDay {
		t = TypeFullDayIn
	}
	if s.StartsBefore {
		t++
	}
	return t
}

// ApplyOverrides prepares a set of events for expansion: each series master
// (RRule set, no RecurrenceID) gets the RecurrenceIDs of its same-UID
// exceptions added to its Exdates, and each exception loses any RRule (it is
// a single instance). The input slice is not modified.
func ApplyOverrides(events []Event) []Event {
	overridden := map[string][]int64{}
	for _, ev := range events {
		if ev.RecurrenceID != nil {
			overridden[ev.UID] = append(overridden[ev.UID], *ev.RecurrenceID)
		}
	}
	out := make([]Event, len(events))
	for i, ev := range events {
		switch {
		case ev.RecurrenceID != nil:
			ev.RRule = ""
		case ev.RRule != "" && len(overridden[ev.UID]) > 0:
			ev.Exdates = append(slices.Clip(ev.Exdates), overridden[ev.UID]...)
		}
		out[i] = ev
	}
	return out
}

// occurrencesOrFirst expands ev, falling back to its first occurrence when
// the rule cannot be expanded (unsupported or malformed RRULE, unknown zone).
func occurrencesOrFirst(ev Event, winStart, winEnd int64, limit int) []Occurrence {
	occ, err := Occurrences(ev, winStart, winEnd, limit)
	if err == nil || errors.Is(err, ErrIterationLimit) {
		return occ
	}
	if ev.RRule == "" {
		// Single event with a bad zone: read its instants as they are.
		ev.StartTZ, ev.EndTZ = "", ""
	}
	ev.RRule = ""
	occ, _ = Occurrences(ev, winStart, winEnd, 1)
	return occ
}

// BusySlots expands events into the busy intervals overlapping
// [winStart, winEnd), where the window bounds are instants computed by the
// client from its view in viewerTZ. Occurrences replaced by a same-UID
// exception are dropped (the exception contributes its own slot). Full-day
// occurrences are selected by the viewer's local dates and returned as
// floating dates (see Slot). The result is sorted and free of duplicates.
func BusySlots(events []Event, winStart, winEnd int64, viewerTZ string) []Slot {
	var viewer locLike
	if loc, err := loadLocation(viewerTZ); err == nil && loc != time.UTC {
		viewer = locLike{loc}
	}
	fakeStart, fakeEnd := viewer.toWall(clampTime(winStart)), viewer.toWall(clampTime(winEnd))
	var slots []Slot
	for _, ev := range ApplyOverrides(events) {
		if ev.FullDay {
			for _, o := range occurrencesOrFirst(ev, fakeStart, fakeEnd, DefaultMax) {
				slots = append(slots, Slot{Start: o.Start, End: o.End, FullDay: true, StartsBefore: o.Start < fakeStart})
			}
			continue
		}
		for _, o := range occurrencesOrFirst(ev, winStart, winEnd, DefaultMax) {
			slots = append(slots, Slot{Start: o.Start, End: o.End, StartsBefore: o.Start < winStart})
		}
	}
	slices.SortFunc(slots, func(a, b Slot) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End),
			cmp.Compare(boolInt(a.FullDay), boolInt(b.FullDay)))
	})
	return slices.Compact(slots)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
