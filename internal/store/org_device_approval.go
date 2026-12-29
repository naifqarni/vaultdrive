package store

import (
	"context"
	"database/sql"
	"errors"
)

// AdminDeviceApproval reports whether administrators of orgID may let
// members' new devices in; found is false when there is no such
// organization.
func AdminDeviceApproval(ctx context.Context, q Querier, orgID string) (on, found bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT admin_device_approval FROM organizations WHERE id=?`, orgID).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return on, err == nil, err
}

// SetAdminDeviceApproval turns administrators' approval of new devices on
// or off for orgID.
func SetAdminDeviceApproval(ctx context.Context, q Querier, orgID string, on bool) error {
	v := 0
	if on {
		v = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET admin_device_approval=? WHERE id=?`, v, orgID)
	return err
}

// ReturnDeviceRequests moves the organization's members' device requests
// in state from to state to (back to the member, when administrators may
// no longer approve).
func ReturnDeviceRequests(ctx context.Context, q Querier, orgID string, from, to int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE auth_devices SET state=? WHERE state=? AND user_id IN (SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL)`,
		to, from, orgID)
	return err
}
