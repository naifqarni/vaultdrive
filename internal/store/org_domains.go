package store

import (
	"context"
	"database/sql"
	"errors"
)

// Organizations' own web addresses (custom domains) and their DNS checks
// (internal/server/org_domains.go).

// OrgHost is a verified organization address and where its accounts sign in.
type OrgHost struct {
	Domain, OrgID       string
	HomeUsed, MainUntil int64
}

// VerifiedOrgHosts lists every verified organization address.
func VerifiedOrgHosts(ctx context.Context, q Querier) ([]OrgHost, error) {
	rows, err := q.QueryContext(ctx, `SELECT domain, org_id, home_used, main_until FROM org_domains WHERE verified=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrgHost{}
	for rows.Next() {
		var h OrgHost
		if err := rows.Scan(&h.Domain, &h.OrgID, &h.HomeUsed, &h.MainUntil); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// OrgHasVerifiedDomain says whether an organization's own address works.
func OrgHasVerifiedDomain(ctx context.Context, q Querier, orgID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_domains WHERE org_id=? AND verified=1`, orgID).Scan(&n)
	return n > 0, err
}

// IsVerifiedDomain says whether either name is a verified organization address.
func IsVerifiedDomain(ctx context.Context, q Querier, a, b string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_domains WHERE verified=1 AND (domain=? OR domain=?)`, a, b).Scan(&n)
	return n > 0, err
}

// DomainListEntry is one organization's address, for the certificate list.
type DomainListEntry struct {
	OrgID, OrgName, Domain string
	Verified               bool
}

// DomainList lists every organization's address, by name.
func DomainList(ctx context.Context, q Querier) ([]DomainListEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.org_id, COALESCE(o.name,''), d.domain, d.verified FROM org_domains d
		JOIN organizations o ON o.id=d.org_id ORDER BY d.domain`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainListEntry{}
	for rows.Next() {
		var e DomainListEntry
		if err := rows.Scan(&e.OrgID, &e.OrgName, &e.Domain, &e.Verified); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OrgDomainState is an organization's own address, its last check and its sign-in state.
type OrgDomainState struct {
	Domain, CheckError                    string
	Verified                              bool
	Checked, Created, HomeUsed, MainUntil int64
}

// GetOrgDomain is an organization's address (ErrNotFound for none).
func GetOrgDomain(ctx context.Context, q Querier, orgID string) (OrgDomainState, error) {
	var d OrgDomainState
	err := q.QueryRowContext(ctx, `SELECT domain, verified, checked, check_error, created, home_used, main_until FROM org_domains WHERE org_id=?`, orgID).
		Scan(&d.Domain, &d.Verified, &d.Checked, &d.CheckError, &d.Created, &d.HomeUsed, &d.MainUntil)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return d, err
}

// OtherOrgDomains lists the addresses of every other organization.
func OtherOrgDomains(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT domain FROM org_domains WHERE org_id<>?`, orgID)
}

// SetOrgDomain sets an organization's address. The same address again keeps
// its check and sign-in state; another one starts over, unverified.
func SetOrgDomain(ctx context.Context, q Querier, orgID, domain string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO org_domains(org_id,domain,verified,checked,check_error,created) VALUES(?,?,0,0,'',?)
		ON CONFLICT(org_id) DO UPDATE SET verified=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.verified ELSE 0 END,
		checked=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.checked ELSE 0 END,
		check_error=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.check_error ELSE '' END,
		home_used=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.home_used ELSE 0 END,
		main_until=CASE WHEN org_domains.domain=excluded.domain THEN org_domains.main_until ELSE 0 END,
		domain=excluded.domain`, orgID, domain, now)
	return err
}

// DeleteOrgDomain removes an organization's address (ErrNotFound for none).
func DeleteOrgDomain(ctx context.Context, q Querier, orgID string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_domains WHERE org_id=?`, orgID)
	return affected(res, err)
}

// SetOrgDomainCheck stores the result of a DNS check of this address of the
// organization.
func SetOrgDomainCheck(ctx context.Context, q Querier, orgID, domain string, verified bool, now int64, problem string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_domains SET verified=?, checked=?, check_error=? WHERE org_id=? AND domain=?`,
		boolInt(verified), now, problem, orgID, domain)
	return err
}

// PendingDomainOrgs lists the organizations whose unverified address was set
// after createdAfter and last checked before checkedBefore.
func PendingDomainOrgs(ctx context.Context, q Querier, createdAfter, checkedBefore int64) ([]string, error) {
	return strings1(ctx, q, `SELECT org_id FROM org_domains WHERE verified=0 AND created>? AND checked<?`, createdAfter, checkedBefore)
}

// MarkOrgHomeUsed records that an organization's verified address was
// used for the first time, by userID: from then on its accounts sign in
// there only. A guest of the organization, or an account that no longer
// exists, doesn't count. It reports whether this call recorded it.
func MarkOrgHomeUsed(ctx context.Context, q Querier, orgID, userID string, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_domains SET home_used=? WHERE org_id=? AND verified=1 AND home_used=0
		AND EXISTS (SELECT 1 FROM users WHERE id=? AND guest_of='')`, now, orgID, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetOrgMainUntil lets an organization's accounts sign in on the server's
// main address until the given time (0 ends it). ErrNotFound when the
// organization has no address.
func SetOrgMainUntil(ctx context.Context, q Querier, orgID string, until int64) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_domains SET main_until=? WHERE org_id=?`, until, orgID)
	return affected(res, err)
}

// ResetOrgHomeUsed forgets that an organization's address was used.
// ErrNotFound when the organization has no address.
func ResetOrgHomeUsed(ctx context.Context, q Querier, orgID string) error {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_domains SET home_used=0 WHERE org_id=?`, orgID)
	return affected(res, err)
}
