package server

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
	s.calendarLinkRoutes()
	s.calendarSubscriptionRoutes()
}
