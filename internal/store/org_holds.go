package store

import (
	"context"
	"database/sql"
	"errors"
)

// VolumeHeld reports whether a legal hold covers a volume: one on the
// whole organization it belongs to, or one on its owner.
func VolumeHeld(ctx context.Context, q Querier, volumeID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM legal_holds h, volumes v WHERE v.id=? AND h.released=0
		AND ((h.member_user_id='' AND h.org_id IN (v.tenant_id, v.org_id)) OR h.member_user_id=v.user_id)`, volumeID).Scan(&n)
	return n > 0, err
}

// UserHeld reports whether a legal hold covers an account.
func UserHeld(ctx context.Context, q Querier, userID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM legal_holds h WHERE h.released=0 AND (h.member_user_id=?1
		OR (h.member_user_id='' AND h.org_id IN (SELECT tenant_id FROM users WHERE id=?1 UNION SELECT org_id FROM org_members WHERE user_id=?1)))`, userID).Scan(&n)
	return n > 0, err
}

// HeldOrganizations are the organizations under an active legal hold, on
// the whole organization or on one of its members.
func HeldOrganizations(ctx context.Context, q Querier) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT org_id FROM legal_holds WHERE released=0`)
}

// LegalHold is a legal hold of an organization: on one member's account
// (MemberUserID, MemberID "" once they left) or on the whole organization.
type LegalHold struct {
	ID, Name, MemberUserID, MemberID string
	Created, ReleasedAt              int64
	Released                         bool
}

const holdCols = `h.id, h.name, h.member_user_id, COALESCE(om.id,''), h.created, h.released, h.released_at
	FROM legal_holds h LEFT JOIN org_members om ON om.user_id=h.member_user_id AND om.org_id=h.org_id AND h.member_user_id<>''`

func scanHold(row interface{ Scan(...any) error }) (LegalHold, error) {
	var h LegalHold
	var released int64
	err := row.Scan(&h.ID, &h.Name, &h.MemberUserID, &h.MemberID, &h.Created, &released, &h.ReleasedAt)
	h.Released = released != 0
	return h, err
}

// OrgLegalHolds are an organization's legal holds, active ones first, newest
// first.
func OrgLegalHolds(ctx context.Context, q Querier, orgID string) ([]LegalHold, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+holdCols+` WHERE h.org_id=? ORDER BY h.released, h.created DESC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LegalHold{}
	for rows.Next() {
		h, err := scanHold(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ActiveHoldCount counts an organization's active legal holds.
func ActiveHoldCount(ctx context.Context, q Querier, orgID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM legal_holds WHERE org_id=? AND released=0`, orgID).Scan(&n)
	return n, err
}

// PlaceLegalHold records a new legal hold.
func PlaceLegalHold(ctx context.Context, q Querier, id, orgID, name, memberUserID string, now int64, by string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO legal_holds(id, org_id, name, member_user_id, created, created_by) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
		id, orgID, name, memberUserID, now, by)
	return err
}

// ReleaseLegalHold releases an organization's active legal hold and
// returns it; ErrNotFound if it has no such active hold.
func ReleaseLegalHold(ctx context.Context, q Querier, id, orgID string, now int64, by string) (LegalHold, error) {
	ctx = ctxWrite(ctx) // the read below belongs to the release
	res, err := q.ExecContext(ctx, `UPDATE legal_holds SET released=1, released_at=?, released_by=? WHERE id=? AND org_id=? AND released=0`,
		now, by, id, orgID)
	if err != nil {
		return LegalHold{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return LegalHold{}, err
	}
	if n == 0 {
		return LegalHold{}, ErrNotFound
	}
	h, err := scanHold(q.QueryRowContext(ctx, `SELECT `+holdCols+` WHERE h.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return h, err
}
