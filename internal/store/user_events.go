package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Account events (user_events): what changed in an account, which the
// clients' event loops page through.

// UserEvent is one account event.
type UserEvent struct {
	ID     int64
	Kind   int
	Target string
}

// NewestUserEvent is the ID of the newest account event of any account (0
// for none).
func NewestUserEvent(ctx context.Context, q Querier) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM user_events`).Scan(&id)
	return id, err
}

// UserEventsOfKinds lists up to limit of a user's events after since whose
// kind is one of kinds (not empty), in order.
func UserEventsOfKinds(ctx context.Context, q Querier, userID string, since int64, kinds []int, limit int) ([]UserEvent, error) {
	args := []any{userID, since}
	for _, k := range kinds {
		args = append(args, k)
	}
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, `SELECT id, kind, target FROM user_events WHERE user_id=? AND id>? AND kind IN (?`+
		strings.Repeat(",?", len(kinds)-1)+`) ORDER BY id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserEvent{}
	for rows.Next() {
		var e UserEvent
		if err := rows.Scan(&e.ID, &e.Kind, &e.Target); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AddUserEvent records an account event. Readers page by event ID, so the
// caller holds the lock "user_events:<userID>" (Lock) in the same
// transaction.
func AddUserEvent(ctx context.Context, q Querier, userID string, kind int, target string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO user_events(user_id,kind,target,created) VALUES(?,?,?,?)`, userID, kind, target, now)
	return err
}

// NewestUserEventOf is the ID of a user's newest account event (0 for none).
func NewestUserEventOf(ctx context.Context, q Querier, userID string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM user_events WHERE user_id=?`, userID).Scan(&id)
	return id, err
}

// UserEventsAfter lists up to limit of a user's events after since, in
// order.
func UserEventsAfter(ctx context.Context, q Querier, userID string, since int64, limit int) ([]UserEvent, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, kind, target FROM user_events WHERE user_id=? AND id>? ORDER BY id LIMIT ?`, userID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserEvent{}
	for rows.Next() {
		var e UserEvent
		if err := rows.Scan(&e.ID, &e.Kind, &e.Target); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// UserSnapshot is what a user's event loop last saw of their account:
// hashes of the user, their settings and (JSON) their addresses.
type UserSnapshot struct {
	User, Settings, Addresses string
}

// GetUserSnapshot returns a user's snapshot, or ErrNotFound before the
// first look.
func GetUserSnapshot(ctx context.Context, q Querier, userID string) (UserSnapshot, error) {
	var s UserSnapshot
	err := q.QueryRowContext(ctx, `SELECT hash, settings, addresses FROM user_snapshots WHERE user_id=?`, userID).Scan(&s.User, &s.Settings, &s.Addresses)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return s, err
}

// AddUserSnapshot stores a user's first snapshot.
func AddUserSnapshot(ctx context.Context, q Querier, userID string, s UserSnapshot) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO user_snapshots(user_id,hash,settings,addresses) VALUES(?,?,?,?)`,
		userID, s.User, s.Settings, s.Addresses)
	return err
}

// SetUserSnapshot replaces a user's snapshot.
func SetUserSnapshot(ctx context.Context, q Querier, userID string, s UserSnapshot) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE user_snapshots SET hash=?, settings=?, addresses=? WHERE user_id=?`,
		s.User, s.Settings, s.Addresses, userID)
	return err
}

// ShareSelect picks shares: every field set narrows the choice. An empty
// field does not narrow it, so callers pass only IDs they have checked
// (an empty selection still picks no share).
type ShareSelect struct {
	VolumeID, LinkID string
	NotRoot          bool   // leave out volumes' root shares
	ShareID          string // one share
	MemberID         string // only this membership (MembersOfShares)
	Permissions      int    // only members with exactly these (MembersOfShares)
}

func (sel ShareSelect) where(memberAlias bool) (string, []any) {
	var conds []string
	var args []any
	add := func(c string, a any) {
		conds = append(conds, c)
		args = append(args, a)
	}
	if sel.VolumeID != "" {
		add(`s.volume_id=?`, sel.VolumeID)
	}
	if sel.LinkID != "" {
		add(`s.link_id=?`, sel.LinkID)
	}
	if sel.NotRoot {
		conds = append(conds, `s.type<>1`)
	}
	if sel.ShareID != "" {
		add(`s.id=?`, sel.ShareID)
	}
	if memberAlias && sel.MemberID != "" {
		add(`m.id=?`, sel.MemberID)
	}
	if memberAlias && sel.Permissions != 0 {
		add(`m.permissions=?`, sel.Permissions)
	}
	if len(conds) == 0 {
		return `FALSE`, nil // never every share
	}
	return strings.Join(conds, ` AND `), args
}

// MembersOfShares lists the people who are members of the shares sel picks.
func MembersOfShares(ctx context.Context, q Querier, sel ShareSelect) ([]string, error) {
	where, args := sel.where(true)
	return strings1(ctx, q, `SELECT DISTINCT m.user_id FROM members m JOIN shares s ON s.id=m.share_id WHERE `+where, args...)
}

// InviteesOfShares lists the people with a pending invitation to the shares
// sel picks (MemberID and Permissions don't apply).
func InviteesOfShares(ctx context.Context, q Querier, sel ShareSelect) ([]string, error) {
	where, args := sel.where(false)
	return strings1(ctx, q, `SELECT DISTINCT i.invitee_user_id FROM invitations i JOIN shares s ON s.id=i.share_id WHERE `+where, args...)
}
