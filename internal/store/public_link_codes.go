package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Restricted public links: the addresses a link is restricted to
// (share_url_emails), the email codes waiting for them (share_url_codes),
// the grants a right code gives (share_url_grants), and the daily counts of
// codes mailed and wrong codes typed, kept per link (share_urls) and per
// listed address. Who may do what, and the caps, are the server's
// (public_email.go); these are the rows.

// LinkPolicyTenant is the SQL for the tenant whose policy covers a link held
// by account alias a: for an account its organization closed, that
// organization; otherwise tenant.
func LinkPolicyTenant(a, tenant string) string {
	return `CASE WHEN ` + a + `.name='deleted-'||` + a + `.id AND ` + a + `.closed_org<>'' THEN ` + a + `.closed_org ELSE ` + tenant + ` END`
}

// LinkEmails lists the addresses link urlID is restricted to, in order;
// none means it is open.
func LinkEmails(ctx context.Context, q Querier, urlID string) ([]string, error) {
	out, err := strings1(ctx, q, `SELECT email FROM share_url_emails WHERE share_url_id=? ORDER BY email`, urlID)
	if err == nil && out == nil {
		out = []string{}
	}
	return out, err
}

// LinkRestricted reports whether link urlID takes only listed addresses.
func LinkRestricted(ctx context.Context, q Querier, urlID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM share_url_emails WHERE share_url_id=?)`, urlID).Scan(&ok)
	return ok, err
}

// ReplaceLinkEmails makes emails the whole list of link urlID and starts the
// link's daily code counts over. Run it in a transaction with
// ForgetLinkEmailsBut.
func ReplaceLinkEmails(ctx context.Context, q Querier, urlID string, emails []string, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM share_url_emails WHERE share_url_id=?`, urlID); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `UPDATE share_urls SET code_window=0, code_sends=0, code_fails=0 WHERE id=?`, urlID); err != nil {
		return err
	}
	for _, e := range emails {
		if _, err := q.ExecContext(ctx, `INSERT INTO share_url_emails(share_url_id,email,created) VALUES(?,?,?)`, urlID, e, now); err != nil {
			return err
		}
	}
	return nil
}

// notIn is the clause and arguments for "email not among keep" after a
// share_url_id=? (urlID); with keep empty, every address.
func notIn(urlID string, keep []string) (string, []any) {
	args := []any{urlID}
	if len(keep) == 0 {
		return "", args
	}
	for _, e := range keep {
		args = append(args, e)
	}
	return ` AND email NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",") + `)`, args
}

// ForgetLinkEmailsBut deletes the codes and grants of link urlID for
// addresses not in keep (with keep empty, all of them).
func ForgetLinkEmailsBut(ctx context.Context, q Querier, urlID string, keep []string) error {
	ctx = ctxWrite(ctx)
	cond, args := notIn(urlID, keep)
	if _, err := q.ExecContext(ctx, `DELETE FROM share_url_codes WHERE share_url_id=?`+cond, args...); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM share_url_grants WHERE share_url_id=?`+cond, args...)
	return err
}

// EndLinkSessionsBut detaches from link urlID its visitor sessions that were
// not opened with an address in keep, so they answer as gone. A session with
// no link shows to no organization, so ctx needs a system scope.
func EndLinkSessionsBut(ctx context.Context, q Querier, urlID string, keep []string) error {
	cond, args := notIn(urlID, keep)
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE public_sessions SET share_url_id='' WHERE share_url_id=?`+cond, args...)
	return err
}

// LinkTenantOfShare is the tenant whose audit log records steps on the links
// of share shareID (LinkPolicyTenant of the share's volume owner).
func LinkTenantOfShare(ctx context.Context, q Querier, shareID string) (string, error) {
	var tenant string
	err := q.QueryRowContext(ctx, `SELECT `+LinkPolicyTenant("us", "us.tenant_id")+` FROM shares sh JOIN volumes v ON v.id=sh.volume_id
		JOIN users us ON us.id=v.user_id WHERE sh.id=?`, shareID).Scan(&tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return tenant, err
}

// PutLinkCode stores the code hash waiting for email on link urlID, replacing
// any earlier one, with no tries spent.
func PutLinkCode(ctx context.Context, q Querier, urlID, email, hash string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO share_url_codes(share_url_id,email,code_hash,expires,tries) VALUES(?,?,?,?,0)
		ON CONFLICT(share_url_id,email) DO UPDATE SET code_hash=excluded.code_hash, expires=excluded.expires, tries=0`,
		urlID, email, hash, expires)
	return err
}

// TakeLinkCodeTry spends one try of the code waiting for email on link
// urlID, in one statement so that guesses at the same time each spend one.
// It reports false when there is no code, or it expired (before now) or has
// maxTries spent.
func TakeLinkCodeTry(ctx context.Context, q Querier, urlID, email string, maxTries int, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE share_url_codes SET tries=tries+1
		WHERE share_url_id=? AND email=? AND tries<? AND expires>=?`, urlID, email, maxTries, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteSpentLinkCode deletes the code waiting for email on link urlID if it
// expired (before now) or has maxTries spent.
func DeleteSpentLinkCode(ctx context.Context, q Querier, urlID, email string, maxTries int, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM share_url_codes WHERE share_url_id=? AND email=? AND (tries>=? OR expires<?)`,
		urlID, email, maxTries, now)
	return err
}

// DeleteLinkCode deletes the code waiting for email on link urlID.
func DeleteLinkCode(ctx context.Context, q Querier, urlID, email string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM share_url_codes WHERE share_url_id=? AND email=?`, urlID, email)
	return err
}

// LinkCodeHash is the hash of the code waiting for email on link urlID, or
// ErrNotFound.
func LinkCodeHash(ctx context.Context, q Querier, urlID, email string) (string, error) {
	var hash string
	err := q.QueryRowContext(ctx, `SELECT code_hash FROM share_url_codes WHERE share_url_id=? AND email=?`, urlID, email).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}

// SpendLinkCode deletes the code with hash waiting for email on link urlID,
// and reports ErrNotFound when a concurrent use spent it first.
func SpendLinkCode(ctx context.Context, q Querier, urlID, email, hash string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM share_url_codes WHERE share_url_id=? AND email=? AND code_hash=?`,
		urlID, email, hash))
}

// AddLinkGrant stores a grant (by its token's hash) for email on link urlID
// until expires, and drops grants of any link that expired before now.
func AddLinkGrant(ctx context.Context, q Querier, tokenHash, urlID, email string, expires, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM share_url_grants WHERE expires<?`, now); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO share_url_grants(token_hash,share_url_id,email,expires) VALUES(?,?,?,?)`,
		tokenHash, urlID, email, expires)
	return err
}

// LinkGrantEmail is the address of the grant with tokenHash on link urlID,
// unexpired at now and for an address still listed, or ErrNotFound.
func LinkGrantEmail(ctx context.Context, q Querier, tokenHash, urlID string, now int64) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT g.email FROM share_url_grants g JOIN share_url_emails e
		ON e.share_url_id=g.share_url_id AND e.email=g.email WHERE g.token_hash=? AND g.share_url_id=? AND g.expires>=?`,
		tokenHash, urlID, now).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// UserHoldsLinkEmail reports whether account userID has an address, not
// attached without proof (unvouched), that link urlID is restricted to.
func UserHoldsLinkEmail(ctx context.Context, q Querier, userID, urlID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM addresses a JOIN share_url_emails e ON e.email=LOWER(a.email)
		WHERE a.user_id=? AND e.share_url_id=? AND a.unvouched=0)`, userID, urlID).Scan(&ok)
	return ok, err
}

// OrgVouchesDomain reports whether domain is one the operator gave
// organization orgID: its custom domain once verified, or its SSO domain.
func OrgVouchesDomain(ctx context.Context, q Querier, orgID, domain string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM org_domains WHERE org_id=?1 AND domain=?2 AND verified<>0)
		OR EXISTS(SELECT 1 FROM sso_providers WHERE org_id=?1 AND domain=?2)`, orgID, domain).Scan(&ok)
	return ok, err
}

// LinkSessionAccess is the access hash and expiry of visitor session uid on
// link urlID, or ErrNotFound.
func LinkSessionAccess(ctx context.Context, q Querier, uid, urlID string) (string, int64, error) {
	var hash string
	var expires int64
	err := q.QueryRowContext(ctx, `SELECT access_hash, expires FROM public_sessions WHERE uid=? AND share_url_id=?`,
		uid, urlID).Scan(&hash, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	return hash, expires, err
}

// VolumeOwner is the account that owns volume volumeID, or ErrNotFound.
func VolumeOwner(ctx context.Context, q Querier, volumeID string) (string, error) {
	var owner string
	err := q.QueryRowContext(ctx, `SELECT user_id FROM volumes WHERE id=?`, volumeID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

// LinkCounter names the row whose daily code counts are kept: a link
// (LinkCounterOf) or one of its listed addresses (AddressCounterOf).
type LinkCounter struct {
	table, where string
	args         []any
}

// LinkCounterOf is link urlID's daily counts.
func LinkCounterOf(urlID string) LinkCounter {
	return LinkCounter{"share_urls", `id=?`, []any{urlID}}
}

// AddressCounterOf is the daily counts of email on link urlID.
func AddressCounterOf(urlID, email string) LinkCounter {
	return LinkCounter{"share_url_emails", `share_url_id=? AND email=?`, []any{urlID, email}}
}

// CodeCount is one of a counter's two daily counts.
type CodeCount string

const (
	CodeSends CodeCount = "code_sends" // codes mailed
	CodeFails CodeCount = "code_fails" // wrong codes typed
)

func (ctr LinkCounter) check() error {
	if ctr.table == "" {
		return errors.New("store: empty link counter")
	}
	return nil
}

func (c CodeCount) other() (string, error) {
	switch c {
	case CodeSends:
		return string(CodeFails), nil
	case CodeFails:
		return string(CodeSends), nil
	}
	return "", errors.New("store: unknown code count " + string(c))
}

// AddLinkDaily adds one to count col of counter ctr unless it has reached
// limit in a window that started after cut. A window that started at or
// before cut starts over at now, with the other count at 0. It reports
// whether it added and the count after; a counter with no row (an address
// not listed) counts as added, with 0.
func AddLinkDaily(ctx context.Context, q Querier, ctr LinkCounter, col CodeCount, limit int, now, cut int64) (bool, int, error) {
	if err := ctr.check(); err != nil {
		return false, 0, err
	}
	other, err := col.other()
	if err != nil {
		return false, 0, err
	}
	c := string(col)
	var n int
	err = q.QueryRowContext(ctxWrite(ctx), `UPDATE `+ctr.table+` SET
		`+c+`=CASE WHEN code_window<=? THEN 1 ELSE `+c+`+1 END,
		`+other+`=CASE WHEN code_window<=? THEN 0 ELSE `+other+` END,
		code_window=CASE WHEN code_window<=? THEN ? ELSE code_window END
		WHERE `+ctr.where+` AND (code_window<=? OR `+c+`<?) RETURNING `+c,
		append([]any{cut, cut, cut, now}, append(append([]any{}, ctr.args...), cut, limit)...)...).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+ctr.table+` WHERE `+ctr.where+`)`, ctr.args...).Scan(&exists); err != nil {
			return false, 0, err
		}
		return !exists, 0, nil
	}
	return err == nil, n, err
}

// ReleaseLinkFail gives back one wrong code of counter ctr.
func ReleaseLinkFail(ctx context.Context, q Querier, ctr LinkCounter) error {
	if err := ctr.check(); err != nil {
		return err
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE `+ctr.table+` SET code_fails=code_fails-1 WHERE `+ctr.where+` AND code_fails>0`, ctr.args...)
	return err
}

// LinkDailyCount is count col of counter ctr and when its window started,
// or ErrNotFound when the counter has no row.
func LinkDailyCount(ctx context.Context, q Querier, ctr LinkCounter, col CodeCount) (int, int64, error) {
	if err := ctr.check(); err != nil {
		return 0, 0, err
	}
	if _, err := col.other(); err != nil {
		return 0, 0, err
	}
	var n int
	var window int64
	err := q.QueryRowContext(ctx, `SELECT `+string(col)+`, code_window FROM `+ctr.table+` WHERE `+ctr.where, ctr.args...).Scan(&n, &window)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNotFound
	}
	return n, window, err
}
