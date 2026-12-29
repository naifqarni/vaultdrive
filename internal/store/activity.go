package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// The Drive activity feed and its email digest (internal/server/activity.go
// and activity_mail.go).

// Activity is one entry of the feed.
type Activity struct {
	ID                                       int64
	VolumeID, LinkID, ParentID, FromParentID string
	Actor, Target, Act, Detail               string
	LinkType                                 int
	Created                                  int64
}

// AddActivity records an entry. It runs in the transaction of the change it
// describes, so pass that transaction's querier.
func AddActivity(ctx context.Context, q Querier, a Activity) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO activity(volume_id,link_id,link_type,parent_id,from_parent_id,actor_user,target_user,action,detail,created)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, a.VolumeID, a.LinkID, a.LinkType, a.ParentID, a.FromParentID, a.Actor, a.Target, a.Act, a.Detail, Now())
	return err
}

// ShareLink returns the volume, link, link type and parent ("" at the top)
// of a share's link, or ErrNotFound.
func ShareLink(ctx context.Context, q Querier, shareID string) (volumeID, linkID string, linkType int, parentID string, err error) {
	var parent sql.NullString
	err = q.QueryRowContext(ctx, `SELECT s.volume_id, s.link_id, l.type, l.parent_id FROM shares s JOIN links l ON l.volume_id=s.volume_id AND l.id=s.link_id
		WHERE s.id=?`, shareID).Scan(&volumeID, &linkID, &linkType, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return volumeID, linkID, linkType, parent.String, err
}

// ActivitySettings returns a person's saved feed settings (JSON), or
// ErrNotFound when they have none.
func ActivitySettings(ctx context.Context, q Querier, userID string) (string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT data FROM activity_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return raw, err
}

// SetActivitySettings saves a person's feed settings. Turning emails on
// (startMail) starts the digest from the newest entry, not with a mail of
// everything so far.
func SetActivitySettings(ctx context.Context, q Querier, userID, data string, emailOn, startMail bool, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO activity_settings(user_id,data,email_on) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET data=excluded.data, email_on=excluded.email_on`, userID, data, emailOn); err != nil {
		return err
	}
	if !startMail {
		return nil
	}
	_, err := q.ExecContext(ctx, `UPDATE activity_settings SET mailed_id=(SELECT COALESCE(MAX(id),0) FROM activity), mailed_at=?
		WHERE user_id=?`, now, userID)
	return err
}

// ActivityMailUser is a person who gets the digest, with the last entry
// mailed to them.
type ActivityMailUser struct {
	UserID string
	Mailed int64
}

// ActivityMailUsers lists the people who get the digest.
func ActivityMailUsers(ctx context.Context, q Querier) ([]ActivityMailUser, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id, mailed_id FROM activity_settings WHERE email_on=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivityMailUser{}
	for rows.Next() {
		var u ActivityMailUser
		if err := rows.Scan(&u.UserID, &u.Mailed); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ClaimActivityMail moves a person's mailed entry from mailed to last. It
// reports false when another server claimed it first.
func ClaimActivityMail(ctx context.Context, q Querier, userID string, mailed, last, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE activity_settings SET mailed_id=?, mailed_at=? WHERE user_id=? AND mailed_id=?`,
		last, now, userID, mailed)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ActivityVolumes maps each live volume whose activity a person may read to
// whether they own it: their own volumes, and those holding a share they
// are a member of.
func ActivityVolumes(ctx context.Context, q Querier, userID string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, 1 FROM volumes WHERE user_id=? AND state=1
		UNION SELECT DISTINCT s.volume_id, 0 FROM members m JOIN shares s ON s.id=m.share_id
		JOIN volumes v ON v.id=s.volume_id WHERE m.user_id=? AND v.user_id<>? AND v.state=1`, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var owner int
		if err := rows.Scan(&id, &owner); err != nil {
			return nil, err
		}
		out[id] = out[id] || owner == 1
	}
	return out, rows.Err()
}

// ActivityFilter selects entries of the feed for one person.
type ActivityFilter struct {
	UserID       string   // entries naming them (invited or removed)
	Volumes      []string // and entries in these volumes
	Volume, Link string   // narrow to one volume or one item
	Forward      bool     // oldest first after Cursor, else newest first before it
	Cursor       int64    // 0 with !Forward: from the newest
	Limit        int
}

// ActivityBatch reads the next entries of a filter. A deleted volume takes
// its history with it. The rows are read in full before it returns, so the
// caller may run more queries on a one-connection pool.
func ActivityBatch(ctx context.Context, q Querier, f ActivityFilter) ([]Activity, error) {
	args := []any{f.UserID}
	where := `(target_user=?`
	if len(f.Volumes) > 0 {
		where += ` OR volume_id IN (?` + strings.Repeat(",?", len(f.Volumes)-1) + `)`
		for _, v := range f.Volumes {
			args = append(args, v)
		}
	}
	where += `) AND volume_id NOT IN (SELECT id FROM volumes WHERE state<>1)`
	if f.Volume != "" {
		where += ` AND volume_id=?`
		args = append(args, f.Volume)
	}
	if f.Link != "" {
		where += ` AND link_id=?`
		args = append(args, f.Link)
	}
	order := `DESC`
	switch {
	case f.Forward:
		where += ` AND id>?`
		args = append(args, f.Cursor)
		order = `ASC`
	case f.Cursor > 0:
		where += ` AND id<?`
		args = append(args, f.Cursor)
	}
	args = append(args, f.Limit)
	rows, err := q.QueryContext(ctx, `SELECT id, volume_id, link_id, link_type, parent_id, from_parent_id, actor_user, target_user, action, detail, created
		FROM activity WHERE `+where+` ORDER BY id `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var r Activity
		if err := rows.Scan(&r.ID, &r.VolumeID, &r.LinkID, &r.LinkType, &r.ParentID, &r.FromParentID, &r.Actor, &r.Target, &r.Act,
			&r.Detail, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
