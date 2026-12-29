package store

import (
	"context"
	"database/sql"
	"errors"
)

// MarkSessionByAdmin marks a session an admin opened as a member: it is
// the admin's for good, a child of their own session.
func MarkSessionByAdmin(ctx context.Context, q Querier, uid, parentUID, adminUserID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET parent_uid=?, by_admin=1, admin_user_id=? WHERE uid=?`, parentUID, adminUserID, uid)
	return err
}

// InheritSessionCreated gives a session its parent's creation time, so a
// session limit counts from the parent's sign-in.
func InheritSessionCreated(ctx context.Context, q Querier, uid, parentUID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE sessions SET created=COALESCE((SELECT created FROM sessions WHERE uid=?1), created) WHERE uid=?2`, parentUID, uid)
	return err
}

// SetSessionScopeUntil sets until when a session holds the password scope.
func SetSessionScopeUntil(ctx context.Context, q Querier, uid string, until int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE session_info SET scope_until=? WHERE uid=?`, until, uid)
	return err
}

// MemberSummary is a member found by a search.
type MemberSummary struct{ ID, Name, Email string }

// SearchOrgMembers finds an organization's members with an address or
// display name matching pattern (a LIKE pattern, '\' escaping), by email.
func SearchOrgMembers(ctx context.Context, q Querier, orgID, pattern string, limit int) ([]MemberSummary, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, COALESCE(NULLIF(u.display_name,''), u.name), a.email FROM org_members m
		JOIN users u ON u.id=m.user_id JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND (lower(a.email) COLLATE "C" ILIKE ? ESCAPE '\' OR lower(COALESCE(u.display_name,'')) COLLATE "C" ILIKE ? ESCAPE '\')
		ORDER BY a.email LIMIT ?`, orgID, pattern, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberSummary{}
	for rows.Next() {
		var m MemberSummary
		if err := rows.Scan(&m.ID, &m.Name, &m.Email); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// IsOrgMember reports whether a member belongs to the organization.
func IsOrgMember(ctx context.Context, q Querier, orgID, memberID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE id=? AND org_id=?`, memberID, orgID).Scan(&n)
	return n > 0, err
}

// OrgSettings is an organization's settings JSON.
func OrgSettings(ctx context.Context, q Querier, orgID string) (string, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT settings FROM organizations WHERE id=?`, orgID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return raw, err
}

// SetOrgSettings replaces an organization's settings JSON.
func SetOrgSettings(ctx context.Context, q Querier, orgID, raw string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET settings=? WHERE id=?`, raw, orgID)
	return err
}

// SetOrgLogo stores an organization's logo under a new ID.
func SetOrgLogo(ctx context.Context, q Querier, orgID, logoID string, img []byte) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET logo=?, logo_id=? WHERE id=?`, img, logoID, orgID)
	return err
}

// ClearOrgLogo removes an organization's logo.
func ClearOrgLogo(ctx context.Context, q Querier, orgID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET logo=NULL, logo_id=NULL WHERE id=?`, orgID)
	return err
}

// OrgLogo is the organization's logo by its ID; ErrNotFound if it has
// none or another one now.
func OrgLogo(ctx context.Context, q Querier, orgID, logoID string) ([]byte, error) {
	var img []byte
	err := q.QueryRowContext(ctx, `SELECT logo FROM organizations WHERE id=? AND logo_id=? AND logo IS NOT NULL`, orgID, logoID).Scan(&img)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return img, err
}
