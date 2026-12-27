package store

import (
	"context"
	"database/sql"
	"errors"
)

// Organization overview: the counts behind the first page of an
// organization's settings. Every count is taken within one organization.

// OrgOverview is what the overview page counts. Domain is nil when the
// organization has no custom domain.
type OrgOverview struct {
	Name                   string
	Created                int64
	HasKey, HasIdentity    bool
	SharingPolicy          int
	Seats, Admins, Invited int64
	Suspended, SSOUsers    int64
	AssignedSpace          int64
	// Accounts that have joined and are not suspended, and how many of
	// those have no second factor or no recovery method.
	Active, WithoutTwoFactor, WithoutRecovery int64
	Domain                                    *OrgDomain
	SCIMEnabled                               bool
	SCIMUsers                                 int64
	Guests, LinkedOrgs, PendingLinks, Drives  int64
}

// OrgDomain is an organization's custom domain and its last check.
type OrgDomain struct {
	Domain     string
	Verified   bool
	Checked    int64
	CheckError string
}

// ReadOrgOverview counts one organization. adminRole is the member role
// counted as an administrator.
func ReadOrgOverview(ctx context.Context, q Querier, orgID string, adminRole int) (*OrgOverview, error) {
	var o OrgOverview
	if err := q.QueryRowContext(ctx, `SELECT name, created, private_key IS NOT NULL, fingerprint_signature IS NOT NULL, external_sharing
		FROM organizations WHERE id=?`, orgID).Scan(&o.Name, &o.Created, &o.HasKey, &o.HasIdentity, &o.SharingPolicy); err != nil {
		return nil, err
	}
	// Every row of org_members takes a seat, invitations too.
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN m.role=? THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN m.user_id IS NULL OR m.state=2 OR EXISTS(SELECT 1 FROM org_join_tokens t WHERE t.member_id=m.id) THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN u.suspended>0 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN u.sso=1 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(u.max_space),0)
		FROM org_members m LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=?`, adminRole, orgID).
		Scan(&o.Seats, &o.Admins, &o.Invited, &o.Suspended, &o.SSOUsers, &o.AssignedSpace); err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN NOT EXISTS(SELECT 1 FROM totp t WHERE t.user_id=u.id AND t.secret IS NOT NULL)
			AND NOT EXISTS(SELECT 1 FROM fido2_keys f WHERE f.user_id=u.id) THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN NOT EXISTS(SELECT 1 FROM mnemonics n WHERE n.user_id=u.id AND n.status=3)
			AND NOT EXISTS(SELECT 1 FROM recovery_secrets r WHERE r.user_id=u.id) THEN 1 ELSE 0 END),0)
		FROM org_members m JOIN users u ON u.id=m.user_id
		WHERE m.org_id=? AND m.state=1 AND u.suspended=0
		AND NOT EXISTS(SELECT 1 FROM org_join_tokens t WHERE t.member_id=m.id)`, orgID).
		Scan(&o.Active, &o.WithoutTwoFactor, &o.WithoutRecovery); err != nil {
		return nil, err
	}
	var d OrgDomain
	var verified int
	switch err := q.QueryRowContext(ctx, `SELECT domain, verified, checked, check_error FROM org_domains WHERE org_id=?`, orgID).
		Scan(&d.Domain, &verified, &d.Checked, &d.CheckError); {
	case err == nil:
		d.Verified = verified == 1
		o.Domain = &d
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	var scim int
	switch err := q.QueryRowContext(ctx, `SELECT enabled FROM scim_tokens WHERE org_id=?`, orgID).Scan(&scim); {
	case err == nil, errors.Is(err, sql.ErrNoRows):
		o.SCIMEnabled = scim == 1
	default:
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM scim_users WHERE org_id=? AND active=1`, orgID).Scan(&o.SCIMUsers); err != nil {
		return nil, err
	}
	if err := q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM users WHERE guest_of=?1),
		(SELECT COUNT(*) FROM org_links WHERE state=2 AND (org_a=?1 OR org_b=?1)),
		(SELECT COUNT(*) FROM org_links WHERE state=1 AND org_a=?1),
		(SELECT COUNT(*) FROM volumes WHERE org_id=?1)`, orgID).Scan(&o.Guests, &o.LinkedOrgs, &o.PendingLinks, &o.Drives); err != nil {
		return nil, err
	}
	return &o, nil
}
