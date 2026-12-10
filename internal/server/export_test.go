package server

// SetMaxPendingSRP lowers the cap on pending SRP challenges for a test and
// returns a function that restores it.
func SetMaxPendingSRP(n int) (restore func()) {
	old := maxPendingSRP
	maxPendingSRP = n
	return func() { maxPendingSRP = old }
}

// AuditedRoutes lists the route patterns the audit log records.
func AuditedRoutes() []string {
	out := make([]string, 0, len(auditActions))
	for p := range auditActions {
		out = append(out, p)
	}
	return out
}

// ClientName exposes clientName to the tests.
var ClientName = clientName
