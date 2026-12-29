package store

import (
	"context"
	"database/sql"
	"errors"
)

// Deleting an organization on a schedule, from the operator console
// (internal/server/operator_org_offboard.go).

// OrgDeletionState is an organization's scheduled deletion (0 for none) and
// whether it is suspended.
func OrgDeletionState(ctx context.Context, q Querier, orgID string) (deleteAt int64, suspended bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT delete_at, suspended FROM organizations WHERE id=?`, orgID).Scan(&deleteAt, &suspended)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return deleteAt, suspended, err
}

// ScheduleOrgDeletion records when an organization will be deleted, who
// asked, and whether it was suspended before.
func ScheduleOrgDeletion(ctx context.Context, q Querier, orgID string, at, requested int64, by string, wasSuspended bool) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET delete_at=?, delete_requested=?, delete_by=?, delete_was_suspended=?, delete_error='' WHERE id=?`,
		at, requested, by, boolInt(wasSuspended), orgID)
	return err
}

// OrgDeletionSchedule is an organization's scheduled deletion (0 for none)
// and whether it was suspended before it was scheduled.
func OrgDeletionSchedule(ctx context.Context, q Querier, orgID string) (deleteAt int64, wasSuspended bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT delete_at, delete_was_suspended FROM organizations WHERE id=?`, orgID).Scan(&deleteAt, &wasSuspended)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return deleteAt, wasSuspended, err
}

// CancelOrgDeletion forgets an organization's scheduled deletion.
func CancelOrgDeletion(ctx context.Context, q Querier, orgID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET delete_at=0, delete_requested=0, delete_by='', delete_was_suspended=0, delete_error='' WHERE id=?`, orgID)
	return err
}

// SetOrgDeletionError records why a scheduled deletion could not run.
func SetOrgDeletionError(ctx context.Context, q Querier, orgID, msg string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET delete_error=? WHERE id=?`, msg, orgID)
	return err
}

// OrgsDueForDeletion lists the organizations whose deletion is due at now,
// soonest first.
func OrgsDueForDeletion(ctx context.Context, q Querier, now int64) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM organizations WHERE delete_at>0 AND delete_at<=? ORDER BY delete_at`, now)
}

// OrgOwnerEmails lists the first address of each of an organization's
// members with the given role.
func OrgOwnerEmails(ctx context.Context, q Querier, orgID string, role int) ([]string, error) {
	return strings1(ctx, q, `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND m.role=? AND a.ord=(SELECT MIN(ord) FROM addresses b WHERE b.user_id=m.user_id)`, orgID, role)
}

// OrgRealmClient is an organization's realm in our single sign-on, whether
// the infra team attached it, and Drive's client ID in it (ErrNotFound for
// no realm).
func OrgRealmClient(ctx context.Context, q Querier, orgID string) (realm string, attached bool, clientID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT realm, attached, kc_client_id FROM org_realms WHERE org_id=?`, orgID).Scan(&realm, &attached, &clientID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return realm, attached, clientID, err
}

// SchemaVersion is the newest schema change applied.
func SchemaVersion(ctx context.Context, q Querier) (int64, error) {
	var v int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v)
	return v, err
}
