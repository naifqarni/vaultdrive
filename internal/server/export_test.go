package server

import (
	"context"

	"github.com/naifqarni/vaultdrive/internal/officerelay"
	"github.com/naifqarni/vaultdrive/internal/rts"
)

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

// EnqueueMail stores a message in the mail outbox without sending it.
func (s *Server) EnqueueMail(ctx context.Context, kind, to, subject, body string) (int64, error) {
	return s.enqueueMail(ctx, kind, to, subject, body)
}

// SyncCalendarSubscription syncs one subscribed calendar now.
func (s *Server) SyncCalendarSubscription(ctx context.Context, calendarID string) error {
	return s.syncCalendarSubscription(ctx, calendarID)
}

// OfficeHub exposes the office co-editing relay, for tests to shorten its
// timings before the first connection.
func (s *Server) OfficeHub() *officerelay.Hub { return s.office }

// DocsHub is the Docs real-time relay, for tests that shorten its rights checks.
func (s *Server) DocsHub() *rts.Hub { return s.rts }
