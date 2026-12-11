package server

// See calendar.go for what this file serves.
func (s *Server) calendarCollabRoutes() {
	s.calendarBusyRoutes()
	s.calendarSharingRoutes()
	s.calendarAttendeeRoutes()
	s.calendarLinkRoutes()
	s.calendarSubscriptionRoutes()
	s.calendarHolidayRoutes()
}
