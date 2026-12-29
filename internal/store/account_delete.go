package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Deleting accounts and organizations (internal/server/userdelete.go).

// AccountMembership returns the organization and member ID of an account,
// or ErrNotFound when it is in none.
func AccountMembership(ctx context.Context, q Querier, userID string) (orgID, memberID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT org_id, id FROM org_members WHERE user_id=?`, userID).Scan(&orgID, &memberID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return orgID, memberID, err
}

// OtherMemberCount counts an organization's members other than one.
func OtherMemberCount(ctx context.Context, q Querier, orgID, memberID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=? AND id<>?`, orgID, memberID).Scan(&n)
	return n, err
}

// AccountMembershipCount counts the organizations an account is a member of.
func AccountMembershipCount(ctx context.Context, q Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE user_id=?`, userID).Scan(&n)
	return n, err
}

// DeleteAccountOrgKeyCopies deletes the organization's copies of an
// account's keys. They are found through the account's key rows, so they go
// before those.
func DeleteAccountOrgKeyCopies(ctx context.Context, q Querier, userID string) error {
	for _, s := range []string{
		`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id=?)`,
		`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=?)`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), s, userID); err != nil {
			return err
		}
	}
	return nil
}

// DeleteSoleMemberOrganization deletes an organization whose only member is
// memberID, with that membership and the organization's sign-in setup. The
// account's own rows are the caller's.
func DeleteSoleMemberOrganization(ctx context.Context, q Querier, orgID, memberID string) error {
	for _, s := range []struct{ sql, arg string }{
		{`DELETE FROM org_role_assignments WHERE member_id=?`, memberID},
		{`DELETE FROM org_invited_members WHERE member_id=?`, memberID},
		{`DELETE FROM org_unprivatizations WHERE member_id=?`, memberID},
		{`DELETE FROM org_join_tokens WHERE member_id=?`, memberID},
		{`DELETE FROM sso_logins WHERE org_id=?`, orgID},
		{`DELETE FROM sso_providers WHERE org_id=?`, orgID},
		{`DELETE FROM sso_subjects WHERE org_id=?`, orgID},
		{`DELETE FROM org_realms WHERE org_id=?`, orgID},
		{`DELETE FROM scim_users WHERE org_id=?`, orgID},
		{`DELETE FROM scim_tokens WHERE org_id=?`, orgID},
		{`DELETE FROM org_members WHERE org_id=?`, orgID},
		{`DELETE FROM organizations WHERE id=?`, orgID},
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), s.sql, s.arg); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUserRow deletes an account's users row.
func DeleteUserRow(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM users WHERE id=?`, userID)
	return err
}

// DeleteOrganizationRows deletes an organization, its memberships and
// invitations, its copies of its members' keys and its sign-in setup. Its
// members' accounts are the caller's.
func DeleteOrganizationRows(ctx context.Context, q Querier, orgID string) error {
	const members = `(SELECT id FROM org_members WHERE org_id=?)`
	const memberUsers = `(SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL)`
	for _, s := range []string{
		`DELETE FROM org_role_assignments WHERE member_id IN ` + members,
		`DELETE FROM org_invited_members WHERE member_id IN ` + members,
		`DELETE FROM org_unprivatizations WHERE member_id IN ` + members,
		`DELETE FROM org_join_tokens WHERE member_id IN ` + members,
		`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id IN ` + memberUsers + `)`,
		`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id IN ` + memberUsers + `)`,
		`DELETE FROM sso_logins WHERE org_id=?`,
		`DELETE FROM sso_providers WHERE org_id=?`,
		`DELETE FROM sso_subjects WHERE org_id=?`,
		`DELETE FROM org_realms WHERE org_id=?`,
		`DELETE FROM scim_users WHERE org_id=?`,
		`DELETE FROM scim_tokens WHERE org_id=?`,
		`DELETE FROM org_domains WHERE org_id=?`,
		`DELETE FROM org_members WHERE org_id=?`,
		`DELETE FROM organizations WHERE id=?`,
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), s, orgID); err != nil {
			return err
		}
	}
	return nil
}

// UserNamesLike lists, by name, the accounts whose name matches a LIKE
// pattern (with \ as its escape, ignoring case) and that were created at or
// before cutoff.
func UserNamesLike(ctx context.Context, q Querier, pattern string, cutoff int64) ([]string, error) {
	return strings1(ctx, q, `SELECT name FROM users WHERE name COLLATE "C" ILIKE ? ESCAPE '\' AND created<=? ORDER BY name`, pattern, cutoff)
}

// OwnedIDs lists the IDs a query returns with id bound to every
// placeholder. The query comes from the caller's fixed list, never from
// input.
func OwnedIDs(ctx context.Context, q Querier, query, id string) ([]string, error) {
	args := make([]any, strings.Count(query, "?"))
	for i := range args {
		args[i] = id
	}
	return strings1(ctx, q, query, args...)
}

// DeleteWhereIn deletes the rows of table whose column holds one of ids, in
// batches of 500. table and column come from the caller's fixed list, never
// from input.
func DeleteWhereIn(ctx context.Context, q Querier, table, column string, ids []any) error {
	for len(ids) > 0 {
		n := min(len(ids), 500)
		s := fmt.Sprintf(`DELETE FROM %s WHERE %s IN (?%s)`, table, column, strings.Repeat(",?", n-1))
		if _, err := q.ExecContext(ctxWrite(ctx), s, ids[:n]...); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}
