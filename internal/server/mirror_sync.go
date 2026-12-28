package server

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// MirrorSyncStats counts what a sync of a mirrored block store found.
type MirrorSyncStats struct {
	Checked  int // stored blocks the database names
	OK       int // in both stores
	Copied   int // copied to the store that lacked them (would be, in a dry run)
	Lost     int // in neither store, or only as copies that fail their hash
	Conflict int // different data in the two stores and no hash to choose
	Gone     int // deleted while the sync ran
}

// mirrorSyncPage is how many block rows are read at a time. The rows are
// read before any block is touched, so no database connection is held
// while blocks are copied.
const mirrorSyncPage = 1000

// SyncMirror makes both stores of a mirrored block store hold every block
// of a committed revision (blobstore.Mirror.Repair): blocks
// written while one store was down (with degraded writes), or lost from one
// store, are copied from the other. With opt.Verify every copy is read and
// checked against the hash the server recorded when the block arrived, and
// a copy that fails it is replaced by the good one.
//
// Blocks of drafts are left alone: a draft's block may still be rewritten
// by a retried upload, and a copy could put old data over new. They are
// synced once committed, when they can no longer change. Blocks that no
// row names are left to the garbage collector.
func SyncMirror(ctx context.Context, st *store.Store, m *blobstore.Mirror, opt blobstore.RepairOptions, log *slog.Logger) (MirrorSyncStats, error) {
	var stats MirrorSyncStats
	// The sync covers every organization's blocks.
	ctx = store.System(ctx, "mirrored block store sync")
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return stats, err
	}
	type row struct{ id, key, hash string }
	after := ""
	for {
		var page []row
		rows, err := st.DB.QueryContext(ctx, `SELECT b.id, b.storage_key, b.hash FROM blocks b JOIN revisions r ON r.id=b.revision_id
			WHERE b.uploaded=1 AND r.state<>0 AND b.id>? ORDER BY b.id LIMIT ?`, after, mirrorSyncPage)
		if err != nil {
			return stats, err
		}
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.key, &r.hash); err != nil {
				rows.Close()
				return stats, err
			}
			page = append(page, r)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return stats, err
		}
		if len(page) == 0 {
			return stats, nil
		}
		after = page[len(page)-1].id
		for _, r := range page {
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			var want []byte
			if r.hash != "" {
				if want, err = base64.StdEncoding.DecodeString(r.hash); err != nil || len(want) != 32 {
					want = nil
				}
			}
			stats.Checked++
			key := blockKey(r.id, r.key)
			present := [2]bool{inv[0][key], inv[1][key]}
			if present[0] && present[1] && !opt.Verify {
				stats.OK++
				continue
			}
			// The block may have been deleted since its page was read;
			// copying it back would only make a stray.
			if live, err := liveBlock(ctx, st, r.id); err != nil {
				return stats, err
			} else if !live {
				stats.Gone++
				continue
			}
			res, err := m.Repair(ctx, key, present, want, opt)
			if err != nil {
				return stats, err
			}
			if res == blobstore.RepairLost {
				if live, err := liveBlock(ctx, st, r.id); err != nil {
					return stats, err
				} else if !live {
					res = blobstore.RepairGone
				}
			}
			switch res {
			case blobstore.RepairOK:
				stats.OK++
			case blobstore.RepairCopied:
				stats.Copied++
			case blobstore.RepairLost:
				stats.Lost++
				log.Error("mirrored block store: block lost from both stores", "block", r.id)
			case blobstore.RepairConflict:
				stats.Conflict++
				log.Error("mirrored block store: the two copies of a block differ", "block", r.id)
			case blobstore.RepairGone:
				stats.Gone++
			}
		}
	}
}

// mirrorSyncState is what the server's last mirror sync found, for the
// metrics.
type mirrorSyncState struct {
	lastSuccess atomic.Int64
	copied      atomic.Int64
	lost        atomic.Int64
	conflict    atomic.Int64
}

// RunMirrorSync syncs the mirrored block store every interval
// (SyncMirror, without reading every copy) until ctx ends. It does nothing
// when the block store is not mirrored.
func (s *Server) RunMirrorSync(ctx context.Context, interval time.Duration) {
	m, ok := s.blocks.(*blobstore.Mirror)
	if !ok || interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.exclusive(ctx, "mirror-sync", func(ctx context.Context) { s.syncMirrorOnce(ctx, m) })
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) syncMirrorOnce(ctx context.Context, m *blobstore.Mirror) {
	st, err := SyncMirror(ctx, s.st, m, blobstore.RepairOptions{}, s.log)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("mirrored block store: sync", "err", err)
		}
		return
	}
	s.mirrorSync.copied.Add(int64(st.Copied))
	s.mirrorSync.lost.Store(int64(st.Lost))
	s.mirrorSync.conflict.Store(int64(st.Conflict))
	s.mirrorSync.lastSuccess.Store(s.now().Unix())
	if st.Copied+st.Lost+st.Conflict > 0 {
		s.log.Info("mirrored block store: sync", "checked", st.Checked, "copied", st.Copied, "lost", st.Lost, "conflict", st.Conflict)
	}
}

// String sums up the stats for the command line.
func (st MirrorSyncStats) String() string {
	return fmt.Sprintf("%d blocks checked: %d in both stores, %d copied, %d lost, %d conflicting, %d deleted meanwhile",
		st.Checked, st.OK, st.Copied, st.Lost, st.Conflict, st.Gone)
}

// registerMirrorMetrics adds the health of a mirrored block store to the
// metrics, when the block store is one.
func (s *Server) registerMirrorMetrics(reg *obs.Registry) {
	m, ok := s.blocks.(*blobstore.Mirror)
	if !ok {
		return
	}
	for i, side := range []string{"primary", "secondary"} {
		reg.NewCounterFunc("vaultdrive_blocks_mirror_"+side+"_write_errors_total",
			"Block writes and deletes that failed on the "+side+" store of the mirrored block store.",
			func() float64 { return float64(m.Stats()[i].WriteErrors) })
		reg.NewCounterFunc("vaultdrive_blocks_mirror_"+side+"_read_fallbacks_total",
			"Block reads the "+side+" store could not serve (failed, or lacked the block), served by the other store.",
			func() float64 { return float64(m.Stats()[i].ReadFallbacks) })
	}
	reg.NewGaugeFunc("vaultdrive_blocks_mirror_sync_last_success_timestamp_seconds",
		"Unix time of the last mirror sync that succeeded; 0 before the first.",
		func() float64 { return float64(s.mirrorSync.lastSuccess.Load()) })
	reg.NewCounterFunc("vaultdrive_blocks_mirror_sync_copied_total",
		"Blocks the mirror syncs copied to a store that lacked them.",
		func() float64 { return float64(s.mirrorSync.copied.Load()) })
	reg.NewGaugeFunc("vaultdrive_blocks_mirror_lost_blocks",
		"Blocks the last mirror sync found in neither store. Anything above 0 is data loss.",
		func() float64 { return float64(s.mirrorSync.lost.Load()) })
	reg.NewGaugeFunc("vaultdrive_blocks_mirror_conflicting_blocks",
		"Blocks the last mirror sync found with different data in the two stores.",
		func() float64 { return float64(s.mirrorSync.conflict.Load()) })
}

// liveBlock reports whether block id still belongs to a committed revision.
func liveBlock(ctx context.Context, st *store.Store, id string) (bool, error) {
	var one int
	err := st.DB.QueryRowContext(ctx, `SELECT 1 FROM blocks b JOIN revisions r ON r.id=b.revision_id
		WHERE b.id=? AND b.uploaded=1 AND r.state<>0`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
