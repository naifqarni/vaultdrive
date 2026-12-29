package store

import (
	"context"
	"database/sql"
	"errors"
)

// Organizations' crypto profiles (internal/server/crypto_profile.go).

// OrgCryptoProfile is an organization's own choice of profile ("" to
// follow the server), or ErrNotFound.
func OrgCryptoProfile(ctx context.Context, q Querier, orgID string) (string, error) {
	var p string
	err := q.QueryRowContext(ctx, `SELECT crypto_profile FROM organizations WHERE id=?`, orgID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

// SetOrgCryptoProfile stores an organization's choice ("" to follow the
// server).
func SetOrgCryptoProfile(ctx context.Context, q Querier, orgID, profile string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE organizations SET crypto_profile=? WHERE id=?`, profile, orgID)
	return err
}

// PublicLinkVolumeOwner returns the organization of the volume a public
// link is in ("" for a personal one) and the volume's owner, or
// ErrNotFound.
func PublicLinkVolumeOwner(ctx context.Context, q Querier, urlID string) (orgID, owner string, err error) {
	err = q.QueryRowContext(ctx, `SELECT v.org_id, v.user_id FROM share_urls u JOIN shares s ON s.id=u.share_id
		JOIN volumes v ON v.id=s.volume_id WHERE u.id=?`, urlID).Scan(&orgID, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return orgID, owner, err
}

// VolumeOrgOwner returns a volume's organization ("" for a personal one)
// and owner, or ErrNotFound.
func VolumeOrgOwner(ctx context.Context, q Querier, volumeID string) (orgID, owner string, err error) {
	err = q.QueryRowContext(ctx, `SELECT org_id, user_id FROM volumes WHERE id=?`, volumeID).Scan(&orgID, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return orgID, owner, err
}
