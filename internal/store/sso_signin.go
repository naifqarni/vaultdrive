package store

import (
	"context"
	"database/sql"
	"errors"
)

// Company sign-in through an organization's OpenID Connect provider: the
// providers, and the sign-ins in progress (sso_logins), from the challenge
// to the response token.

const ssoProviderColumns = `org_id, domain, issuer, client_id, client_secret, enabled, required, org_set, match_by, realm_domains`

func scanSSOProvider(row interface{ Scan(...any) error }) (SSOProvider, error) {
	var p SSOProvider
	err := row.Scan(&p.OrgID, &p.Domain, &p.Issuer, &p.ClientID, &p.SealedSecret, &p.Enabled, &p.Required, &p.OrgSet, &p.MatchBy, &p.RealmDomains)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

// SSOProviderOf reads an organization's identity provider; with
// enabledOnly, only one that is turned on. None is ErrNotFound.
func SSOProviderOf(ctx context.Context, q Querier, orgID string, enabledOnly bool) (SSOProvider, error) {
	query := `SELECT ` + ssoProviderColumns + ` FROM sso_providers WHERE org_id=?`
	if enabledOnly {
		query += ` AND enabled=1`
	}
	return scanSSOProvider(q.QueryRowContext(ctx, query, orgID))
}

// SSOProviderByDomain reads the enabled provider matched by an email
// domain (lower case). None is ErrNotFound.
func SSOProviderByDomain(ctx context.Context, q Querier, domain string) (SSOProvider, error) {
	return scanSSOProvider(q.QueryRowContext(ctx, `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE domain=? AND enabled=1 AND match_by='domain'`, domain))
}

// RequiredSSOProviderOfMember reads the enabled provider that requires
// single sign-on of an organization the account is an active member, but
// not the owner, of. None is ErrNotFound.
func RequiredSSOProviderOfMember(ctx context.Context, q Querier, userID string) (SSOProvider, error) {
	return scanSSOProvider(q.QueryRowContext(ctx, `SELECT `+ssoProviderColumns+` FROM sso_providers
		WHERE enabled=1 AND required=1 AND org_id IN (SELECT org_id FROM org_members WHERE user_id=? AND state=1 AND owner=0)`, userID))
}

// SSOProvidersByIssuer lists the providers with an issuer, with or without
// a trailing slash.
func SSOProvidersByIssuer(ctx context.Context, q Querier, issuer string) ([]SSOProvider, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+ssoProviderColumns+` FROM sso_providers WHERE issuer=? OR issuer=?`, issuer, issuer+"/")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SSOProvider{}
	for rows.Next() {
		p, err := scanSSOProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OrgSSOState reports whether an organization has an enabled provider,
// and whether it requires single sign-on.
func OrgSSOState(ctx context.Context, q Querier, orgID string) (has, required bool, err error) {
	var n, req int
	err = q.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(required),0) FROM sso_providers WHERE org_id=? AND enabled=1`, orgID).Scan(&n, &req)
	return n > 0, n > 0 && req != 0, err
}

// RealmListsDomain reports whether a provider of another organization,
// matched by realm, lists the email domain. domain is a checked domain
// name: it holds no LIKE wildcard.
func RealmListsDomain(ctx context.Context, q Querier, orgID, domain string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sso_providers WHERE org_id<>? AND match_by='realm' AND (' ' || realm_domains || ' ') COLLATE "C" ILIKE ?)`,
		orgID, "% "+domain+" %").Scan(&ok)
	return ok, err
}

// ActiveNonOwnerMember reports whether the account is an active member of
// the organization other than its owner.
func ActiveNonOwnerMember(ctx context.Context, q Querier, orgID, userID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM org_members WHERE org_id=? AND user_id=? AND state=1 AND owner=0)`, orgID, userID).Scan(&ok)
	return ok, err
}

// NonOwnerMember reports whether userID is a member of orgID other than its
// owner, in any state (enabled, disabled or invited).
func NonOwnerMember(ctx context.Context, q Querier, orgID, userID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM org_members WHERE org_id=? AND user_id=? AND owner=0)`, orgID, userID).Scan(&ok)
	return ok, err
}

// AccountByNameOrAddress finds the account named email, or else one with
// that address, and whether it signs in through a provider. None is
// ErrNotFound.
func AccountByNameOrAddress(ctx context.Context, q Querier, email string) (userID string, sso bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT id, sso FROM users WHERE name=?1
		UNION ALL SELECT u.id, u.sso FROM addresses a JOIN users u ON u.id=a.user_id WHERE a.email=?1 LIMIT 1`, email).Scan(&userID, &sso)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return userID, sso, err
}

// AddSSOLogin records a challenge: a sign-in through orgID's provider,
// for email ("" when the provider names the person), that expires.
// guest is the session that asked, or a marker for the flow.
func AddSSOLogin(ctx context.Context, q Querier, challengeHash, orgID, email, guest string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO sso_logins(challenge_hash,org_id,email,guest_uid,expires) VALUES(?,?,?,?,?)`,
		challengeHash, orgID, email, guest, expires)
	return err
}

// SSOChallenge is a sign-in found by its challenge.
type SSOChallenge struct {
	OrgID, Email string
	Expires      int64
	Started      bool // sent to the provider already
}

// GetSSOChallenge reads a sign-in by its challenge; none is ErrNotFound.
func GetSSOChallenge(ctx context.Context, q Querier, challengeHash string) (SSOChallenge, error) {
	var c SSOChallenge
	var started sql.NullString
	err := q.QueryRowContext(ctx, `SELECT org_id, email, expires, state_hash FROM sso_logins WHERE challenge_hash=?`, challengeHash).
		Scan(&c.OrgID, &c.Email, &c.Expires, &started)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	c.Started = started.Valid
	return c, err
}

// SSOStart is what a sign-in keeps when it is sent to the provider.
type SSOStart struct {
	StateHash, Nonce, Verifier, Origin, BrowserHash string
}

// StartSSOLogin sends a sign-in to the provider, once: false when it was
// sent already, or is not there.
func StartSSOLogin(ctx context.Context, q Querier, challengeHash string, st SSOStart) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE sso_logins SET state_hash=?, nonce=?, verifier=?, origin=?, browser_hash=? WHERE challenge_hash=? AND state_hash IS NULL`,
		st.StateHash, st.Nonce, st.Verifier, st.Origin, st.BrowserHash, challengeHash)
	return oneRow(res, err)
}

// SSOPending is a sign-in sent to the provider, found by its state.
type SSOPending struct {
	OrgID, Nonce, Verifier, Origin, Guest, BrowserHash string
	Expires                                            int64
	Answered                                           bool // the provider's answer was taken already
}

// SSOLoginByState reads a sign-in sent to the provider; none is
// ErrNotFound.
func SSOLoginByState(ctx context.Context, q Querier, stateHash string) (SSOPending, error) {
	var p SSOPending
	var done sql.NullString
	err := q.QueryRowContext(ctx, `SELECT org_id, nonce, verifier, origin, guest_uid, expires, response_hash, browser_hash FROM sso_logins WHERE state_hash=?`, stateHash).
		Scan(&p.OrgID, &p.Nonce, &p.Verifier, &p.Origin, &p.Guest, &p.Expires, &done, &p.BrowserHash)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	p.Answered = done.Valid
	return p, err
}

// DeleteSSOLoginByState drops a sign-in the provider refused.
func DeleteSSOLoginByState(ctx context.Context, q Querier, stateHash string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM sso_logins WHERE state_hash=?`, stateHash)
	return err
}

// AnswerSSOLogin records the provider's answer, once: the account it
// signs in to and the response token the client signs in with. False when
// it was answered already, or is not there.
func AnswerSSOLogin(ctx context.Context, q Querier, stateHash, responseHash, userID string, expires int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE sso_logins SET response_hash=?, user_id=?, expires=? WHERE state_hash=? AND response_hash IS NULL`,
		responseHash, userID, expires, stateHash)
	return oneRow(res, err)
}

// SSOAnswer is an answered sign-in, found by its response token.
type SSOAnswer struct {
	UserID             sql.NullString
	Expires            int64
	BrowserHash, Guest string
}

// SSOLoginByResponse reads an answered sign-in; none is ErrNotFound.
func SSOLoginByResponse(ctx context.Context, q Querier, responseHash string) (SSOAnswer, error) {
	var a SSOAnswer
	err := q.QueryRowContext(ctx, `SELECT user_id, expires, browser_hash, guest_uid FROM sso_logins WHERE response_hash=?`, responseHash).
		Scan(&a.UserID, &a.Expires, &a.BrowserHash, &a.Guest)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return a, err
}

// TakeSSOLogin uses up an answered sign-in: true for the one caller that
// removed it.
func TakeSSOLogin(ctx context.Context, q Querier, responseHash string) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM sso_logins WHERE response_hash=?`, responseHash)
	return oneRow(res, err)
}

// PruneSSOLogins removes the sign-ins that expired before.
func PruneSSOLogins(ctx context.Context, q Querier, before int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM sso_logins WHERE expires<?`, before)
	return err
}

// SSOConverted reports whether the account had a password before its
// organization moved it to the provider. A missing account is ErrNotFound.
func SSOConverted(ctx context.Context, q Querier, userID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT sso_converted FROM users WHERE id=?`, userID).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return ok, err
}
