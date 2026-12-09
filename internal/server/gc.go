package server

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"time"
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
		ON CONFLICT(revision_id) DO UPDATE SET at=MAX(at, excluded.at)`, revisionID, s.now().Unix())
	return err
}

// RunGC collects garbage right away and then every interval until ctx ends.
func (s *Server) RunGC(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		st, err := s.CollectGarbage()
		if err != nil {
			s.log.Error("garbage collection", "err", err)
		} else if st != (GCStats{}) {
			s.log.Info("garbage collection", "draft_revisions", st.DraftRevisions, "draft_links", st.DraftLinks,
				"blocks", st.Blocks, "stray_files", st.StrayFiles)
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
	err := s.st.Tx(func(tx *sql.Tx) error {
		// A draft is quiet when neither its creation nor its last block
		// activity is newer than the cutoff.
		_, err := tx.Exec(`UPDATE blocks SET revision_id='' WHERE revision_id IN (
			SELECT r.id FROM revisions r LEFT JOIN upload_activity a ON a.revision_id=r.id
			WHERE r.state=0 AND MAX(r.created, COALESCE(a.at, 0)) < ?)`, cutoff)
		if err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM revisions WHERE id IN (
			SELECT r.id FROM revisions r LEFT JOIN upload_activity a ON a.revision_id=r.id
			WHERE r.state=0 AND MAX(r.created, COALESCE(a.at, 0)) < ?)`, cutoff)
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
		// Blocks of revisions that disappeared without detaching them.
		_, err = tx.Exec(`UPDATE blocks SET revision_id='' WHERE revision_id<>''
			AND NOT EXISTS (SELECT 1 FROM revisions r WHERE r.id=blocks.revision_id)`)
		return err
	})
	if err != nil {
		return st, err
	}

	var before, after int
	s.st.DB.QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&before)
	s.removeOrphanBlocks()
	s.st.DB.QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&after)
	st.Blocks = before - after

	n, err := s.removeStrayFiles(time.Unix(cutoff, 0))
	st.StrayFiles = n
	return st, err
}

// removeStrayFiles deletes block files that no block row names and that were
// last written before cutoff. The age check leaves alone files whose row is
// still being written, such as those of a small upload in progress.
func (s *Server) removeStrayFiles(cutoff time.Time) (int, error) {
	root := filepath.Join(s.cfg.DataDir, "blocks")
	removed := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			return nil //nolint:nilerr // vanished while we walked, or too young to collect
		}
		id := d.Name()
		if s.blockPath(id) != path {
			return nil // not a block file
		}
		var one int
		if err := s.st.DB.QueryRow(`SELECT 1 FROM blocks WHERE id=?`, id).Scan(&one); err == nil {
			return nil
		} else if err != sql.ErrNoRows {
			return err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		removed++
		return nil
	})
	return removed, err
}
