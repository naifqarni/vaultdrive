package store

import (
	"context"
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
