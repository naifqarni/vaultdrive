package store

import (
	"context"
	"database/sql"
	"errors"
)

// Watermark policies of organizations and shares
// (internal/server/watermark.go). Scopes and modes are the server's.

// WatermarkPolicy returns a stored policy's mode and data (JSON), or
// ErrNotFound when the scope has none.
func WatermarkPolicy(ctx context.Context, q Querier, scope, scopeID string) (mode, data string, err error) {
	err = q.QueryRowContext(ctx, `SELECT mode, data FROM watermark_policies WHERE scope=? AND scope_id=?`, scope, scopeID).Scan(&mode, &data)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return mode, data, err
}

// DeleteWatermarkPolicy deletes a scope's policy.
func DeleteWatermarkPolicy(ctx context.Context, q Querier, scope, scopeID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM watermark_policies WHERE scope=? AND scope_id=?`, scope, scopeID)
	return err
}

// SetWatermarkPolicy stores or replaces a scope's policy.
func SetWatermarkPolicy(ctx context.Context, q Querier, scope, scopeID, mode, data string, now int64, by string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO watermark_policies(scope,scope_id,mode,data,updated,updated_by) VALUES(?,?,?,?,?,?)
		ON CONFLICT(scope,scope_id) DO UPDATE SET mode=excluded.mode, data=excluded.data, updated=excluded.updated, updated_by=excluded.updated_by`,
		scope, scopeID, mode, data, now, by)
	return err
}

// VolumeTenantOwner returns the tenant whose data a volume holds (a shared
// drive's organization, else its owner's tenant) and the person whose drive
// it is ("" for a shared drive), or ErrNotFound.
func VolumeTenantOwner(ctx context.Context, q Querier, volumeID string) (tenant, owner string, err error) {
	err = q.QueryRowContext(ctx, `SELECT CASE WHEN v.org_id<>'' THEN v.org_id ELSE u.tenant_id END, CASE WHEN v.org_id<>'' THEN '' ELSE v.user_id END
		FROM volumes v JOIN users u ON u.id=v.user_id WHERE v.id=?`, volumeID).Scan(&tenant, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return tenant, owner, err
}

// ShareWatermarkOnLink returns the first share (by creation) of a link that
// has a policy of its own, with the policy's mode and data, or ErrNotFound.
func ShareWatermarkOnLink(ctx context.Context, q Querier, volumeID, linkID string) (shareID, mode, data string, err error) {
	err = q.QueryRowContext(ctx, `SELECT w.scope_id, w.mode, w.data FROM shares s JOIN watermark_policies w ON w.scope='share' AND w.scope_id=s.id
		WHERE s.volume_id=? AND s.link_id=? ORDER BY s.created, s.id LIMIT 1`, volumeID, linkID).Scan(&shareID, &mode, &data)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return shareID, mode, data, err
}

// Viewer names a person for a watermark: their account name, display name
// and first address ("" for none), or ErrNotFound.
func Viewer(ctx context.Context, q Querier, userID string) (name, display, email string, err error) {
	err = q.QueryRowContext(ctx, `SELECT u.name, u.display_name, COALESCE((SELECT a.email FROM addresses a WHERE a.user_id=u.id ORDER BY a.ord LIMIT 1),'')
		FROM users u WHERE u.id=?`, userID).Scan(&name, &display, &email)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, display, email, err
}

// RecentAccessEvents counts the audit events of a tenant since since with
// the same actor, action, target and address.
func RecentAccessEvents(ctx context.Context, q Querier, tenant string, since int64, user, action, target, ip string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE tenant_id=? AND time>=? AND actor_user=? AND action=?
		AND target=? AND client_ip=?`, tenant, since, user, action, target, ip).Scan(&n)
	return n, err
}

// SettingsShareOfLink returns the share whose watermark settings a link
// has: its first standard share, or the root share of a shared drive's
// volume; ErrNotFound when there is none.
func SettingsShareOfLink(ctx context.Context, q Querier, volumeID, linkID string, standard int) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id
		WHERE s.volume_id=? AND s.link_id=? AND (s.type=? OR (s.type=1 AND v.org_id<>'')) ORDER BY s.created, s.id LIMIT 1`,
		volumeID, linkID, standard).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// DeleteShareWatermarks deletes the policies of a link's shares other than
// a volume's root share.
func DeleteShareWatermarks(ctx context.Context, q Querier, volumeID, linkID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM watermark_policies WHERE scope='share' AND scope_id IN (SELECT id FROM shares WHERE volume_id=? AND link_id=? AND type<>1)`, volumeID, linkID)
	return err
}
