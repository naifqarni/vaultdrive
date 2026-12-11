package server

import (
	"context"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Log retention (docs/system-map.md): the audit log and the activity feed
// grow with every action, so rows older than their retention are deleted by
// the same background run as the garbage collector.
//
// The sync event logs (events, user_events) are not trimmed here: clients
// hold cursors into them, and trimming needs a floor below which a cursor is
// answered with "reload everything".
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
// retention (Config.AuditRetention, Config.ActivityRetention) and returns
// how many of each went.
func (s *Server) PruneLogs(ctx context.Context) (audit, activity int64, err error) {
	if audit, err = s.pruneTable(ctx, "audit_events", "time", retention(s.cfg.AuditRetention, DefaultAuditRetention)); err != nil {
		return
	}
	activity, err = s.pruneTable(ctx, "activity", "created", retention(s.cfg.ActivityRetention, DefaultActivityRetention))
	return
}

// pruneTable deletes the rows of table whose time column is older than keep,
// in batches. table and col are constants of this file.
func (s *Server) pruneTable(ctx context.Context, table, col string, keep time.Duration) (int64, error) {
	if keep < 0 {
		return 0, nil
	}
	cutoff := s.now().Add(-keep).Unix()
	var total int64
	for {
		res, err := s.st.DB.ExecContext(store.System(ctx, "log retention"), `DELETE FROM `+table+` WHERE id IN (SELECT id FROM `+table+` WHERE `+col+` < ? ORDER BY id LIMIT ?)`, cutoff, pruneBatch)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < pruneBatch {
			return total, nil
		}
	}
}
