package server

import (
	"context"
	"database/sql"
	"strings"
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

// touchUpload records block activity on a draft revision.
func (s *Server) touchUpload(q querier, revisionID string) error {
	_, err := q.Exec(`INSERT INTO upload_activity(revision_id, at) VALUES(?,?)
		ON CONFLICT(revision_id) DO UPDATE SET at=MAX(upload_activity.at, excluded.at)`, revisionID, s.now().Unix())
	return err
}

// RunGC collects garbage right away and then every interval until ctx ends.
func (s *Server) RunGC(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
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
	err := s.st.TxContext(store.WithLocks(store.System(context.Background(), "garbage collection"), "gc"), func(tx *sql.Tx) error {
		// A draft is quiet when neither its creation nor its last block
		// activity is newer than the cutoff. Each statement re-checks the
		// draft state of the row it deletes, so a revision committed
		// meanwhile on another connection is left alone; the blocks of the
		// deleted ones are detached below, with every other orphan.
		res, err := tx.Exec(`DELETE FROM revisions WHERE state=0
			AND MAX(created, COALESCE((SELECT at FROM upload_activity a WHERE a.revision_id=revisions.id), 0)) < ?`, cutoff)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		st.DraftRevisions = int(n)

		// A draft link is never listed, has no events and no shares, so it
		// goes without a trace once no revision is left on it.
		res, err = tx.Exec(`DELETE FROM links WHERE state=0 AND created < ?
			AND NOT EXISTS (SELECT 1 FROM revisions r WHERE r.link_id=links.id)`, cutoff)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		st.DraftLinks = int(n)

		// Activity of revisions that were committed or deleted.
		if _, err := tx.Exec(`DELETE FROM upload_activity WHERE revision_id NOT IN (SELECT id FROM revisions WHERE state=0)`); err != nil {
			return err
		}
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

	var before, after int
	s.st.SystemQ("garbage collection").QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&before)
	s.removeOrphanBlocks()
	s.st.SystemQ("garbage collection").QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&after)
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
	ctx := context.Background()
	var stray, batch []string
	check := func() error {
		if len(batch) == 0 {
			return nil
		}
		known, err := s.knownBlocks(batch)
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

// knownBlocks reports which of the stored names a block row knows, by its
// ID or by its storage key: one query per batch, not one per file.
func (s *Server) knownBlocks(names []string) (map[string]bool, error) {
	marks := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	args := make([]any, 0, 2*len(names))
	for _, n := range names {
		args = append(args, n)
	}
	for _, n := range names {
		args = append(args, n)
	}
	rows, err := s.st.SystemQ("garbage collection").Query(`SELECT id FROM blocks WHERE id IN (`+marks+`)
		UNION SELECT storage_key FROM blocks WHERE storage_key<>'' AND storage_key IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		known[n] = true
	}
	return known, rows.Err()
}
