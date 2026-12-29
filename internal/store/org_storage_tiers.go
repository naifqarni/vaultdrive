package store

import (
	"context"
	"database/sql"
	"errors"
)

// Storage tiers: named storage sizes an organization's sign-in service puts
// members on. The server decides who is on which (org_storage_tiers.go).

// StorageTier is a tier of an organization.
type StorageTier struct {
	Key, Name string
	MaxSpace  int64
	IsDefault bool
}

// GetStorageTier returns an organization's tier by key, or ErrNotFound.
func GetStorageTier(ctx context.Context, q Querier, orgID, key string) (StorageTier, error) {
	t := StorageTier{Key: key}
	err := q.QueryRowContext(ctx, `SELECT name, max_space, is_default FROM storage_tiers WHERE org_id=? AND name_key=?`, orgID, key).
		Scan(&t.Name, &t.MaxSpace, &t.IsDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// StorageTiers lists an organization's tiers, smallest first.
func StorageTiers(ctx context.Context, q Querier, orgID string) ([]StorageTier, error) {
	rows, err := q.QueryContext(ctx, `SELECT name_key, name, max_space, is_default FROM storage_tiers WHERE org_id=? ORDER BY max_space, name_key`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []StorageTier{}
	for rows.Next() {
		var t StorageTier
		if err := rows.Scan(&t.Key, &t.Name, &t.MaxSpace, &t.IsDefault); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// DefaultStorageTier is the key of an organization's default tier, "" when
// it has none.
func DefaultStorageTier(ctx context.Context, q Querier, orgID string) (string, error) {
	var key string
	err := q.QueryRowContext(ctx, `SELECT name_key FROM storage_tiers WHERE org_id=? AND is_default=1`, orgID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, err
}

// UserEmailsInOrder lists a user's addresses in their order.
func UserEmailsInOrder(ctx context.Context, q Querier, userID string) ([]string, error) {
	return strings1(ctx, q, `SELECT email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
}

// ProvisionedTier is the tier the sign-in service's entry for an address
// names, "" when there is no entry or it names none. userName is the
// address in lower case.
func ProvisionedTier(ctx context.Context, q Querier, orgID, userName string) (string, error) {
	var tier string
	err := q.QueryRowContext(ctx, `SELECT storage_tier FROM scim_users WHERE org_id=? AND user_name=?`, orgID, userName).Scan(&tier)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return tier, err
}

// MemberTierState is what decides a member's tier.
type MemberTierState struct {
	UserID          sql.NullString // empty for an invitation
	Tier, RealmTier string
	SSO, Owner      bool
}

// GetMemberTierState returns a member of an organization's tier state.
func GetMemberTierState(ctx context.Context, q Querier, orgID, memberID string) (*MemberTierState, error) {
	m := &MemberTierState{}
	err := q.QueryRowContext(ctx, `SELECT m.user_id, m.storage_tier, m.realm_storage_tier, COALESCE(u.sso,0), m.owner FROM org_members m
		LEFT JOIN users u ON u.id=m.user_id WHERE m.id=? AND m.org_id=?`, memberID, orgID).Scan(&m.UserID, &m.Tier, &m.RealmTier, &m.SSO, &m.Owner)
	return m, err
}

// SetMemberTier records the tier a member is on; "" for none.
func SetMemberTier(ctx context.Context, q Querier, memberID, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET storage_tier=? WHERE id=?`, key, memberID)
	return err
}

// MemberTier is the tier a member is on, "" for none.
func MemberTier(ctx context.Context, q Querier, memberID string) (string, error) {
	var tier string
	err := q.QueryRowContext(ctx, `SELECT storage_tier FROM org_members WHERE id=?`, memberID).Scan(&tier)
	return tier, err
}

// UserMaxSpace is a user's storage.
func UserMaxSpace(ctx context.Context, q Querier, userID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT max_space FROM users WHERE id=?`, userID).Scan(&n)
	return n, err
}

// SetUserMaxSpace changes a user's storage.
func SetUserMaxSpace(ctx context.Context, q Querier, userID string, maxSpace int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET max_space=? WHERE id=?`, maxSpace, userID)
	return err
}

// OrgAccountMembers lists the members of an organization that have an
// account (not invitations).
func OrgAccountMembers(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM org_members WHERE org_id=? AND user_id IS NOT NULL ORDER BY id`, orgID)
}

// TierMemberCounts counts an organization's members on each tier.
func TierMemberCounts(ctx context.Context, q Querier, orgID string) (map[string]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT storage_tier, COUNT(*) FROM org_members WHERE org_id=? AND storage_tier<>'' GROUP BY storage_tier`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		counts[k] = n
	}
	return counts, rows.Err()
}

// AddStorageTier adds a tier; a default one takes the default from the
// others.
func AddStorageTier(ctx context.Context, q Querier, orgID string, t StorageTier, now int64) error {
	w := ctxWrite(ctx)
	if t.IsDefault {
		if _, err := q.ExecContext(w, `UPDATE storage_tiers SET is_default=0 WHERE org_id=?`, orgID); err != nil {
			return err
		}
	}
	isDefault := 0
	if t.IsDefault {
		isDefault = 1
	}
	_, err := q.ExecContext(w, `INSERT INTO storage_tiers(org_id,name_key,name,max_space,is_default,created,modified) VALUES(?,?,?,?,?,?,?)`,
		orgID, t.Key, t.Name, t.MaxSpace, isDefault, now, now)
	return err
}

// ResizeStorageTier changes a tier's size.
func ResizeStorageTier(ctx context.Context, q Querier, orgID, key string, maxSpace, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE storage_tiers SET max_space=?, modified=? WHERE org_id=? AND name_key=?`, maxSpace, now, orgID, key)
	return err
}

// SetDefaultStorageTier makes a tier the default (and no other), or no
// longer the default.
func SetDefaultStorageTier(ctx context.Context, q Querier, orgID, key string, isDefault bool) error {
	v := 0
	if isDefault {
		v = 1
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE storage_tiers SET is_default=CASE WHEN name_key=? THEN ? ELSE 0 END WHERE org_id=?`, key, v, orgID)
	return err
}

// MembersOnTier counts the members a tier is set on, by hand or by realm.
func MembersOnTier(ctx context.Context, q Querier, orgID, key string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=?1 AND (storage_tier=?2 OR realm_storage_tier=?2)`, orgID, key).Scan(&n)
	return n, err
}

// ProvisionedTierNames lists the tier names the sign-in service's entries
// use, as it spelled them.
func ProvisionedTierNames(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT DISTINCT storage_tier FROM scim_users WHERE org_id=? AND storage_tier<>''`, orgID)
}

// DeleteStorageTier deletes a tier.
func DeleteStorageTier(ctx context.Context, q Querier, orgID, key string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM storage_tiers WHERE org_id=? AND name_key=?`, orgID, key)
	return err
}
