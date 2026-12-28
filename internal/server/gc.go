package server

import (
	"context"
	"database/sql"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Garbage collection of abandoned uploads (docs/server-behavior.md, rule 7.10).
//
// Clients that find a foreign draft in their way stay blocked until it is
// gone, and a client never cancels a block it has fully sent, so drafts and
// stray blocks pile up unless the server removes them. The Windows client's
// contract notes that drafts are collected after 3 hours without a block, and
// that is the default here.

// DefaultDraftTTL is how long a draft may go without block activity.
const DefaultDraftTTL = 3 * time.Hour

// GCStats counts what one collection removed.
type GCStats struct {
	DraftRevisions int // draft revisions deleted, including those of draft links
	DraftLinks     int // draft file links deleted
	Blocks         int // block rows deleted together with their data
	StrayFiles     int // block files on disk that no block row knew
}

func (s *Server) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now()
	}
	return time.Now()
}

func (s *Server) draftTTL() time.Duration {
	if s.cfg.DraftTTL > 0 {
		return s.cfg.DraftTTL
	}
	return DefaultDraftTTL
}

// RunGC collects garbage right away and then every interval until ctx ends.
func (s *Server) RunGC(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		// One server at a time runs a round; the others skip it.
		s.exclusive(ctx, "gc", func(ctx context.Context) {
			st, err := s.CollectGarbage()
			if err != nil {
				s.m.gcRuns.With("error").Inc()
				s.log.Error("garbage collection", "err", err)
			} else {
				s.m.gcRuns.With("ok").Inc()
				s.m.gcLastSuccess.Set(s.now().Unix())
			}
			if err == nil && st != (GCStats{}) {
				s.log.Info("garbage collection", "draft_revisions", st.DraftRevisions, "draft_links", st.DraftLinks,
					"blocks", st.Blocks, "stray_files", st.StrayFiles)
			}
			// Expired sign-in state goes every run, before anything that can fail
			// (limit_srp.go): address-keyed counters come and go fast.
			if err := s.pruneAuthState(ctx); err != nil {
				s.log.Error("pruning expired sign-in state", "err", err)
			}
			if err := store.PruneRateLimits(store.System(ctx, "rate limits"), s.st.With(store.System(ctx, "rate limits")), time.Now()); err != nil {
				s.log.Error("pruning full rate limit buckets", "err", err)
			}
			s.maybeRunRetention(ctx)
			// Organizations whose deletion grace period is over (operator_org_offboard.go).
			if n, err := s.DeleteDueOrganizations(ctx); err != nil {
				s.log.Error("scheduled organization deletion", "err", err)
			} else if n > 0 {
				s.log.Info("scheduled organization deletion", "deleted", n)
			}
			if err := s.pruneSSOLogins(); err != nil {
				s.log.Error("single sign-on: pruning unfinished sign-ins", "err", err)
			}
			if err := s.pruneHeldInvites(); err != nil {
				s.log.Error("calendar: pruning expired held invitations", "err", err)
			}
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// CollectGarbage deletes drafts without block activity for the draft TTL,
// then every block that no longer belongs to a revision, then block files
// older than the TTL that have no block row.
func (s *Server) CollectGarbage() (GCStats, error) {
	var st GCStats
	cutoff := s.now().Add(-s.draftTTL()).Unix()
	// The sweeps that read every block (rows without a revision, files
	// without a row) are safety nets for interrupted writes: they run at most
	// every sweepEvery, not on every collection.
	s.mu.Lock()
	sweep := s.sweepRan.IsZero() || s.now().Sub(s.sweepRan) >= sweepEvery
	if sweep {
		s.sweepRan = s.now()
	}
	s.mu.Unlock()
	// One collection at a time, across every node.
	ctx := store.System(context.Background(), "garbage collection")
	err := s.st.TxContext(store.WithLocks(ctx, "gc"), func(tx *sql.Tx) error {
		d, err := store.DeleteQuietDrafts(ctx, tx, cutoff)
		if err != nil {
			return err
		}
		st.DraftRevisions, st.DraftLinks = d.Revisions, d.Links
		if !sweep {
			return nil
		}
		// Blocks of revisions that disappeared without detaching them. This
		// reads every block, so it runs with the sweep below.
		_, err = tx.Exec(detachBlocks + `revision_id<>''
			AND NOT EXISTS (SELECT 1 FROM revisions r WHERE r.id=blocks.revision_id)`)
		return err
	})
	if err != nil {
		return st, err
	}

	q := s.st.With(ctx)
	before, err := store.CountBlocks(ctx, q)
	if err != nil {
		return st, err
	}
	s.removeOrphanBlocks()
	after, err := store.CountBlocks(ctx, q)
	if err != nil {
		return st, err
	}
	st.Blocks = before - after

	if !sweep {
		return st, nil
	}
	n, err := s.removeStrayFiles(time.Unix(cutoff, 0))
	st.StrayFiles = n
	return st, err
}

// sweepEvery spaces out the collector's full sweeps of the block table and
// the block store, whose cost grows with everything stored (a store with a
// million blocks takes tens of seconds to list and check).
const sweepEvery = time.Hour

// strayBatch is how many listed block files one query checks.
const strayBatch = 500

// removeStrayFiles deletes stored blocks that no block row names and that
// were last written before cutoff. The age check leaves alone blocks whose
// row is still being written, such as those of a small upload in progress.
func (s *Server) removeStrayFiles(cutoff time.Time) (int, error) {
	ctx := store.System(context.Background(), "garbage collection")
	q := s.st.With(ctx)
	var stray, batch []string
	check := func() error {
		if len(batch) == 0 {
			return nil
		}
		known, err := store.KnownBlocks(ctx, q, batch)
		if err != nil {
			return err
		}
		for _, id := range batch {
			if !known[id] {
				stray = append(stray, id)
			}
		}
		batch = batch[:0]
		return nil
	}
	err := s.blocks.List(ctx, func(id string, mod time.Time) error {
		if !mod.Before(cutoff) {
			return nil
		}
		if batch = append(batch, id); len(batch) == strayBatch {
			return check()
		}
		return nil
	})
	if err == nil {
		err = check()
	}
	removed := 0
	for _, id := range stray {
		if err := s.blocks.Delete(ctx, id); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, err
}

// exclusive runs one round of a background job that every server starts,
// unless another server is running the same job (store.TryJob): with two
// or more servers, each job runs on one at a time, and a server that stops
// hands it over on the others' next round.
func (s *Server) exclusive(ctx context.Context, job string, fn func(context.Context)) {
	if _, err := s.st.TryJob(ctx, job, func(ctx context.Context) error { fn(ctx); return nil }); err != nil && ctx.Err() == nil {
		s.log.Error("background job: could not take its turn", "job", job, "err", err)
	}
}
