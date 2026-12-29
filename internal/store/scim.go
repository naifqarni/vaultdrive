package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SCIM provisioning: an organization's token, and the directory its
// identity provider keeps here (scim_users), one entry per address.

// SCIMTokenEnabled reports whether an organization's provisioning token
// is on; false when it has none.
func SCIMTokenEnabled(ctx context.Context, q Querier, orgID string) (bool, error) {
	var on bool
	err := q.QueryRowContext(ctx, `SELECT enabled FROM scim_tokens WHERE org_id=?`, orgID).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

// SCIMEntryCount counts an organization's directory entries.
func SCIMEntryCount(ctx context.Context, q Querier, orgID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM scim_users WHERE org_id=?`, orgID).Scan(&n)
	return n, err
}

// HasSSOProvider reports whether an organization has an identity
// provider, on or off.
func HasSSOProvider(ctx context.Context, q Querier, orgID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sso_providers WHERE org_id=?)`, orgID).Scan(&ok)
	return ok, err
}

// PutSCIMToken sets an organization's token (its hash) and turns
// provisioning on.
func PutSCIMToken(ctx context.Context, q Querier, orgID, tokenHash string, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO scim_tokens(org_id,token_hash,enabled,created) VALUES(?,?,1,?)
		ON CONFLICT(org_id) DO UPDATE SET token_hash=excluded.token_hash, enabled=1, created=excluded.created`, orgID, tokenHash, now)
	return err
}

// DisableSCIM turns an organization's token off; the directory is kept.
func DisableSCIM(ctx context.Context, q Querier, orgID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE scim_tokens SET enabled=0 WHERE org_id=?`, orgID)
	return err
}

// SCIMOn reports whether an organization's users are provisioned by its
// provider.
func SCIMOn(ctx context.Context, q Querier, orgID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_tokens WHERE org_id=? AND enabled=1)`, orgID).Scan(&ok)
	return ok, err
}

// SCIMTokenOwner is the organization an enabled token belongs to, with the
// matching of its identity provider ("" each when it has none).
type SCIMTokenOwner struct {
	OrgID, TokenHash              string
	Domain, MatchBy, RealmDomains string
}

// SCIMTokenByHash finds the enabled token with that hash. None is
// ErrNotFound.
func SCIMTokenByHash(ctx context.Context, q Querier, tokenHash string) (SCIMTokenOwner, error) {
	var t SCIMTokenOwner
	err := q.QueryRowContext(ctx, `SELECT t.org_id, t.token_hash, COALESCE(p.domain,''), COALESCE(p.match_by,''), COALESCE(p.realm_domains,'') FROM scim_tokens t
		LEFT JOIN sso_providers p ON p.org_id=t.org_id WHERE t.token_hash=? AND t.enabled=1`, tokenHash).
		Scan(&t.OrgID, &t.TokenHash, &t.Domain, &t.MatchBy, &t.RealmDomains)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return t, err
}

// SCIMEntry is a directory entry. Enterprise is the enterprise extension
// as JSON ("" for none).
type SCIMEntry struct {
	ID, UserName, ExternalID       string
	GivenName, FamilyName, Display string
	Title, StorageTier, Enterprise string
	Active                         bool
	Created, Modified              int64
}

const scimEntryColumns = `id, user_name, external_id, given_name, family_name, display_name, title, storage_tier, enterprise, active, created, modified`

func scanSCIMEntry(row interface{ Scan(...any) error }) (SCIMEntry, error) {
	var e SCIMEntry
	err := row.Scan(&e.ID, &e.UserName, &e.ExternalID, &e.GivenName, &e.FamilyName, &e.Display, &e.Title, &e.StorageTier, &e.Enterprise,
		&e.Active, &e.Created, &e.Modified)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return e, err
}

// GetSCIMEntry reads an organization's entry. None is ErrNotFound.
func GetSCIMEntry(ctx context.Context, q Querier, orgID, id string) (SCIMEntry, error) {
	return scanSCIMEntry(q.QueryRowContext(ctx, `SELECT `+scimEntryColumns+` FROM scim_users WHERE org_id=? AND id=?`, orgID, id))
}

// SCIMEntryByUserName reads an organization's entry for an address. None
// is ErrNotFound.
func SCIMEntryByUserName(ctx context.Context, q Querier, orgID, userName string) (SCIMEntry, error) {
	return scanSCIMEntry(q.QueryRowContext(ctx, `SELECT `+scimEntryColumns+` FROM scim_users WHERE org_id=? AND user_name=?`, orgID, userName))
}

// AddSCIMEntry adds an entry. One for an address that has one already, in
// any organization, is a unique violation.
func AddSCIMEntry(ctx context.Context, q Querier, orgID string, e SCIMEntry) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO scim_users(id,org_id,user_name,external_id,given_name,family_name,display_name,title,storage_tier,enterprise,active,created,modified)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, e.ID, orgID, e.UserName, e.ExternalID, e.GivenName, e.FamilyName, e.Display,
		e.Title, e.StorageTier, e.Enterprise, boolInt(e.Active), e.Created, e.Modified)
	return err
}

// AddSCIMEntryIfMissing adds a bare entry for an address, unless one has
// it already.
func AddSCIMEntryIfMissing(ctx context.Context, q Querier, orgID string, e SCIMEntry) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO scim_users(id,org_id,user_name,display_name,active,created,modified) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(user_name) DO NOTHING`, e.ID, orgID, e.UserName, e.Display, boolInt(e.Active), e.Created, e.Modified)
	return err
}

// UpdateSCIMEntry stores everything of an entry but its address and
// creation time.
func UpdateSCIMEntry(ctx context.Context, q Querier, orgID string, e SCIMEntry) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE scim_users SET external_id=?, given_name=?, family_name=?, display_name=?, title=?, storage_tier=?, enterprise=?,
		active=?, modified=? WHERE org_id=? AND id=?`,
		e.ExternalID, e.GivenName, e.FamilyName, e.Display, e.Title, e.StorageTier, e.Enterprise, boolInt(e.Active), e.Modified, orgID, e.ID)
	return err
}

// DeleteSCIMEntry removes an organization's entry.
func DeleteSCIMEntry(ctx context.Context, q Querier, orgID, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM scim_users WHERE org_id=? AND id=?`, orgID, id)
	return err
}

// SCIMUserNameTaken reports whether an entry has the address, in any
// organization.
func SCIMUserNameTaken(ctx context.Context, q Querier, userName string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_users WHERE user_name=?)`, userName).Scan(&ok)
	return ok, err
}

// AccountUsesAddress reports whether an account signs in with the
// address, or has it, in any case. email is lower case.
func AccountUsesAddress(ctx context.Context, q Querier, email string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE LOWER(name)=?1 OR id IN (SELECT user_id FROM addresses WHERE LOWER(email)=?1))`,
		email).Scan(&ok)
	return ok, err
}

// SCIMEntryFilter picks entries by one column: "" for all, or
// "user_name" or "external_id".
type SCIMEntryFilter struct{ Column, Value string }

// SCIMEntries lists an organization's entries in the order they were
// made, one page of limit from offset, and counts every match.
func SCIMEntries(ctx context.Context, q Querier, orgID string, f SCIMEntryFilter, limit, offset int) ([]SCIMEntry, int, error) {
	where, args := `org_id=?`, []any{orgID}
	switch f.Column {
	case "":
	case "user_name", "external_id":
		where += ` AND ` + f.Column + `=?`
		args = append(args, f.Value)
	default:
		return nil, 0, fmt.Errorf("store: no SCIM filter on %q", f.Column)
	}
	var total int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM scim_users WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.QueryContext(ctx, `SELECT `+scimEntryColumns+` FROM scim_users WHERE `+where+` ORDER BY created, id LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []SCIMEntry{}
	for rows.Next() {
		e, err := scanSCIMEntry(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// SCIMCandidate is an address of an organization's member that has no
// directory entry yet.
type SCIMCandidate struct {
	Email, Name string
	Suspended   bool
}

// SCIMCandidates lists them: every address of every member, whose lower
// case no entry has.
func SCIMCandidates(ctx context.Context, q Querier, orgID string) ([]SCIMCandidate, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.email, u.display_name, u.suspended<>0 FROM org_members m
		JOIN users u ON u.id=m.user_id
		JOIN addresses a ON a.user_id=u.id
		WHERE m.org_id=? AND NOT EXISTS (SELECT 1 FROM scim_users s WHERE s.user_name=LOWER(a.email))`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SCIMCandidate{}
	for rows.Next() {
		var c SCIMCandidate
		if err := rows.Scan(&c.Email, &c.Name, &c.Suspended); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MemberByAddress finds the member of an organization with an address, in
// any case (userName is lower case): their account, and whether they own
// it. ok is false when there is none.
func MemberByAddress(ctx context.Context, q Querier, orgID, userName string) (userID string, owner, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT m.user_id, m.owner FROM org_members m JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND LOWER(a.email)=?`, orgID, userName).Scan(&userID, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, false, nil
	}
	return userID, owner, err == nil, err
}

// UserSuspension reads whether an account is suspended, and whether the
// provider did it. A missing account is a plain sql.ErrNoRows: the caller
// found it a moment ago.
func UserSuspension(ctx context.Context, q Querier, userID string) (suspended, byProvider bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT suspended<>0, scim_suspended FROM users WHERE id=?`, userID).Scan(&suspended, &byProvider)
	return suspended, byProvider, err
}

// MarkSuspendedByIdP records that the provider suspended an account.
func MarkSuspendedByIdP(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET scim_suspended=1 WHERE id=?`, userID)
	return err
}

// SetSSODisplayName names a single sign-on account as its provider does;
// nothing for an account with a password.
func SetSSODisplayName(ctx context.Context, q Querier, userID, name string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET display_name=? WHERE id=? AND sso=1`, name, userID)
	return err
}

// MemberIDOf is the account's membership of an organization. A missing one
// is a plain sql.ErrNoRows: the caller found it a moment ago.
func MemberIDOf(ctx context.Context, q Querier, orgID, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM org_members WHERE org_id=? AND user_id=?`, orgID, userID).Scan(&id)
	return id, err
}
