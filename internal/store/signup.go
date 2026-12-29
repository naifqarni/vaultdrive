package store

import "context"

// Sign-up: new accounts, their first address and their first keys
// (internal/server/account_signup.go).

// AddressTaken says whether an address with exactly this email exists.
func AddressTaken(ctx context.Context, q Querier, email string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses WHERE email=?`, email).Scan(&n)
	return n > 0, err
}

// EachPlainUserName calls fn with each account name that has no @ (one that
// gets its address name@domain at its first sign-in), until fn returns false.
func EachPlainUserName(ctx context.Context, q Querier, fn func(name string) bool) error {
	rows, err := q.QueryContext(ctx, `SELECT name FROM users WHERE name COLLATE "C" NOT ILIKE '%@%'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		if !fn(n) {
			return nil
		}
	}
	return rows.Err()
}

// SignupUser is a new account made by sign-up, before it has keys.
type SignupUser struct {
	ID, Name, DisplayName string
	Salt, Verifier        []byte
	MaxSpace, Created     int64
}

// AddSignupUser stores a new account with an empty key salt.
func AddSignupUser(ctx context.Context, q Querier, u SignupUser) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,'',?,?)`,
		u.ID, u.Name, u.DisplayName, u.Salt, u.Verifier, u.MaxSpace, u.Created)
	return err
}

// AddFirstAddress gives an account its first address.
func AddFirstAddress(ctx context.Context, q Querier, id, userID, email string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, id, userID, email)
	return err
}

// UserNameAndAddressCount is an account's name and how many addresses it has
// (sql.ErrNoRows for no such account).
func UserNameAndAddressCount(ctx context.Context, q Querier, userID string) (name string, n int, err error) {
	err = q.QueryRowContext(ctx, `SELECT name, (SELECT COUNT(*) FROM addresses WHERE user_id=?1) FROM users WHERE id=?1`, userID).Scan(&name, &n)
	return name, n, err
}

// NewAddressKey is an address key to store, already checked.
type NewAddressKey struct {
	ID, AddressID, PrivateKey, PublicKey, Token, Signature string
	Primary, Version                                       int
}

// ClearPrimaryAddressKey makes no key of this OpenPGP version the address's
// primary one.
func ClearPrimaryAddressKey(ctx context.Context, q Querier, addressID string, version int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET is_primary=0 WHERE address_id=? AND key_version=?`, addressID, version)
	return err
}

// AddressKeyVersionCount is how many keys of this OpenPGP version an address has.
func AddressKeyVersionCount(ctx context.Context, q Querier, addressID string, version int) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM address_keys WHERE address_id=? AND key_version=?`, addressID, version).Scan(&n)
	return n, err
}

// AddAddressKey stores an address key.
func AddAddressKey(ctx context.Context, q Querier, k NewAddressKey) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO address_keys(id,address_id,private_key,public_key,token,signature,is_primary,key_version) VALUES(?,?,?,?,?,?,?,?)`,
		k.ID, k.AddressID, k.PrivateKey, k.PublicKey, k.Token, k.Signature, k.Primary, k.Version)
	return err
}

// ManagedKeySetup counts an account's memberships whose keys the
// organization manages, and how many of those have the organization's copy
// in the given state.
func ManagedKeySetup(ctx context.Context, q Querier, userID string, state int) (managed, inState int, err error) {
	err = q.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN p.state=? THEN 1 ELSE 0 END),0) FROM org_members m
		LEFT JOIN org_unprivatizations p ON p.member_id=m.id WHERE m.user_id=? AND m.private=0`, state, userID).Scan(&managed, &inState)
	return managed, inState, err
}
