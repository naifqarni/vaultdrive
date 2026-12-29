package store

import (
	"context"
	"database/sql"
	"errors"
)

// GuestHost is the organization hosting a guest account, "" for any other
// account or none.
func GuestHost(ctx context.Context, q Querier, userID string) (string, error) {
	var g string
	err := q.QueryRowContext(ctx, `SELECT guest_of FROM users WHERE id=?`, userID).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return g, err
}

// OwnsAddress reports whether a user has an address named email as a
// client names it (for a guest, without the guest: scope).
func OwnsAddress(ctx context.Context, q Querier, userID, email string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM addresses WHERE user_id=?1 AND
		(email=?2 OR email=(SELECT 'guest:'||guest_of||':'||LOWER(?2) FROM users WHERE id=?1 AND guest_of<>''))`, userID, email).Scan(&n)
	return n > 0, err
}

// AddressByExactEmail is the account and address with email, as given
// (the column ignores case); ErrNotFound if none.
func AddressByExactEmail(ctx context.Context, q Querier, email string) (userID, addressID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT user_id, id FROM addresses WHERE email=?`, email).Scan(&userID, &addressID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, addressID, err
}

// AddressByEmail is the account and address with email, whatever its
// case, and whether an admin attached it without proof; ErrNotFound if
// none.
func AddressByEmail(ctx context.Context, q Querier, email string) (userID, addressID string, unvouched bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT user_id, id, unvouched FROM addresses WHERE email=? COLLATE NOCASE`, email).Scan(&userID, &addressID, &unvouched)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, addressID, unvouched, err
}

// TenantsInvitingEmail are the tenants whose shares invited email from
// outside, the latest invitation first.
func TenantsInvitingEmail(ctx context.Context, q Querier, email string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT v.tenant_id, MAX(e.created) FROM external_invitations e
		JOIN shares sh ON sh.id=e.share_id JOIN volumes v ON v.id=sh.volume_id
		WHERE e.invitee_email=? COLLATE NOCASE GROUP BY v.tenant_id ORDER BY MAX(e.created) DESC`, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var t string
		var at int64
		if err := rows.Scan(&t, &at); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// NewGuest is a guest account to create, with its one address, login.
type NewGuest struct {
	ID, Login, DisplayName, OrgID string
	Salt, Verifier                []byte
	Created                       int64
}

// CreateGuest creates a guest account of an organization and its address.
func CreateGuest(ctx context.Context, q Querier, g NewGuest, addressID string) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created,tenant_id,guest_of) VALUES(?,?,?,?,?,'',0,?,?,?)`,
		g.ID, g.Login, g.DisplayName, g.Salt, g.Verifier, g.Created, g.OrgID, g.OrgID); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, addressID, g.ID, g.Login)
	return err
}

// SetGuestLoginUser remembers, on a browser's session before sign-in, the
// account it just signed up.
func SetGuestLoginUser(ctx context.Context, q Querier, uid, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE guest_sessions SET login_user=? WHERE uid=?`, userID, uid)
	return err
}

// GuestLoginUser is the account a browser's session before sign-in just
// signed up, "" if none.
func GuestLoginUser(ctx context.Context, q Querier, uid string) (string, error) {
	var u sql.NullString
	err := q.QueryRowContext(ctx, `SELECT login_user FROM guest_sessions WHERE uid=?`, uid).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return u.String, err
}

// Login is what a sign-in needs of an account. The Login* lookups answer
// sql.ErrNoRows itself when nothing matches: the sign-in code tells a
// missing account apart by it.
type Login struct {
	ID             string
	Salt, Verifier []byte
}

func scanLogin(row *sql.Row) (Login, error) {
	var l Login
	err := row.Scan(&l.ID, &l.Salt, &l.Verifier)
	return l, err
}

// LoginByID is the account with id.
func LoginByID(ctx context.Context, q Querier, id string) (Login, error) {
	return scanLogin(q.QueryRowContext(ctx, `SELECT id, srp_salt, srp_verifier FROM users WHERE id=?`, id))
}

// LoginByName is the account named name exactly.
func LoginByName(ctx context.Context, q Querier, name string) (Login, error) {
	return scanLogin(q.QueryRowContext(ctx, `SELECT id, srp_salt, srp_verifier FROM users WHERE name=?`, name))
}

// LoginGuestByEmail is account id when it is a guest whose address is
// email as a client names it.
func LoginGuestByEmail(ctx context.Context, q Querier, id, email string) (Login, error) {
	return scanLogin(q.QueryRowContext(ctx, `SELECT id, srp_salt, srp_verifier FROM users WHERE id=?1
		AND id IN (SELECT user_id FROM addresses WHERE email='guest:'||guest_of||':'||LOWER(?2))`, id, email))
}

// LoginByNameOrEmail finds an account by its name or by one of its
// addresses. It is two index lookups joined with UNION ALL: written as
// "name=? OR id IN (...)", Postgres reads the whole users table on every
// sign-in. A name match comes first.
func LoginByNameOrEmail(ctx context.Context, q Querier, name string) (Login, error) {
	return scanLogin(q.QueryRowContext(ctx, `SELECT id, srp_salt, srp_verifier FROM users WHERE name=?1
	UNION ALL SELECT u.id, u.srp_salt, u.srp_verifier FROM addresses a JOIN users u ON u.id=a.user_id WHERE a.email=?1
	LIMIT 1`, name))
}

// GuestsWithEmail are up to two guest accounts, of any organization, with
// the address email.
func GuestsWithEmail(ctx context.Context, q Querier, email string) ([]string, error) {
	return strings1(ctx, q, `SELECT id FROM users WHERE guest_of<>'' AND name='guest:'||guest_of||':'||LOWER(?) LIMIT 2`, email)
}

// Guest is an organization's guest account, as its admins see it.
type Guest struct {
	ID, Name              string
	Created               int64
	Shares, Pending, Keys int
}

// OrgGuests are an organization's guests, oldest first.
func OrgGuests(ctx context.Context, q Querier, orgID string) ([]Guest, error) {
	rows, err := q.QueryContext(ctx, `SELECT u.id, u.name, u.created,
		(SELECT COUNT(*) FROM members mb WHERE mb.user_id=u.id), (SELECT COUNT(*) FROM invitations i WHERE i.invitee_user_id=u.id),
		(SELECT COUNT(*) FROM user_keys k WHERE k.user_id=u.id)
		FROM users u WHERE u.guest_of=? ORDER BY u.created`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Guest{}
	for rows.Next() {
		var g Guest
		if err := rows.Scan(&g.ID, &g.Name, &g.Created, &g.Shares, &g.Pending, &g.Keys); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// IsOrgGuest reports whether account id is a guest of orgID.
func IsOrgGuest(ctx context.Context, q Querier, id, orgID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id=? AND guest_of=? AND guest_of<>''`, id, orgID).Scan(&n)
	return n > 0, err
}

// GuestInvitation reports whether invitation id of shareID is to a guest.
func GuestInvitation(ctx context.Context, q Querier, id, shareID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM invitations i JOIN users u ON u.id=i.invitee_user_id
		WHERE i.id=? AND i.share_id=? AND u.guest_of<>''`, id, shareID).Scan(&n)
	return n > 0, err
}

// GuestMember reports whether member id of shareID is a guest.
func GuestMember(ctx context.Context, q Querier, id, shareID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id
		WHERE m.id=? AND m.share_id=? AND u.guest_of<>''`, id, shareID).Scan(&n)
	return n > 0, err
}
