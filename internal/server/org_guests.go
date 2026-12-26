package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Guest accounts (docs/system-map.md, "Between organizations").
//
// When a member of a real organization shares with someone outside it who
// is not in a linked organization, that person gets a guest account inside
// the sharing organization: an account of its own, with keys the person's
// client creates when they accept, that can only view what was shared with
// it. It cannot upload (no storage), share, make public links or administer
// anything, and the organization's administrators list and remove guests.
//
// A guest is an ordinary account row whose guest_of names the organization
// that hosts it, and whose tenant is that organization. The same person may
// already have an account on this server, in another organization, under
// the same email address; and several organizations may each have a guest
// for them. So a guest's login name and address are stored scoped to the
// host organization, as "guest:<organization ID>:<email>", which keeps
// every global lookup by address blind to guests. The clients only ever see
// the plain address (publicEmail). A guest signs in with that address on
// the organization's own domain (org_domains.go), or anywhere when no other
// account has the address, or right after signing up from the same browser.

const guestPrefix = "guest:"

var errGuestReadOnly = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"Guest accounts can only view what is shared with them")

// notGuest refuses guest accounts.
func (c *ctx) notGuest() error {
	g, err := guestHost(c.db(), c.userID)
	if err != nil {
		return err
	}
	if g != "" {
		return errGuestReadOnly
	}
	return nil
}

// guestLogin is the stored login name and address of org's guest for email.
func guestLogin(orgID, email string) string {
	return guestPrefix + orgID + ":" + normEmail(email)
}

// publicEmail is the address as the clients see it: a guest's without its
// scope.
func publicEmail(stored string) string {
	if rest, ok := strings.CutPrefix(stored, guestPrefix); ok {
		if _, email, ok := strings.Cut(rest, ":"); ok {
			return email
		}
	}
	return stored
}

// guestHost is the organization hosting a guest account, or "" for any
// other account.
func guestHost(q querier, userID string) (string, error) {
	var g string
	err := q.QueryRow(`SELECT guest_of FROM users WHERE id=?`, userID).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return g, err
}

// ownAddressSQL matches an address of user ?1 named ?2 as a client names it
// (for a guest, without the scope).
const ownAddressSQL = `(email=?2 OR email=(SELECT 'guest:'||guest_of||':'||LOWER(?2) FROM users WHERE id=?1 AND guest_of<>''))`

// ownsAddress reports whether the user has the address, as the client names it.
func ownsAddress(q querier, userID, email string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM addresses WHERE user_id=?1 AND `+ownAddressSQL, userID, email).Scan(&n)
	return n > 0, err
}

// addressFor finds the account behind email as seen from tenant: its own
// guest for that address first, then an account with that address that the
// tenant may reach (org_links.go). ok is false when there is none.
func (s *Server) addressFor(q querier, tenant, email string) (userID, addressID string, ok bool, err error) {
	email = strings.TrimSpace(email)
	if email == "" || strings.HasPrefix(strings.ToLower(email), guestPrefix) {
		return "", "", false, nil
	}
	if tenant != "" {
		err = q.QueryRow(`SELECT user_id, id FROM addresses WHERE email=?`, guestLogin(tenant, email)).Scan(&userID, &addressID)
		if err == nil {
			return userID, addressID, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", "", false, err
		}
	}
	var unvouched bool
	err = q.QueryRow(`SELECT user_id, id, unvouched FROM addresses WHERE email=? COLLATE NOCASE`, email).Scan(&userID, &addressID, &unvouched)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	// An outside address an admin attached without proof stands for its
	// account only inside that account's own organization: anyone else
	// sharing with the address means its real owner, who gets an external
	// invitation instead.
	if unvouched {
		if tenant == "" {
			return "", "", false, nil
		}
		owner, err := tenantOf(q, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", false, nil
		}
		if err != nil || owner != tenant {
			return "", "", false, err
		}
	}
	if tenant == "" {
		return userID, addressID, true, nil
	}
	reach, err := s.userReachable(q, tenant, userID)
	if err != nil || !reach {
		return "", "", false, err
	}
	return userID, addressID, true, nil
}

// guestHostFor picks the organization a sign-up of email should become a
// guest of: one whose members invited the address (an external invitation),
// that is a real organization allowing guests, that has no guest for the
// address yet, and from which no account with the address can be reached.
// The organization whose domain the sign-up came on wins; otherwise the
// latest invitation. "" means an ordinary sign-up.
func (s *Server) guestHostFor(c *ctx, email string) (string, error) {
	email = normEmail(email)
	if email == "" || strings.HasPrefix(email, guestPrefix) {
		return "", nil
	}
	rows, err := s.st.SystemQ("sign-up: organizations that invited the address").QueryContext(c.Context(), `SELECT v.tenant_id, MAX(e.created) FROM external_invitations e
		JOIN shares sh ON sh.id=e.share_id JOIN volumes v ON v.id=sh.volume_id
		WHERE e.invitee_email=? COLLATE NOCASE GROUP BY v.tenant_id ORDER BY MAX(e.created) DESC`, email)
	if err != nil {
		return "", err
	}
	var tenants []string
	for rows.Next() {
		var t string
		var at int64
		if err := rows.Scan(&t, &at); err != nil {
			rows.Close()
			return "", err
		}
		tenants = append(tenants, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	host, onHost := s.hostOrg(c.r)
	pick := ""
	for _, t := range tenants {
		isOrg, err := isRealOrg(s.st.SystemQ("sign-up: organizations that invited the address"), t)
		if err != nil {
			return "", err
		}
		if !isOrg {
			continue
		}
		if p, err := externalSharing(s.st.SystemQ("sign-up: organizations that invited the address"), t); err != nil {
			return "", err
		} else if p != sharingGuestsAndLinked {
			continue
		}
		if _, _, ok, err := s.addressFor(s.st.SystemQ("sign-up: organizations that invited the address"), t, email); err != nil {
			return "", err
		} else if ok {
			continue // a guest already, or an account the organization reaches
		}
		if onHost && t == host {
			return t, nil
		}
		if pick == "" {
			pick = t
		}
	}
	return pick, nil
}

// signupGuest creates org's guest account for email. The client then sets
// up its keys and signs in as with any external sign-up; the browser's
// session before sign-in is remembered, so that this sign-in finds the
// guest even when another account has the same address.
func (s *Server) signupGuest(c *ctx, orgID, email string, auth *srpAuth) (J, error) {
	salt, verifier, err := auth.decode()
	if err != nil {
		return nil, err
	}
	login := guestLogin(orgID, email)
	userID, now := store.NewID(), store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created,tenant_id,guest_of) VALUES(?,?,?,?,?,'',0,?,?,?)`,
			userID, login, strings.SplitN(normEmail(email), "@", 2)[0], salt, verifier, now, orgID, orgID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, store.NewID(), userID, login)
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
		}
		return nil, err
	}
	saved := c.uid
	if s.authenticateGuest(c) {
		c.db().ExecContext(c.Context(), `UPDATE guest_sessions SET login_user=? WHERE uid=?`, userID, c.uid)
	}
	c.uid = saved
	gc, err := s.asUser(c, userID)
	if err != nil {
		return nil, err
	}
	s.auditEvent(gc, orgID, "organization.guest_create", "userID="+userID)
	return s.getUser(gc)
}

// loginCandidates resolves what someone typed to sign in. The account this
// browser just signed up wins, then a guest of the organization whose domain
// this is, then the account that has the name or address, then the only
// guest with that address.
func (s *Server) lookupLoginFor(c *ctx, name string) (id string, salt, verifier []byte, err error) {
	name = strings.TrimSpace(name)
	one := func(q string, args ...any) error {
		return c.db().QueryRow(q, args...).Scan(&id, &salt, &verifier)
	}
	if c != nil && c.userID == "" {
		saved := c.uid
		ok := s.authenticateGuest(c)
		uid := c.uid
		c.uid = saved
		if !ok {
			uid = ""
		}
		var pref string
		if uid != "" {
			c.db().QueryRow(`SELECT login_user FROM guest_sessions WHERE uid=?`, uid).Scan(&pref)
		}
		if pref != "" {
			err = one(`SELECT id, srp_salt, srp_verifier FROM users WHERE id=?1 AND id IN (SELECT user_id FROM addresses WHERE email='guest:'||guest_of||':'||LOWER(?2))`, pref, name)
			if err == nil || !errors.Is(err, sql.ErrNoRows) {
				return
			}
		}
	}
	if c != nil {
		if org, ok := s.hostOrg(c.r); ok {
			err = one(`SELECT id, srp_salt, srp_verifier FROM users WHERE name=?`, guestLogin(org, name))
			if err == nil || !errors.Is(err, sql.ErrNoRows) {
				return
			}
		}
	}
	err = one(loginByNameOrEmail, name)
	if !errors.Is(err, sql.ErrNoRows) || !strings.Contains(name, "@") {
		return
	}
	rows, qerr := c.db().Query(`SELECT id FROM users WHERE guest_of<>'' AND name='guest:'||guest_of||':'||LOWER(?) LIMIT 2`, name)
	if qerr != nil {
		return "", nil, nil, qerr
	}
	var ids []string
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			rows.Close()
			return "", nil, nil, err
		}
		ids = append(ids, g)
	}
	rows.Close()
	if qerr := rows.Err(); qerr != nil {
		return "", nil, nil, qerr
	}
	if len(ids) != 1 {
		return "", nil, nil, sql.ErrNoRows
	}
	err = one(`SELECT id, srp_salt, srp_verifier FROM users WHERE id=?`, ids[0])
	return
}

func (s *Server) guestRoutes() {
	s.handle("GET /core/v4/organizations/guests", true, s.listGuests)
	s.handle("DELETE /core/v4/organizations/guests/{guestID}", true, s.removeGuest)
}

func (s *Server) listGuests(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	rows, err := c.db().QueryContext(c.Context(), `SELECT u.id, u.name, u.created,
		(SELECT COUNT(*) FROM members mb WHERE mb.user_id=u.id), (SELECT COUNT(*) FROM invitations i WHERE i.invitee_user_id=u.id),
		(SELECT COUNT(*) FROM user_keys k WHERE k.user_id=u.id)
		FROM users u WHERE u.guest_of=? ORDER BY u.created`, m.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, name string
		var created int64
		var shares, pending, keys int
		if err := rows.Scan(&id, &name, &created, &shares, &pending, &keys); err != nil {
			return nil, err
		}
		out = append(out, J{"GuestID": id, "Email": publicEmail(name), "CreateTime": created,
			"Shares": shares, "PendingInvitations": pending, "Activated": boolInt(keys > 0)})
	}
	return J{"Guests": out}, rows.Err()
}

// removeGuest deletes a guest account with its access to every share; its
// sessions end with it.
func (s *Server) removeGuest(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.user.delete")
	if err != nil {
		return nil, err
	}
	id := c.r.PathValue("guestID")
	// The guest may be in shares of other organizations too, which the
	// administrator's scope does not reach (and row-level security hides):
	// the delete runs with a system scope, once the guest is shown to be
	// this organization's.
	sys := store.System(c.Context(), "organization admin: remove a guest")
	err = s.st.TxContext(sys, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE id=? AND guest_of=? AND guest_of<>''`, id, m.id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return deleteAccountTx(tx, id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// Where refuseGuestWrite looks for the guest: a pending invitation or a
// member of the share.
const (
	guestInvitation = `SELECT COUNT(*) FROM invitations i JOIN users u ON u.id=i.invitee_user_id
		WHERE i.id=? AND i.share_id=? AND u.guest_of<>''`
	guestMember = `SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id
		WHERE m.id=? AND m.share_id=? AND u.guest_of<>''`
)

// refuseGuestWrite refuses permissions other than viewing for the
// invitation or member id of shareID when it is a guest: a guest only ever
// views, as inviteUser makes sure too.
func refuseGuestWrite(q querier, which, id, shareID string, perms int) error {
	var guest int
	if err := q.QueryRow(which, id, shareID).Scan(&guest); err != nil {
		return err
	}
	if guest > 0 && perms != permRead {
		return errGuestReadOnly
	}
	return nil
}
