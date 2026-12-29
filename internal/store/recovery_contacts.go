package store

import (
	"context"
	"database/sql"
	"errors"
)

// DelegatedAccess is one row of delegated_accesses: a recovery contact.
type DelegatedAccess struct {
	ID, Source, SourceAddress, SignatureKey string
	Target, TargetAddress, TargetEmail      string
	SKLRevision                             int64
	Types, State                            int
	UserKeyToken, UserKeys                  string
	RecoveryToken                           sql.NullString
	RecoverableTime                         sql.NullInt64
	Created                                 int64
}

const accessColumns = `id, source_user_id, source_address_id, signature_key_id, target_user_id, target_address_id, target_email,
	skl_revision, types, state, user_key_token, user_keys, recovery_token, recoverable_time, created`

func scanAccess(row interface{ Scan(...any) error }) (*DelegatedAccess, error) {
	a := &DelegatedAccess{}
	err := row.Scan(&a.ID, &a.Source, &a.SourceAddress, &a.SignatureKey, &a.Target, &a.TargetAddress, &a.TargetEmail,
		&a.SKLRevision, &a.Types, &a.State, &a.UserKeyToken, &a.UserKeys, &a.RecoveryToken, &a.RecoverableTime, &a.Created)
	return a, err
}

// AccessSide is which side of an access an account is on.
type AccessSide bool

const (
	AccessOwner   AccessSide = false // the account the contact helps
	AccessContact AccessSide = true  // the recovery contact
)

func (s AccessSide) column() string {
	if s == AccessContact {
		return "target_user_id"
	}
	return "source_user_id"
}

// GetAccess is an access the account is on the given side of (ErrNotFound
// otherwise).
func GetAccess(ctx context.Context, q Querier, id, userID string, side AccessSide) (*DelegatedAccess, error) {
	a, err := scanAccess(q.QueryRowContext(ctx, `SELECT `+accessColumns+` FROM delegated_accesses WHERE id=? AND `+side.column()+`=?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// Accesses are the accesses an account is on the given side of, oldest
// first.
func Accesses(ctx context.Context, q Querier, userID string, side AccessSide) ([]*DelegatedAccess, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+accessColumns+` FROM delegated_accesses WHERE `+side.column()+`=? ORDER BY created, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*DelegatedAccess{}
	for rows.Next() {
		a, err := scanAccess(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddressEmailOf is an address's email ("" for no such address).
func AddressEmailOf(ctx context.Context, q Querier, addressID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM addresses WHERE id=?`, addressID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return email, err
}

// AddAccess adds a recovery contact, unless the owner has limit already
// (false, "max") or has this contact already (false, "exists"). Run it in
// a transaction: it takes the owner's lock.
func AddAccess(ctx context.Context, q *sql.Tx, a *DelegatedAccess, limit int) (ok bool, why string, err error) {
	ctx = ctxWrite(ctx)
	if err := LockContext(ctx, q, "recovery-contacts:"+a.Source); err != nil {
		return false, "", err
	}
	// Transactions are READ COMMITTED: counted after the lock, this sees
	// what another request that held it committed.
	var n, same int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE target_user_id=?) FROM delegated_accesses WHERE source_user_id=?`,
		a.Target, a.Source).Scan(&n, &same); err != nil {
		return false, "", err
	}
	if n >= limit {
		return false, "max", nil
	}
	if same > 0 {
		return false, "exists", nil
	}
	_, err = q.ExecContext(ctx, `INSERT INTO delegated_accesses(id, source_user_id, source_address_id, signature_key_id, skl_revision,
		target_user_id, target_address_id, target_email, types, state, user_key_token, user_keys, created, updated)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, a.ID, a.Source, a.SourceAddress, a.SignatureKey, a.SKLRevision,
		a.Target, a.TargetAddress, a.TargetEmail, a.Types, a.State, a.UserKeyToken, a.UserKeys, a.Created, a.Created)
	return err == nil, "", err
}

// RenewAccess replaces an access's copies and token, enabling it and
// ending any request for help, if it is still the owner's and in state
// from. It reports whether it was.
func RenewAccess(ctx context.Context, q Querier, a *DelegatedAccess, from, enabled int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE delegated_accesses SET source_address_id=?, signature_key_id=?, skl_revision=?, target_address_id=?,
		target_email=?, state=?, user_key_token=?, user_keys=?, recovery_token=NULL, recoverable_time=NULL, updated=?
		WHERE id=? AND source_user_id=? AND state=?`, a.SourceAddress, a.SignatureKey, a.SKLRevision, a.TargetAddress,
		a.TargetEmail, enabled, a.UserKeyToken, a.UserKeys, now, a.ID, a.Source, from)
	return oneRow(res, err)
}

// DeleteAccess removes an access the account is the owner or the contact
// of. It reports whether it did.
func DeleteAccess(ctx context.Context, q Querier, id, userID string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM delegated_accesses WHERE id=? AND (source_user_id=? OR target_user_id=?)`, id, userID, userID)
	return oneRow(res, err)
}

// ResetAccess moves an access the account is on either side of from state
// from to enabled, ending any request for help. It reports whether it
// moved.
func ResetAccess(ctx context.Context, q Querier, id, userID string, from, enabled int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE delegated_accesses SET state=?, recovery_token=NULL, recoverable_time=NULL, updated=?
		WHERE id=? AND state=? AND (source_user_id=? OR target_user_id=?)`, enabled, now, id, from, userID, userID)
	return oneRow(res, err)
}

// AskAccess is the owner's request for help: it moves one of the owner's
// accesses from state from to recoverable, without a token yet. It reports
// whether it moved.
func AskAccess(ctx context.Context, q Querier, id, owner string, from, recoverable int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE delegated_accesses SET state=?, recovery_token=NULL, recoverable_time=?, updated=?
		WHERE id=? AND state=? AND source_user_id=?`, recoverable, now, now, id, from, owner)
	return oneRow(res, err)
}

// SetRecoveryToken stores the contact's answer to a request for help, once.
// It reports whether it did.
func SetRecoveryToken(ctx context.Context, q Querier, id, contact, token string, recoverable int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE delegated_accesses SET recovery_token=?, updated=?
		WHERE id=? AND target_user_id=? AND state=? AND recovery_token IS NULL`, token, now, id, contact, recoverable)
	return oneRow(res, err)
}

// OnAccess reports whether an account is on the given side of an access.
func OnAccess(ctx context.Context, q Querier, id, userID string, side AccessSide) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM delegated_accesses WHERE id=? AND `+side.column()+`=?`, id, userID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// oneRow reports whether a statement changed exactly one row.
func oneRow(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ForceAccessState sets an access's state, ending any request for help on
// it, whatever state it was in.
func ForceAccessState(ctx context.Context, q Querier, id string, state int, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE delegated_accesses SET state=?, recovery_token=NULL, recoverable_time=NULL, updated=?
		WHERE id=?`, state, now, id)
	return err
}

// AddressEmailByID is an address's email (ErrNotFound for no such address).
func AddressEmailByID(ctx context.Context, q Querier, addressID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM addresses WHERE id=?`, addressID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return email, err
}

// ContactStanding is what decides whether an account can be a recovery
// contact.
type ContactStanding struct {
	Suspended, SCIMSuspended int
	Name, ClosedOrg, GuestOf string
	UnfitMemberships         int // disabled, or with keys the organization manages
}

// GetContactStanding reads an account's ContactStanding (ErrNotFound for
// no such account).
func GetContactStanding(ctx context.Context, q Querier, userID string) (ContactStanding, error) {
	var c ContactStanding
	err := q.QueryRowContext(ctx, `SELECT suspended, scim_suspended, name, closed_org, guest_of,
		(SELECT COUNT(*) FROM org_members WHERE user_id=?1 AND (state=0 OR private=0)) FROM users WHERE id=?1`, userID).
		Scan(&c.Suspended, &c.SCIMSuspended, &c.Name, &c.ClosedOrg, &c.GuestOf, &c.UnfitMemberships)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

// MembershipOrg is the organization an account is a member of (ErrNotFound
// for none).
func MembershipOrg(ctx context.Context, q Querier, userID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT org_id FROM org_members WHERE user_id=?`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// EnabledMemberOf reports whether an account is an enabled member of an
// organization.
func EnabledMemberOf(ctx context.Context, q Querier, userID, orgID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE user_id=? AND org_id=? AND state=1`, userID, orgID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// ActivePrimaryAddressKeyOf is the active primary key of one of an
// account's addresses (ErrNotFound when there is none).
func ActivePrimaryAddressKeyOf(ctx context.Context, q Querier, userID, addressID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE a.id=? AND a.user_id=? AND k.is_primary=1 AND k.id NOT IN (SELECT key_id FROM inactive_address_keys)
		ORDER BY k.id LIMIT 1`, addressID, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

// ActiveUserKeyOf is one of an account's active user keys (ErrNotFound
// when it isn't one).
func ActiveUserKeyOf(ctx context.Context, q Querier, userID, keyID string) (string, error) {
	var k string
	err := q.QueryRowContext(ctx, `SELECT private_key FROM user_keys WHERE id=? AND user_id=? AND active=1`, keyID, userID).Scan(&k)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return k, err
}

// InactiveUserKeyOf reports whether a key is one of an account's inactive
// user keys.
func InactiveUserKeyOf(ctx context.Context, q Querier, userID, keyID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_keys WHERE id=? AND user_id=? AND active=0`, keyID, userID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// ActiveAddressPublicKeys are the public keys of an address's active keys.
func ActiveAddressPublicKeys(ctx context.Context, q Querier, addressID string) ([]string, error) {
	return strings1(ctx, q, `SELECT public_key FROM address_keys WHERE address_id=? AND id NOT IN (SELECT key_id FROM inactive_address_keys)`, addressID)
}
