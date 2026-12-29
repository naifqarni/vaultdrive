package server

import (
	"context"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Log retention (docs/retention.md): the audit log and the activity feed
// grow with every action, so rows older than their retention are deleted by
// the retention run (retention.go), which also trims the sync event logs.
const (
	// DefaultAuditRetention is how long audit events are kept.
	DefaultAuditRetention = 365 * 24 * time.Hour
	// DefaultActivityRetention is how long activity entries are kept.
	DefaultActivityRetention = 365 * 24 * time.Hour
	// pruneBatch bounds one delete, so a first run on a large table does
	// not hold the database for long.
	pruneBatch = 5000
)

func retention(cfg, def time.Duration) time.Duration {
	if cfg == 0 {
		return def
	}
	return cfg // negative: keep forever
}

// PruneLogs deletes audit events and activity entries older than their
// retention (Config.AuditRetention or the organization's choice, and
// Config.ActivityRetention) and returns how many of each went.
func (s *Server) PruneLogs(ctx context.Context) (audit, activity int64, err error) {
	// Retention crosses organizations on purpose (store/scope.go).
	ctx = store.System(ctx, "log retention")
	cut, err := s.auditCutoffs(ctx)
	if err != nil {
		return 0, 0, err
	}
	if audit, err = s.pruneAudit(ctx, cut); err != nil {
		return
	}
	if keep := retention(s.cfg.ActivityRetention, DefaultActivityRetention); keep >= 0 {
		activity, err = store.PruneActivity(ctx, s.st.DB, s.now().Add(-keep).Unix(), pruneBatch)
	}
	return
}
