package store

import (
	"context"
	"database/sql"
	"errors"
)

// The people of an organization that signs in through a realm we made for
// it, as its administrators add and change them in Drive.

// LatestSSOSubject is the subject a provider last signed the account in
// with for the organization. None is ErrNotFound.
func LatestSSOSubject(ctx context.Context, q Querier, orgID, userID string) (string, error) {
	var subject string
	err := q.QueryRowContext(ctx, `SELECT subject FROM sso_subjects WHERE org_id=? AND user_id=? ORDER BY seen DESC LIMIT 1`, orgID, userID).Scan(&subject)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return subject, err
}

// LoginOrAddressTaken reports whether an account signs in with the name,
// or has it as an address.
func LoginOrAddressTaken(ctx context.Context, q Querier, email string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE name=?1) OR EXISTS (SELECT 1 FROM addresses WHERE email=?1)`, email).Scan(&ok)
	return ok, err
}

// SetMemberLimits sets a member's VPN, AI and Lumo limits.
func SetMemberLimits(ctx context.Context, q Querier, memberID string, vpn, ai, lumo int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET max_vpn=?, max_ai=?, max_lumo=? WHERE id=?`, vpn, ai, lumo, memberID)
	return err
}

// LiftIdPSuspension lifts an account's suspension, if the provider caused
// it.
func LiftIdPSuspension(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET suspended=0, scim_suspended=0 WHERE id=? AND scim_suspended=1`, userID)
	return err
}

// DisplayNameAndSSO reads an account's display name and whether it signs
// in through a provider. A missing account is a plain sql.ErrNoRows: the
// caller found it a moment ago.
func DisplayNameAndSSO(ctx context.Context, q Querier, userID string) (name string, sso bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT COALESCE(display_name,''), sso FROM users WHERE id=?`, userID).Scan(&name, &sso)
	return name, sso, err
}
