package store

import (
	"context"
	"database/sql"
	"errors"
)

// TenantOf is a user's tenant: their organization, or the user themselves.
func TenantOf(ctx context.Context, q Querier, userID string) (string, error) {
	var t string
	err := q.QueryRowContext(ctx, `SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&t)
	return t, err
}

// IsRealOrg reports whether a tenant is an organization that has set up
// its key, as opposed to a personal account's organization of one.
func IsRealOrg(ctx context.Context, q Querier, tenant string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM organizations WHERE id=? AND private_key IS NOT NULL AND private_key<>''`, tenant).Scan(&n)
	return n > 0, err
}

// OrgsLinked reports whether two organizations have a link in state.
func OrgsLinked(ctx context.Context, q Querier, a, b string, state int) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_links WHERE state=?3 AND ((org_a=?1 AND org_b=?2) OR (org_a=?2 AND org_b=?1))`,
		a, b, state).Scan(&n)
	return n > 0, err
}

// ExternalSharing is a tenant's sharing policy for people outside it;
// ErrNotFound if the tenant is no organization.
func ExternalSharing(ctx context.Context, q Querier, tenant string) (int, error) {
	var p int
	err := q.QueryRowContext(ctx, `SELECT external_sharing FROM organizations WHERE id=?`, tenant).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return p, err
}

// PublicLinks is a tenant's public link policy; ErrNotFound if the tenant
// is no organization.
func PublicLinks(ctx context.Context, q Querier, tenant string) (bool, error) {
	var on int
	err := q.QueryRowContext(ctx, `SELECT public_links FROM organizations WHERE id=?`, tenant).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return on != 0, err
}

// SetExternalSharing changes an organization's sharing policy.
func SetExternalSharing(ctx context.Context, q Querier, orgID string, p int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET external_sharing=? WHERE id=?`, p, orgID)
	return err
}

// SetPublicLinks changes an organization's public link policy.
func SetPublicLinks(ctx context.Context, q Querier, orgID string, on int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET public_links=? WHERE id=?`, on, orgID)
	return err
}

// OrgLink is a link between two organizations: org A asked, org B
// accepted ("" while pending).
type OrgLink struct {
	ID, A, B                   string
	State                      int
	Created, Expires, Accepted int64
}

// OrgLinks are an organization's links in state active, and the others not
// yet expired at now, oldest first.
func OrgLinks(ctx context.Context, q Querier, orgID string, active int, now int64) ([]OrgLink, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, org_a, org_b, state, created, expires, accepted FROM org_links
		WHERE (org_a=?1 OR org_b=?1) AND (state=?2 OR expires>?3) ORDER BY created`, orgID, active, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrgLink{}
	for rows.Next() {
		var l OrgLink
		if err := rows.Scan(&l.ID, &l.A, &l.B, &l.State, &l.Created, &l.Expires, &l.Accepted); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// AddOrgLinkRequest records a pending link asked for by orgID, accepted
// with the code whose hash is codeHash.
func AddOrgLinkRequest(ctx context.Context, q Querier, id, orgID, codeHash string, state int, now, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_links(id,org_a,org_b,code_hash,state,created,expires) VALUES(?,?,'',?,?,?,?)`,
		id, orgID, codeHash, state, now, expires)
	return err
}

// PendingOrgLinkByCode is the pending, unexpired link for a code hash;
// ErrNotFound if none.
func PendingOrgLinkByCode(ctx context.Context, q Querier, codeHash string, pending int, now int64) (id, from string, created int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, org_a, created FROM org_links WHERE code_hash=? AND state=? AND expires>?`,
		codeHash, pending, now).Scan(&id, &from, &created)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, from, created, err
}

// AcceptOrgLink makes a pending link active between its asker and orgID,
// and forgets its code. Only one accept wins: ErrNotFound when the link is
// no longer pending (another accept, run at the same time, took it).
func AcceptOrgLink(ctx context.Context, q Querier, id, orgID string, pending, active int, now int64) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_links SET org_b=?, state=?, code_hash=NULL, accepted=?
		WHERE id=? AND state=? AND code_hash IS NOT NULL`, orgID, active, now, id, pending)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	return err
}

// OrgLinkOf is one of an organization's links; ErrNotFound if it is not
// one of orgID's.
func OrgLinkOf(ctx context.Context, q Querier, id, orgID string) (a, b string, state int, err error) {
	err = q.QueryRowContext(ctx, `SELECT org_a, org_b, state FROM org_links WHERE id=? AND (org_a=?2 OR org_b=?2)`, id, orgID).Scan(&a, &b, &state)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return a, b, state, err
}

// DeleteOrgLink removes a link.
func DeleteOrgLink(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_links WHERE id=?`, id)
	return err
}

// AcrossMember is a share membership held across two tenants.
type AcrossMember struct{ ID, ShareID, UserID, Email string }

// MembersAcross are the memberships of shares on owner's volumes held by
// accounts (not guests) of tenant other.
func MembersAcross(ctx context.Context, q Querier, owner, other string) ([]AcrossMember, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, share_id, user_id, email FROM members WHERE share_id IN (SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.tenant_id=?1)
		AND user_id IN (SELECT id FROM users WHERE tenant_id=?2 AND guest_of='')`, owner, other)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AcrossMember{}
	for rows.Next() {
		var r AcrossMember
		if err := rows.Scan(&r.ID, &r.ShareID, &r.UserID, &r.Email); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteShareMember removes one share membership.
func DeleteShareMember(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM members WHERE id=?`, id)
	return err
}

// InviteesAcross are the accounts (not guests) of tenant other invited to
// shares on owner's volumes.
func InviteesAcross(ctx context.Context, q Querier, owner, other string) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT invitee_user_id FROM invitations WHERE share_id IN (SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.tenant_id=?1)
		AND invitee_user_id IN (SELECT id FROM users WHERE tenant_id=?2 AND guest_of='')`, owner, other)
}

// DeleteShareInvitationsAcross removes those invitations, and says how many.
func DeleteShareInvitationsAcross(ctx context.Context, q Querier, owner, other string) (int64, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM invitations WHERE share_id IN (SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.tenant_id=?1)
		AND invitee_user_id IN (SELECT id FROM users WHERE tenant_id=?2 AND guest_of='')`, owner, other)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return n, err
}
