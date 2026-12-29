package store

import (
	"context"
	"database/sql"
)

// The recently accessed list and the client-side search index built from it
// (internal/server/misc.go): the extraction queue and its leases, submitted
// extracts, and nodes a client could not extract.

// RecordRecentlyAccessed records when a person opened a node, keeping the
// latest time.
func RecordRecentlyAccessed(ctx context.Context, q Querier, userID, volumeID, linkID string, at int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO recently_accessed(user_id,volume_id,link_id,access_time) VALUES(?,?,?,?)
		ON CONFLICT(user_id,volume_id,link_id) DO UPDATE SET access_time=GREATEST(recently_accessed.access_time, excluded.access_time)`,
		userID, volumeID, linkID, at)
	return err
}

// TrimRecentlyAccessed keeps a person's newest kept items and drops the rest.
func TrimRecentlyAccessed(ctx context.Context, q Querier, userID string, kept int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM recently_accessed WHERE user_id=?1 AND rowid NOT IN
		(SELECT rowid FROM recently_accessed WHERE user_id=?1 ORDER BY access_time DESC, link_id LIMIT ?2)`, userID, kept)
	return err
}

// SearchQueueItem is a recently accessed, active node with what is known
// about its extract, its last failed extraction and its lease for one
// extractor. Null strings and times mean there is none.
type SearchQueueItem struct {
	VolumeID, LinkID                string
	LastEvent                       int64
	ActiveRevisionID                string
	ExtractVersion, ExtractRevision sql.NullString
	ExtractEvent                    sql.NullInt64
	IssueVersion, IssueRevision     sql.NullString
	IssueEvent                      sql.NullInt64
	LeaseClientUID                  sql.NullString
	LeaseDeadline                   sql.NullInt64
}

// SearchQueueItems lists a person's recently accessed nodes on active
// volumes, newest first, for one extractor.
func SearchQueueItems(ctx context.Context, q Querier, userID, extractor string) ([]SearchQueueItem, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.volume_id, r.link_id, (SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=r.volume_id AND link_id=r.link_id), COALESCE(l.active_revision_id,''),
		e.version, e.revision_id, e.link_event, i.version, i.revision_id, i.link_event, q.client_uid, q.deadline
		FROM recently_accessed r
		JOIN volumes v ON v.id=r.volume_id AND v.state=1
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=1
		LEFT JOIN search_extracts e ON e.user_id=r.user_id AND e.volume_id=r.volume_id AND e.link_id=r.link_id AND e.extractor=?2
		LEFT JOIN search_issues i ON i.user_id=r.user_id AND i.volume_id=r.volume_id AND i.link_id=r.link_id AND i.extractor=?2
		LEFT JOIN search_leases q ON q.user_id=r.user_id AND q.volume_id=r.volume_id AND q.link_id=r.link_id AND q.extractor=?2
		WHERE r.user_id=?1 ORDER BY r.access_time DESC, r.link_id`, userID, extractor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchQueueItem{}
	for rows.Next() {
		var it SearchQueueItem
		if err := rows.Scan(&it.VolumeID, &it.LinkID, &it.LastEvent, &it.ActiveRevisionID, &it.ExtractVersion, &it.ExtractRevision, &it.ExtractEvent,
			&it.IssueVersion, &it.IssueRevision, &it.IssueEvent, &it.LeaseClientUID, &it.LeaseDeadline); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LeaseSearchItem hands a node to a client to extract until deadline.
func LeaseSearchItem(ctx context.Context, q Querier, userID, volumeID, linkID, extractor, clientUID string, deadline int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO search_leases(user_id,volume_id,link_id,extractor,client_uid,deadline) VALUES(?,?,?,?,?,?)
		ON CONFLICT(user_id,volume_id,link_id,extractor) DO UPDATE SET client_uid=excluded.client_uid, deadline=excluded.deadline`,
		userID, volumeID, linkID, extractor, clientUID, deadline)
	return err
}

// LastLinkEvent is the ID of a link's latest event, 0 when it has none.
func LastLinkEvent(ctx context.Context, q Querier, volumeID, linkID string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM events WHERE volume_id=? AND link_id=?`, volumeID, linkID).Scan(&id)
	return id, err
}

// SearchExtract is what a client extracted from a node for search. KeyV1 and
// KeyV2 take nil for NULL.
type SearchExtract struct {
	UserID, VolumeID, LinkID, Extractor, Version, RevisionID string
	LinkEvent                                                int64
	BlobID, Data, KeyUser                                    string
	KeyV1, KeyV2                                             any
	ClientUID                                                string
	Created                                                  int64
}

// SaveSearchExtract stores or replaces a node's extract.
func SaveSearchExtract(ctx context.Context, q Querier, e SearchExtract) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO search_extracts(volume_id,link_id,extractor,version,revision_id,link_event,blob_id,data,
		user_id,key_user,key_v1,key_v2,client_uid,created) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id,volume_id,link_id,extractor) DO UPDATE SET version=excluded.version, revision_id=excluded.revision_id,
		link_event=excluded.link_event, blob_id=excluded.blob_id, data=excluded.data,
		key_user=excluded.key_user, key_v1=excluded.key_v1, key_v2=excluded.key_v2, client_uid=excluded.client_uid, created=excluded.created`,
		e.VolumeID, e.LinkID, e.Extractor, e.Version, e.RevisionID, e.LinkEvent, e.BlobID, e.Data,
		e.UserID, e.KeyUser, e.KeyV1, e.KeyV2, e.ClientUID, e.Created)
	return err
}

// DeleteSearchIssue forgets a failed extraction of a node.
func DeleteSearchIssue(ctx context.Context, q Querier, userID, volumeID, linkID, extractor string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM search_issues WHERE user_id=? AND volume_id=? AND link_id=? AND extractor=?`,
		userID, volumeID, linkID, extractor)
	return err
}

// DeleteSearchLease ends a client's lease on a node.
func DeleteSearchLease(ctx context.Context, q Querier, userID, volumeID, linkID, extractor string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM search_leases WHERE user_id=? AND volume_id=? AND link_id=? AND extractor=?`,
		userID, volumeID, linkID, extractor)
	return err
}

// SearchIssue is a node a client could not extract.
type SearchIssue struct {
	UserID, VolumeID, LinkID, Extractor, Version, RevisionID string
	LinkEvent                                                int64
	Reason, ClientUID                                        string
	Created                                                  int64
}

// SaveSearchIssue stores or replaces a failed extraction.
func SaveSearchIssue(ctx context.Context, q Querier, i SearchIssue) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO search_issues(user_id,volume_id,link_id,extractor,version,revision_id,link_event,reason,client_uid,created)
		VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(user_id,volume_id,link_id,extractor) DO UPDATE SET version=excluded.version,
		revision_id=excluded.revision_id, link_event=excluded.link_event, reason=excluded.reason,
		client_uid=excluded.client_uid, created=excluded.created`,
		i.UserID, i.VolumeID, i.LinkID, i.Extractor, i.Version, i.RevisionID, i.LinkEvent, i.Reason, i.ClientUID, i.Created)
	return err
}

// RecentExtract is a recently accessed, active node with its extract for one
// extractor. Version is null when there is no extract.
type RecentExtract struct {
	VolumeID, LinkID                             string
	AccessTime                                   int64
	Version, BlobID, Data, KeyUser, KeyV1, KeyV2 sql.NullString
}

// RecentExtracts pages through a person's recently accessed nodes on active
// volumes, newest first, after (afterTime, afterID).
func RecentExtracts(ctx context.Context, q Querier, userID, extractor string, afterTime int64, afterID string, limit int) ([]RecentExtract, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.volume_id, r.link_id, r.access_time, e.version, e.blob_id, e.data, e.key_user, e.key_v1, e.key_v2
		FROM recently_accessed r
		JOIN volumes v ON v.id=r.volume_id AND v.state=1
		JOIN links l ON l.volume_id=r.volume_id AND l.id=r.link_id AND l.state=1
		LEFT JOIN search_extracts e ON e.user_id=r.user_id AND e.volume_id=r.volume_id AND e.link_id=r.link_id AND e.extractor=?2
		WHERE r.user_id=?1 AND (r.access_time<?3 OR (r.access_time=?3 AND r.link_id>?4))
		ORDER BY r.access_time DESC, r.link_id LIMIT ?5`, userID, extractor, afterTime, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecentExtract{}
	for rows.Next() {
		var r RecentExtract
		if err := rows.Scan(&r.VolumeID, &r.LinkID, &r.AccessTime, &r.Version, &r.BlobID, &r.Data, &r.KeyUser, &r.KeyV1, &r.KeyV2); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
