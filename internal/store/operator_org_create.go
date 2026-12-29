package store

import (
	"context"
	"database/sql"
	"errors"
)

// The operator console making an organization with its first
// administrator, and inviting that administrator
// (internal/server/operator_org_create.go).

// LoginOrAddressTakenFold says whether an account is named email, or has it
// as an address, ignoring case. email must be lower case.
func LoginOrAddressTakenFold(ctx context.Context, q Querier, email string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE LOWER(name)=?1 OR id IN (SELECT user_id FROM addresses WHERE LOWER(email)=?1)`, email).Scan(&n)
	return n > 0, err
}

// OrgNameTakenFold says whether an organization has this name, ignoring
// case. name must be lower case.
func OrgNameTakenFold(ctx context.Context, q Querier, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations WHERE LOWER(name)=?`, name).Scan(&n)
	return n > 0, err
}

// AddOrganization stores a new organization.
func AddOrganization(ctx context.Context, q Querier, id, name string, created, maxSpace, maxMembers int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO organizations(id,name,created,max_space,max_members) VALUES(?,?,?,?,?)`,
		id, name, created, maxSpace, maxMembers)
	return err
}

// AddOrgOwner makes a user an organization's owner, with keys of their own
// (private) and active.
func AddOrgOwner(ctx context.Context, q Querier, memberID, orgID, userID string, role int, maxVPN, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,1,?,?)`,
		memberID, orgID, userID, role, maxVPN, created)
	return err
}

// AddOwnerInvitation records the invitation of an organization's first
// administrator, whose keys stay their own.
func AddOwnerInvitation(ctx context.Context, q Querier, memberID string, state int, email string, created int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,private_intent,created) VALUES(?,?,'',?,1,?)`,
		memberID, state, email, created)
	return err
}

// AdminInvite is the waiting invitation of an organization's first
// administrator.
type AdminInvite struct {
	OrgName, MemberID, UserID, Email string
	SentAt                           int64
}

// PendingAdminInvite is an organization's owner's waiting invitation
// (ErrNotFound for none).
func PendingAdminInvite(ctx context.Context, q Querier, orgID string) (AdminInvite, error) {
	var a AdminInvite
	err := q.QueryRowContext(ctx, `SELECT o.name, m.id, m.user_id, p.invitation_email, t.sent_at FROM organizations o
		JOIN org_members m ON m.org_id=o.id AND m.owner=1 JOIN org_join_tokens t ON t.member_id=m.id
		JOIN org_unprivatizations p ON p.member_id=m.id WHERE o.id=?`, orgID).Scan(&a.OrgName, &a.MemberID, &a.UserID, &a.Email, &a.SentAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return a, err
}

// ResendJoinToken replaces a member's join link if it was last sent at
// prevSentAt: of two sends at once, one wins. It reports whether this one
// did.
func ResendJoinToken(ctx context.Context, q Querier, memberID, tokenHash string, expires, sentAt, prevSentAt int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_join_tokens SET token_hash=?, expires=?, sent_at=? WHERE member_id=? AND sent_at=?`,
		tokenHash, expires, sentAt, memberID, prevSentAt)
	return oneRow(res, err)
}

// AllOrgDomains lists every organization's address.
func AllOrgDomains(ctx context.Context, q Querier) ([]string, error) {
	return strings1(ctx, q, `SELECT domain FROM org_domains`)
}
