package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

// Public links (share_urls): a link anyone holding its token may open,
// with the URL password, on a share's item; the visitor sessions they open
// (public_sessions). Who may make, change or open one is the server's
// (public.go); these are the rows.

// ShareURL is one row of share_urls, with the share it opens.
type ShareURL struct {
	ID, ShareID, Token, CreatorEmail                                   string
	Permissions, Flags                                                 int
	URLPasswordSalt, SharePasswordSalt, Verifier, ModulusID, KeyPacket string
	Password                                                           string
	Name                                                               sql.NullString
	MaxAccesses, NumAccesses                                           int
	Expires, LastAccess                                                sql.NullInt64
	Created                                                            int64
	// From the share.
	VolumeID, LinkID, ShareKey, SharePassphrase string
}

const shareURLSelect = `SELECT u.id, u.share_id, u.token, u.creator_email, u.permissions, u.flags, u.url_password_salt,
	u.share_password_salt, u.srp_verifier, u.srp_modulus_id, u.share_passphrase_key_packet, u.password, u.name, u.max_accesses,
	u.num_accesses, u.expires, u.last_access, u.created, s.volume_id, s.link_id, s.key, s.passphrase
	FROM share_urls u JOIN shares s ON s.id=u.share_id`

func scanShareURL(r interface{ Scan(...any) error }) (*ShareURL, error) {
	u := &ShareURL{}
	err := r.Scan(&u.ID, &u.ShareID, &u.Token, &u.CreatorEmail, &u.Permissions, &u.Flags, &u.URLPasswordSalt, &u.SharePasswordSalt,
		&u.Verifier, &u.ModulusID, &u.KeyPacket, &u.Password, &u.Name, &u.MaxAccesses, &u.NumAccesses, &u.Expires,
		&u.LastAccess, &u.Created, &u.VolumeID, &u.LinkID, &u.ShareKey, &u.SharePassphrase)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func shareURLs(ctx context.Context, q Querier, query string, args ...any) ([]*ShareURL, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ShareURL{}
	for rows.Next() {
		u, err := scanShareURL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ShareURLByID is public link id, or ErrNotFound.
func ShareURLByID(ctx context.Context, q Querier, id string) (*ShareURL, error) {
	return scanShareURL(q.QueryRowContext(ctx, shareURLSelect+` WHERE u.id=?`, id))
}

// ShareURLByToken is the public link with token, or ErrNotFound.
func ShareURLByToken(ctx context.Context, q Querier, token string) (*ShareURL, error) {
	return scanShareURL(q.QueryRowContext(ctx, shareURLSelect+` WHERE u.token=?`, token))
}

// ShareURLOfShare is public link id of share shareID, or ErrNotFound.
func ShareURLOfShare(ctx context.Context, q Querier, id, shareID string) (*ShareURL, error) {
	return scanShareURL(q.QueryRowContext(ctx, shareURLSelect+` WHERE u.id=? AND u.share_id=?`, id, shareID))
}

// ShareURLsOfShare lists the public links of share shareID, oldest first.
func ShareURLsOfShare(ctx context.Context, q Querier, shareID string) ([]*ShareURL, error) {
	return shareURLs(ctx, q, shareURLSelect+` WHERE u.share_id=? ORDER BY u.created`, shareID)
}

// ShareURLsOfVolume lists the public links on active items of volume
// volumeID, oldest first.
func ShareURLsOfVolume(ctx context.Context, q Querier, volumeID string) ([]*ShareURL, error) {
	return shareURLs(ctx, q, shareURLSelect+` JOIN links l ON l.id=s.link_id WHERE s.volume_id=? AND l.state=1 ORDER BY u.created`, volumeID)
}

// ShareHasURL reports whether share shareID has a public link.
func ShareHasURL(ctx context.Context, q Querier, shareID string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM share_urls WHERE share_id=?)`, shareID).Scan(&ok)
	return ok, err
}

// AddShareURL stores a new public link u (its share fields are not stored)
// at now. Expires, when valid, is when it stops opening.
func AddShareURL(ctx context.Context, q Querier, u *ShareURL, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO share_urls(id,share_id,token,creator_email,permissions,flags,url_password_salt,
		share_password_salt,srp_verifier,srp_modulus_id,share_passphrase_key_packet,password,name,max_accesses,expires,created)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.ID, u.ShareID, u.Token, u.CreatorEmail, u.Permissions, u.Flags, u.URLPasswordSalt, u.SharePasswordSalt,
		u.Verifier, u.ModulusID, u.KeyPacket, u.Password, u.Name, u.MaxAccesses, u.Expires, now)
	return err
}

// UpdateShareURL saves the settings of public link u: permissions, flags,
// access limit, password fields, name and expiry.
func UpdateShareURL(ctx context.Context, q Querier, u *ShareURL) error {
	return affected(q.ExecContext(ctxWrite(ctx), `UPDATE share_urls SET permissions=?, flags=?, max_accesses=?, url_password_salt=?,
		share_password_salt=?, srp_verifier=?, share_passphrase_key_packet=?, password=?, name=?, expires=? WHERE id=?`,
		u.Permissions, u.Flags, u.MaxAccesses, u.URLPasswordSalt, u.SharePasswordSalt, u.Verifier, u.KeyPacket, u.Password,
		u.Name, u.Expires, u.ID))
}

// EndLinkSessions detaches every visitor session of link urlID, so they
// answer as gone. A session with no link shows to no organization, so ctx
// needs a system scope.
func EndLinkSessions(ctx context.Context, q Querier, urlID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE public_sessions SET share_url_id='' WHERE share_url_id=?`, urlID)
	return err
}

// DeleteShareURL deletes public link urlID of share shareID and its listed
// addresses, codes and grants, or reports ErrNotFound. Those go first:
// row-level security shows them through the link.
func DeleteShareURL(ctx context.Context, q Querier, shareID, urlID string) error {
	ctx = ctxWrite(ctx)
	for _, t := range []string{"share_url_emails", "share_url_codes", "share_url_grants"} {
		if _, err := q.ExecContext(ctx, `DELETE FROM `+t+` WHERE share_url_id=? AND share_url_id IN (SELECT id FROM share_urls WHERE share_id=?)`,
			urlID, shareID); err != nil {
			return err
		}
	}
	return affected(q.ExecContext(ctx, `DELETE FROM share_urls WHERE id=? AND share_id=?`, urlID, shareID))
}

// ShareItem is the volume and item of share shareID, or ErrNotFound.
func ShareItem(ctx context.Context, q Querier, shareID string) (volumeID, linkID string, err error) {
	err = q.QueryRowContext(ctx, `SELECT volume_id, link_id FROM shares WHERE id=?`, shareID).Scan(&volumeID, &linkID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return volumeID, linkID, err
}

// VolumeTenant is the tenant that owns volume volumeID, or ErrNotFound.
func VolumeTenant(ctx context.Context, q Querier, volumeID string) (string, error) {
	var t string
	err := q.QueryRowContext(ctx, `SELECT tenant_id FROM volumes WHERE id=?`, volumeID).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return t, err
}

// LinkHolderOff is the SQL condition, on the users row aliased a, under
// which the public links that account holds or made stop opening: it is
// suspended, disabled in its organization (org_members.state is
// disabledState), or closed by the organization that removed it.
func LinkHolderOff(a string, disabledState int) string {
	return `(` + a + `.suspended<>0 OR ` + a + `.name='deleted-'||` + a + `.id
		OR EXISTS (SELECT 1 FROM org_members om WHERE om.user_id=` + a + `.id AND om.state=` + strconv.Itoa(disabledState) + `))`
}

// LinkOpenState is what decides whether a public link's item still opens.
type LinkOpenState struct {
	State int
	// HolderOff: the item's volume owner is off (LinkHolderOff);
	// CreatorOff: an account with the link's creator address is.
	HolderOff, CreatorOff bool
	// Tenant is the tenant whose public link policy covers it
	// (LinkPolicyTenant of the volume owner).
	Tenant string
}

// GetLinkOpenState reads LinkOpenState of item linkID, for a public link
// made with creatorEmail, or ErrNotFound. disabledState is as for
// LinkHolderOff. creatorEmail is matched in any case.
func GetLinkOpenState(ctx context.Context, q Querier, linkID, creatorEmail string, disabledState int) (*LinkOpenState, error) {
	st := &LinkOpenState{}
	err := q.QueryRowContext(ctx, `SELECT l.state, `+LinkHolderOff("u", disabledState)+`, `+LinkPolicyTenant("u", "v.tenant_id")+`,
		EXISTS (SELECT 1 FROM addresses ca JOIN users cu ON cu.id=ca.user_id WHERE ca.email=? AND `+LinkHolderOff("cu", disabledState)+`)
		FROM links l JOIN volumes v ON v.id=l.volume_id JOIN users u ON u.id=v.user_id
		WHERE l.id=?`, creatorEmail, linkID).Scan(&st.State, &st.HolderOff, &st.Tenant, &st.CreatorOff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return st, nil
}

// PublicSession is the link, access hash and expiry of visitor session uid,
// or ErrNotFound.
func PublicSession(ctx context.Context, q Querier, uid string) (urlID, accessHash string, expires int64, err error) {
	err = q.QueryRowContext(ctx, `SELECT share_url_id, access_hash, expires FROM public_sessions WHERE uid=?`, uid).
		Scan(&urlID, &accessHash, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return urlID, accessHash, expires, err
}

// CountLinkAccess counts one opening of public link urlID at now, unless it
// has reached its access limit, in one statement so that visitors at the
// same time cannot pass the limit. It reports false at the limit (or with
// no such link).
func CountLinkAccess(ctx context.Context, q Querier, urlID string, now int64) (bool, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `UPDATE share_urls SET num_accesses=num_accesses+1, last_access=?
		WHERE id=? AND (max_accesses<=0 OR num_accesses<max_accesses)`, now, urlID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// AddPublicSession stores visitor session uid on link urlID, by its access
// token's hash, until expires, opened with email ("" when the link needed
// none), and drops sessions that expired before now.
func AddPublicSession(ctx context.Context, q Querier, uid, urlID, accessHash string, expires int64, email string, now int64) error {
	ctx = ctxWrite(ctx)
	if _, err := q.ExecContext(ctx, `DELETE FROM public_sessions WHERE expires<?`, now); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `INSERT INTO public_sessions(uid,share_url_id,access_hash,expires,email) VALUES(?,?,?,?,?)`,
		uid, urlID, accessHash, expires, email)
	return err
}
