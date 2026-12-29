package store

import (
	"context"
	"database/sql"
	"errors"
)

// Reminder emails from an organization's administrators: the hourly claim
// and the members they go to.

// ClaimOrgReminder records that an organization sends the reminder kept
// under key at now, unless one was sent less than every seconds ago. It is
// one statement, so two clicks at once claim it once, and every other key
// of the organization's settings is kept. It reports whether it claimed it.
func ClaimOrgReminder(ctx context.Context, q Querier, orgID, key string, now, every int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations
		SET settings = (settings::jsonb || jsonb_build_object(?2::text, ?3::bigint))::text
		WHERE id=?1 AND (settings::jsonb ->> ?2 IS NULL OR (settings::jsonb ->> ?2)::numeric + ?4 <= ?3)`, orgID, key, now, every)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// OrgMemberUsers lists the accounts of an organization's members in a
// state (invitations without an account left out).
func OrgMemberUsers(ctx context.Context, q Querier, orgID string, state int) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL AND state=? ORDER BY user_id`, orgID, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// OrgName is an organization's name (ErrNotFound when there is none).
func OrgName(ctx context.Context, q Querier, orgID string) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, `SELECT name FROM organizations WHERE id=?`, orgID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// HasRecovery reports whether a user has a recovery phrase that is set or a
// recovery file.
func HasRecovery(ctx context.Context, q Querier, userID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mnemonics WHERE user_id=?1 AND status=3)
		OR EXISTS(SELECT 1 FROM recovery_secrets WHERE user_id=?1)`, userID).Scan(&ok)
	return ok, err
}
