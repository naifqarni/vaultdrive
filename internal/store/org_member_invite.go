package store

import (
	"context"
	"database/sql"
	"errors"
)

// Invited organization members: their placeholder account, their invitation
// and the link that lets them join (internal/server/org_member_invite.go).

// InvitedMember is the membership made for someone invited by email, before
// they join: active (state 1), not an owner, no temporary password.
type InvitedMember struct {
	ID, OrgID, UserID      string
	Role                   int
	Private                bool
	MaxVPN, MaxAI, MaxLumo int64
	Created                int64
}

// AddInvitedMember stores the membership of an invited user.
func AddInvitedMember(ctx context.Context, q Querier, m InvitedMember) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,temporary_password,created)
		VALUES(?,?,?,?,?,1,0,?,?,?,0,?)`, m.ID, m.OrgID, m.UserID, m.Role, boolInt(m.Private), m.MaxVPN, m.MaxAI, m.MaxLumo, m.Created)
	return err
}

// AddInvitedAddress gives an invited user their first address. An unvouched
// one stays out of key transparency.
func AddInvitedAddress(ctx context.Context, q Querier, id, userID, email string, unvouched bool) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO addresses(id,user_id,email,ord,unvouched) VALUES(?,?,?,1,?)`, id, userID, email, boolInt(unvouched))
	return err
}

// InvitationRequest is the organization's request, sent with an invitation,
// for a copy of the invited user's key. Empty data and signature are stored
// as NULL.
type InvitationRequest struct {
	MemberID, AdminEmail, InvitationEmail, Data, Signature string
	State                                                  int
	PrivateIntent                                          bool
	Created                                                int64
}

// AddInvitationRequest stores an invitation's request.
func AddInvitationRequest(ctx context.Context, q Querier, r InvitationRequest) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,invitation_data,invitation_signature,private_intent,created)
		VALUES(?,?,?,?,?,?,?,?)`, r.MemberID, r.State, r.AdminEmail, r.InvitationEmail, nullIfEmpty(r.Data), nullIfEmpty(r.Signature),
		boolInt(r.PrivateIntent), r.Created)
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// SetJoinToken stores the hash of the link about to be emailed to an invited
// user, in place of any earlier one.
func SetJoinToken(ctx context.Context, q Querier, memberID, userID, tokenHash string, expires, sentAt int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_join_tokens(member_id,user_id,token_hash,expires,sent_at) VALUES(?,?,?,?,?)
		ON CONFLICT(member_id) DO UPDATE SET token_hash=excluded.token_hash, expires=excluded.expires, sent_at=excluded.sent_at`,
		memberID, userID, tokenHash, expires, sentAt)
	return err
}

// HoldJoinToken marks an invited user as waiting for a link not yet emailed
// (sent_at 0).
func HoldJoinToken(ctx context.Context, q Querier, memberID, userID, tokenHash string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_join_tokens(member_id,user_id,token_hash,expires,sent_at) VALUES(?,?,?,?,0)`,
		memberID, userID, tokenHash, expires)
	return err
}

// HasJoinToken says whether a member still has a join link waiting.
func HasJoinToken(ctx context.Context, q Querier, memberID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_join_tokens WHERE member_id=?`, memberID).Scan(&n)
	return n > 0, err
}

// JoinTokenUser is the invited user a join link's hash belongs to, and when
// it expires (ErrNotFound for none).
func JoinTokenUser(ctx context.Context, q Querier, tokenHash string) (userID string, expires int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT user_id, expires FROM org_join_tokens WHERE token_hash=?`, tokenHash).Scan(&userID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, expires, err
}

// JoiningMember is the membership and organization of a user who still has a
// join link (ErrNotFound for none).
func JoiningMember(ctx context.Context, q Querier, userID string) (memberID, orgID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT t.member_id, m.org_id FROM org_join_tokens t JOIN org_members m ON m.id=t.member_id WHERE t.user_id=?`, userID).
		Scan(&memberID, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return memberID, orgID, err
}

// DeleteJoinTokens ends a member's join links.
func DeleteJoinTokens(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_join_tokens WHERE member_id=?`, memberID)
	return err
}

// RequestPrivateIntent is whether the invitation asked for the member's keys
// to stay their own. found is false when no request is left.
func RequestPrivateIntent(ctx context.Context, q Querier, memberID string) (private, found bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT private_intent FROM org_unprivatizations WHERE member_id=?`, memberID).Scan(&private)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return private, err == nil, err
}

// MakeMemberPrivate marks a membership's keys as the member's own.
func MakeMemberPrivate(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET private=1 WHERE id=?`, memberID)
	return err
}

// StoreOrgKeyCopy keeps the copy of a member's key made for the organization
// on its request, moving the request to state. It reports how many requests
// it changed.
func StoreOrgKeyCopy(ctx context.Context, q Querier, memberID string, state int, keys, activationToken string) (int64, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_unprivatizations SET state=?, private_keys=?, activation_token=? WHERE member_id=?`,
		state, keys, activationToken, memberID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PendingSSOJoin is the membership of a single sign-on user whose
// organization waits, in state, for a copy of their key (ErrNotFound for
// none).
func PendingSSOJoin(ctx context.Context, q Querier, userID string, state int) (memberID, orgID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT m.id, m.org_id FROM org_members m JOIN users u ON u.id=m.user_id
		JOIN org_unprivatizations p ON p.member_id=m.id WHERE u.id=? AND u.sso=1 AND p.state=? AND p.private_intent=0`, userID, state).
		Scan(&memberID, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return memberID, orgID, err
}
