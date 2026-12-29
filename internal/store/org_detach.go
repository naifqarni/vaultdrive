package store

import (
	"context"
	"database/sql"
	"errors"
)

// ReplaceAddressKey stores a migrated address key: its private key, token
// and signature.
func ReplaceAddressKey(ctx context.Context, q Querier, keyID, privateKey, token, signature string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE address_keys SET private_key=?, token=?, signature=? WHERE id=?`, privateKey, token, signature, keyID)
	return err
}

// OrgSignInDomains are the domains an organization verified or signs in
// with.
func OrgSignInDomains(ctx context.Context, q Querier, orgID string) ([]string, error) {
	return strings1(ctx, q, `SELECT domain FROM org_domains WHERE org_id=?1 AND verified<>0 UNION SELECT domain FROM sso_providers WHERE org_id=?1`, orgID)
}

// AddressOf is an address of an account, and whether anyone vouched for it.
type AddressOf struct {
	ID, Email string
	Unvouched bool
}

// DetachableAddresses are an account's addresses but the one it signs in
// with, guest addresses and addresses already detached.
func DetachableAddresses(ctx context.Context, q Querier, userID string) ([]AddressOf, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.id, a.email, a.unvouched FROM addresses a JOIN users u ON u.id=a.user_id
		WHERE a.user_id=? AND lower(a.email)<>lower(u.name) AND a.email COLLATE "C" NOT ILIKE 'guest:%' AND a.email COLLATE "C" NOT ILIKE 'left:%'`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AddressOf{}
	for rows.Next() {
		var a AddressOf
		if err := rows.Scan(&a.ID, &a.Email, &a.Unvouched); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DetachAddress renames an address to email (one nobody can use), puts
// it last and leaves it out of key transparency and email checks.
func DetachAddress(ctx context.Context, q Querier, addressID, email string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE addresses SET email=?, ord=ord+100000, unvouched=1 WHERE id=?`, email, addressID)
	return err
}

// OrgPrivateKey is an organization's key, not valid if it has none.
// ErrNotFound if there is no such organization.
func OrgPrivateKey(ctx context.Context, q Querier, orgID string) (sql.NullString, error) {
	var key sql.NullString
	err := q.QueryRowContext(ctx, `SELECT private_key FROM organizations WHERE id=?`, orgID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return key, ErrNotFound
	}
	return key, err
}

// IDToken is an address key by its ID and token.
type IDToken struct{ ID, Token string }

// UserAddressKeyTokens are the tokens of an account's address keys.
func UserAddressKeyTokens(ctx context.Context, q Querier, userID string) ([]IDToken, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.id, k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=? AND k.token IS NOT NULL`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IDToken{}
	for rows.Next() {
		var t IDToken
		if err := rows.Scan(&t.ID, &t.Token); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DropOrgKeyCopies deletes the organization's copies of an account's user
// keys and its signatures over the account's address keys.
func DropOrgKeyCopies(ctx context.Context, q Querier, userID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id=?)`,
		`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=?)`,
	} {
		if _, err := q.ExecContext(ctx, s, userID); err != nil {
			return err
		}
	}
	return nil
}
