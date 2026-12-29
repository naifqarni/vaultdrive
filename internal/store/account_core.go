package store

import (
	"context"
	"database/sql"
	"errors"
)

// An account's basics as the core API shows them: its user row and keys,
// its addresses with their keys, its key salts and the space it uses.

// addressKeyOrder lists an address's keys primary first and, of the two
// primary keys an opted-in address has, the v6 one first. The web client's
// Drive code signs and encrypts with the first key (getPrimaryKey), and the
// server names the same key as a new share's AddressKeyID.
const addressKeyOrder = "k.is_primary DESC, k.key_version DESC"

// UserProfile is what the User object shows of a users row.
type UserProfile struct {
	Name, DisplayName string
	MaxSpace, Created int64
	SSO, SSOTemporary bool
}

// GetUserProfile reads userID's profile. An unknown user is ErrNotFound.
func GetUserProfile(ctx context.Context, q Querier, userID string) (UserProfile, error) {
	var p UserProfile
	err := q.QueryRowContext(ctx, `SELECT name, display_name, max_space, created, sso, sso_temporary FROM users WHERE id=?`, userID).
		Scan(&p.Name, &p.DisplayName, &p.MaxSpace, &p.Created, &p.SSO, &p.SSOTemporary)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

// AccountUserKey is one of an account's user keys as the User object
// shows it.
type AccountUserKey struct {
	ID, PrivateKey  string
	Primary, Active int
}

// AccountUserKeys lists userID's user keys, active then primary first.
func AccountUserKeys(ctx context.Context, q Querier, userID string) ([]AccountUserKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, private_key, is_primary, active FROM user_keys WHERE user_id=?
		ORDER BY active DESC, is_primary DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountUserKey{}
	for rows.Next() {
		var k AccountUserKey
		if err := rows.Scan(&k.ID, &k.PrivateKey, &k.Primary, &k.Active); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// KeySalt is the salt one user key is locked with: OldSalt for a key a
// password reset replaced, still locked with the old password.
type KeySalt struct{ ID, OldSalt string }

// KeySalts reads userID's key salt and each user key's, in the order of
// AccountUserKeys. An unknown user is ErrNotFound.
func KeySalts(ctx context.Context, q Querier, userID string) (string, []KeySalt, error) {
	var salt string
	err := q.QueryRowContext(ctx, `SELECT key_salt FROM users WHERE id=?`, userID).Scan(&salt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	} else if err != nil {
		return "", nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, old_key_salt FROM user_keys WHERE user_id=? ORDER BY active DESC, is_primary DESC`, userID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	out := []KeySalt{}
	for rows.Next() {
		var k KeySalt
		if err := rows.Scan(&k.ID, &k.OldSalt); err != nil {
			return "", nil, err
		}
		out = append(out, k)
	}
	return salt, out, rows.Err()
}

// UsedSpace is the number of stored bytes on a user's own volumes: an
// organization's shared drive has its own allowance and is not counted,
// whoever holds it. volume_usage is kept by triggers on blocks.
func UsedSpace(ctx context.Context, q Querier, userID string) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(u.bytes),0) FROM volume_usage u JOIN volumes v ON v.id=u.volume_id
		WHERE v.user_id=? AND v.org_id=''`, userID).Scan(&n)
	return n, err
}

// VolumeSpace is the storage used and allowed where a volume's bytes are
// counted: the volume itself for an organization's shared drive, and
// otherwise everything its owner stores. A volume that is not there is
// ErrNotFound.
func VolumeSpace(ctx context.Context, q Querier, volumeID string) (used, maxSpace int64, err error) {
	var userID, orgID string
	err = q.QueryRowContext(ctx, `SELECT user_id, org_id, max_space FROM volumes WHERE id=?`, volumeID).Scan(&userID, &orgID, &maxSpace)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNotFound
	} else if err != nil {
		return 0, 0, err
	}
	if orgID != "" {
		err = q.QueryRowContext(ctx, `SELECT COALESCE(SUM(bytes),0) FROM volume_usage WHERE volume_id=?`, volumeID).Scan(&used)
		return used, maxSpace, err
	}
	err = q.QueryRowContext(ctx, `SELECT max_space FROM users WHERE id=?`, userID).Scan(&maxSpace)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNotFound
	} else if err != nil {
		return 0, 0, err
	}
	used, err = UsedSpace(ctx, q, userID)
	return used, maxSpace, err
}

// AddressKeyRow is one of an address's keys, as the address list shows
// it.
type AddressKeyRow struct {
	ID, PrivateKey, PublicKey, Token, Signature string
	Primary                                     int64
	Active                                      bool
	Flags                                       int
}

// AccountAddress is one of an account's addresses with its settings and
// keys.
type AccountAddress struct {
	ID, Email              string
	Order                  int
	DisplayName, Signature string
	Keys                   []AddressKeyRow
}

// AccountAddresses lists userID's addresses in order, each with its keys
// primary first.
func AccountAddresses(ctx context.Context, q Querier, userID string) ([]AccountAddress, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.id, a.email, a.ord, k.id, k.private_key, k.public_key, k.token, k.signature, k.is_primary,
		COALESCE(st.display_name,''), COALESCE(st.signature,''), ik.key_id IS NULL, COALESCE(k.flags, 3)
		FROM addresses a LEFT JOIN address_keys k ON k.address_id=a.id LEFT JOIN address_settings st ON st.address_id=a.id
		LEFT JOIN inactive_address_keys ik ON ik.key_id=k.id
		WHERE a.user_id=? ORDER BY a.ord, a.id, `+addressKeyOrder, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountAddress{}
	for rows.Next() {
		var a AccountAddress
		var kid, priv, pub, token, sig sql.NullString
		var primary sql.NullInt64
		var active bool
		var flags int
		if err := rows.Scan(&a.ID, &a.Email, &a.Order, &kid, &priv, &pub, &token, &sig, &primary, &a.DisplayName, &a.Signature,
			&active, &flags); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].ID != a.ID {
			out = append(out, a)
		}
		if kid.Valid {
			last := &out[len(out)-1]
			last.Keys = append(last.Keys, AddressKeyRow{ID: kid.String, PrivateKey: priv.String, PublicKey: pub.String,
				Token: token.String, Signature: sig.String, Primary: primary.Int64, Active: active, Flags: flags})
		}
	}
	return out, rows.Err()
}

// AddressPublicKey is one of an address's public keys.
type AddressPublicKey struct {
	PublicKey string
	Active    bool
	Flags     int
}

// AddressPublicKeysOf lists an address's public keys, primary first.
func AddressPublicKeysOf(ctx context.Context, q Querier, addressID string) ([]AddressPublicKey, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.public_key, ik.key_id IS NULL, k.flags FROM address_keys k
		LEFT JOIN inactive_address_keys ik ON ik.key_id=k.id
		WHERE k.address_id=? ORDER BY `+addressKeyOrder, addressID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AddressPublicKey{}
	for rows.Next() {
		var k AddressPublicKey
		if err := rows.Scan(&k.PublicKey, &k.Active, &k.Flags); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
