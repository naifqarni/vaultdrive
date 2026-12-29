package store

import (
	"context"
	"database/sql"
	"errors"
)

// Docs documents' content: commits (doc_commits), the updates editors sent
// since the newest commit (doc_updates), squash locks (doc_locks) and the
// documents each user opened (doc_recents). The relay, the commit and lock
// rules and who may open what are the server's (docs.go); these are the
// rows.

// LatestDocCommit is the newest commit of item linkID of volume volumeID;
// id is "" when it has none.
func LatestDocCommit(ctx context.Context, q Querier, volumeID, linkID string) (id string, data []byte, created int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, data, created FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid DESC LIMIT 1`,
		volumeID, linkID).Scan(&id, &data, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, 0, nil
	}
	return id, data, created, err
}

// DocCommitRef is a commit's ID and creation time.
type DocCommitRef struct {
	ID      string
	Created int64
}

// DocCommits lists the commits of a document, oldest first.
func DocCommits(ctx context.Context, q Querier, volumeID, linkID string) ([]DocCommitRef, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, created FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid`, volumeID, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DocCommitRef{}
	for rows.Next() {
		var r DocCommitRef
		if err := rows.Scan(&r.ID, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DocCommitData is the data of commit id of a document, or ErrNotFound.
func DocCommitData(ctx context.Context, q Querier, volumeID, linkID, id string) ([]byte, error) {
	var data []byte
	err := q.QueryRowContext(ctx, `SELECT data FROM doc_commits WHERE id=? AND volume_id=? AND link_id=?`, id, volumeID, linkID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return data, err
}

// AddDocCommit stores commit id with data as a document's newest at now,
// keeps only its keep newest commits, and marks the item changed.
func AddDocCommit(ctx context.Context, q Querier, volumeID, linkID, id string, data []byte, keep int, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO doc_commits(id,volume_id,link_id,data,created) VALUES(?,?,?,?,?)`,
		id, volumeID, linkID, data, now); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM doc_commits WHERE volume_id=? AND link_id=? AND rowid NOT IN
		(SELECT rowid FROM doc_commits WHERE volume_id=? AND link_id=? ORDER BY rowid DESC LIMIT ?)`,
		volumeID, linkID, volumeID, linkID, keep); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE links SET modified=? WHERE volume_id=? AND id=?`, now, volumeID, linkID)
	return err
}

// DocUpdate is one row of doc_updates.
type DocUpdate struct {
	Seq     int64
	Data    []byte
	Created int64
}

func docUpdates(ctx context.Context, q Querier, young int64, query string, args ...any) ([]DocUpdate, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DocUpdate{}
	for rows.Next() {
		var u DocUpdate
		if err := rows.Scan(&u.Seq, &u.Data, &u.Created); err != nil {
			return nil, err
		}
		if u.Created > young {
			return out, nil
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// DocUpdatesUpTo lists a document's pending updates in sequence order,
// stopping at the first one created after young.
func DocUpdatesUpTo(ctx context.Context, q Querier, volumeID, linkID string, young int64) ([]DocUpdate, error) {
	return docUpdates(ctx, q, young, `SELECT seq, data, created FROM doc_updates WHERE volume_id=? AND link_id=? ORDER BY seq`, volumeID, linkID)
}

// DocUpdatesBetween lists a document's pending updates with sequence numbers
// from from to to, in order.
func DocUpdatesBetween(ctx context.Context, q Querier, volumeID, linkID string, from, to int64) ([]DocUpdate, error) {
	return docUpdates(ctx, q, 1<<62, `SELECT seq, data, created FROM doc_updates WHERE volume_id=? AND link_id=? AND seq>=? AND seq<=? ORDER BY seq`,
		volumeID, linkID, from, to)
}

// DocHasUpdates reports whether a document has pending updates.
func DocHasUpdates(ctx context.Context, q Querier, volumeID, linkID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM doc_updates WHERE volume_id=? AND link_id=?)`, volumeID, linkID).Scan(&ok)
	return ok, err
}

// AddDocUpdate stores an update of a document at now and returns its
// sequence number.
func AddDocUpdate(ctx context.Context, q Querier, volumeID, linkID string, data []byte, now int64) (int64, error) {
	var seq int64
	err := q.QueryRowContext(ctxWrite(ctx), `INSERT INTO doc_updates(volume_id,link_id,data,created) VALUES(?,?,?,?) RETURNING seq`,
		volumeID, linkID, data, now).Scan(&seq)
	return seq, err
}

// DeleteDocUpdatesThrough deletes a document's updates up to sequence last.
func DeleteDocUpdatesThrough(ctx context.Context, q Querier, volumeID, linkID string, last int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM doc_updates WHERE volume_id=? AND link_id=? AND seq<=?`, volumeID, linkID, last)
	return err
}

// PathLink is an item on the path from a document up to its volume's root.
type PathLink struct {
	ID, Parent string // Parent is "" at the root
	State      int
}

// LockDocPath reads the items from document linkID up to its volume's root,
// top folder first, and locks them FOR SHARE until the transaction ends, so
// that they are not trashed, moved or deleted meanwhile. If a folder moved
// between the walk and the lock, the rows no longer form a path: the caller
// checks and reads again.
func LockDocPath(ctx context.Context, q Querier, volumeID, linkID string) (_ []PathLink, err error) {
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE up(id, d) AS (
		SELECT id, 0 FROM links WHERE volume_id=?1 AND id=?2
		UNION ALL SELECT p.parent_id, up.d+1 FROM links p JOIN up ON p.id=up.id WHERE p.volume_id=?1 AND p.parent_id IS NOT NULL AND p.parent_id<>'' AND up.d<1000)
		SELECT l.id, l.parent_id, l.state FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 ORDER BY up.d DESC FOR SHARE OF l`,
		volumeID, linkID)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := []PathLink{}
	for rows.Next() {
		var p PathLink
		var parent sql.NullString
		if err := rows.Scan(&p.ID, &parent, &p.State); err != nil {
			return nil, err
		}
		p.Parent = parent.String
		out = append(out, p)
	}
	return out, rows.Err()
}

// HoldDocLink locks item linkID FOR SHARE until the transaction ends, and
// reports false when it does not exist.
func HoldDocLink(ctx context.Context, q Querier, volumeID, linkID string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM links WHERE volume_id=? AND id=? FOR SHARE`, volumeID, linkID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// DocLocked reports whether a document has a squash lock that has not
// expired at now.
func DocLocked(ctx context.Context, q Querier, volumeID, linkID string, now int64) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM doc_locks WHERE volume_id=? AND link_id=? AND expires>?)`,
		volumeID, linkID, now).Scan(&ok)
	return ok, err
}

// PutDocLock sets a document's squash lock, replacing any other.
func PutDocLock(ctx context.Context, q Querier, volumeID, linkID, lockID, commitID string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO doc_locks(volume_id,link_id,lock_id,commit_id,expires) VALUES(?,?,?,?,?)
		ON CONFLICT(volume_id,link_id) DO UPDATE SET lock_id=excluded.lock_id, commit_id=excluded.commit_id, expires=excluded.expires`,
		volumeID, linkID, lockID, commitID, expires)
	return err
}

// GetDocLock is a document's squash lock, or ErrNotFound.
func GetDocLock(ctx context.Context, q Querier, volumeID, linkID string) (lockID, commitID string, expires int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT lock_id, commit_id, expires FROM doc_locks WHERE volume_id=? AND link_id=?`,
		volumeID, linkID).Scan(&lockID, &commitID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return lockID, commitID, expires, err
}

// DeleteDocLock removes a document's squash lock lockID, or reports
// ErrNotFound when it holds another or none.
func DeleteDocLock(ctx context.Context, q Querier, volumeID, linkID, lockID string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM doc_locks WHERE volume_id=? AND link_id=? AND lock_id=?`, volumeID, linkID, lockID))
}

// ClearDocLock removes a document's squash lock, whichever it is.
func ClearDocLock(ctx context.Context, q Querier, volumeID, linkID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM doc_locks WHERE volume_id=? AND link_id=?`, volumeID, linkID)
	return err
}

// DeleteDocumentData removes everything stored for a document: commits,
// updates, its lock, comment threads and recents.
func DeleteDocumentData(ctx context.Context, q Querier, volumeID, linkID string) error {
	ctx = ctxWrite(ctx)
	for _, t := range []string{"doc_commits", "doc_updates", "doc_locks", "doc_threads", "doc_recents"} {
		if _, err := q.ExecContext(ctx, `DELETE FROM `+t+` WHERE volume_id=? AND link_id=?`, volumeID, linkID); err != nil {
			return err
		}
	}
	return nil
}

// TouchDocRecent records that user userID opened a document at now.
func TouchDocRecent(ctx context.Context, q Querier, userID, volumeID, linkID string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO doc_recents(user_id,volume_id,link_id,last_open) VALUES(?,?,?,?)
		ON CONFLICT(user_id,volume_id,link_id) DO UPDATE SET last_open=excluded.last_open`, userID, volumeID, linkID, now)
	return err
}

// DocRecent is a document a user opened, and when.
type DocRecent struct {
	VolumeID, LinkID string
	Opened           int64
}

// DocRecents lists the documents user userID opened whose item is in state
// active, newest first, at most 200.
func DocRecents(ctx context.Context, q Querier, userID string, active int) ([]DocRecent, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.volume_id, r.link_id, r.last_open FROM doc_recents r
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=?
		WHERE r.user_id=? ORDER BY r.last_open DESC LIMIT 200`, active, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DocRecent{}
	for rows.Next() {
		var r DocRecent
		if err := rows.Scan(&r.VolumeID, &r.LinkID, &r.Opened); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UnderTrashedFolder reports whether a folder above item linkID is in state
// trashed.
func UnderTrashedFolder(ctx context.Context, q Querier, volumeID, linkID string, trashed int) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `WITH RECURSIVE up(id, d) AS (
		SELECT parent_id, 0 FROM links WHERE volume_id=?1 AND id=?2
		UNION ALL SELECT l.parent_id, up.d+1 FROM links l JOIN up ON l.id=up.id WHERE l.volume_id=?1 AND up.d<1000)
		SELECT EXISTS(SELECT 1 FROM links WHERE volume_id=?1 AND state=?3 AND id IN (SELECT id FROM up))`,
		volumeID, linkID, trashed).Scan(&ok)
	return ok, err
}

// MemberShareAt is a share rooted at item linkID of volume volumeID that
// user userID is a member of, or ErrNotFound.
func MemberShareAt(ctx context.Context, q Querier, volumeID, linkID, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT s.id FROM shares s JOIN members m ON m.share_id=s.id
		WHERE s.volume_id=? AND s.link_id=? AND m.user_id=? LIMIT 1`, volumeID, linkID, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}
