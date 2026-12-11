package server

import "net/http"

// errCalendarLinksOff refuses a public calendar link: this server does not
// serve calendar feeds yet (docs/calendar.md, "Not implemented").
var errCalendarLinksOff = errf(http.StatusUnprocessableEntity, codeNotAllowed, "Public calendar links are not available on this server")

// See calendar.go for what this file serves.
func (s *Server) calendarCollabRoutes() {
	s.calendarBusyRoutes()
	s.calendarSharingRoutes()
	s.calendarAttendeeRoutes()
	// The holidays directory (CALENDAR_TYPE.HOLIDAYS) and any other: this
	// server offers no managed calendars, so the list is empty. The apps
	// load it on every start.
	s.handle("GET /calendar/v1/directory", true, func(*ctx) (J, error) {
		return J{"Calendars": []J{}}, nil
	})
	// Public links of a calendar ("Share with anyone" in the calendar's
	// settings, getPublicLinks): a calendar has none, and making one is
	// refused, since this server does not serve the links' feeds. The
	// settings page lists them for every calendar its owner opens.
	s.handle("GET /calendar/v1/{calendarID}/urls", true, func(c *ctx) (J, error) {
		if _, err := c.calendarMember(s.st.DB, c.r.PathValue("calendarID"), calPermAdmin); err != nil {
			return nil, err
		}
		return J{"CalendarUrls": []J{}}, nil
	})
	s.handle("POST /calendar/v1/{calendarID}/urls", true, func(c *ctx) (J, error) {
		if _, err := c.calendarMember(s.st.DB, c.r.PathValue("calendarID"), calPermAdmin); err != nil {
			return nil, err
		}
		return nil, errCalendarLinksOff
	})
}
