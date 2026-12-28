package server

import (
	"context"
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
	return store.GuestHost(context.TODO(), q, userID)
}

// ownsAddress reports whether the user has the address, as the client names it.
func ownsAddress(q querier, userID, email string) (bool, error) {
	return store.OwnsAddress(context.TODO(), q, userID, email)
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
		userID, addressID, err = store.AddressByExactEmail(context.TODO(), q, guestLogin(tenant, email))
		if err == nil {
			return userID, addressID, true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return "", "", false, err
		}
	}
	userID, addressID, unvouched, err := store.AddressByEmail(context.TODO(), q, email)
	if errors.Is(err, store.ErrNotFound) {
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
	tenants, err := store.TenantsInvitingEmail(c.Context(), s.st.SystemQ("sign-up: organizations that invited the address"), email)
	if err != nil {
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
		return store.CreateGuest(c.Context(), tx, store.NewGuest{ID: userID, Login: login,
			DisplayName: strings.SplitN(normEmail(email), "@", 2)[0], OrgID: orgID, Salt: salt, Verifier: verifier, Created: now}, store.NewID())
	})
	if err != nil {
		if store.IsUniqueViolation(err) {
			return nil, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
		}
		return nil, err
	}
	saved := c.uid
	if s.authenticateGuest(c) {
		// Only a convenience for the sign-in that follows: without it, that
		// sign-in finds the guest by its organization or address instead.
		if err := store.SetGuestLoginUser(c.Context(), c.db(), c.uid, userID); err != nil {
			s.log.Warn("guest sign-up: remembering the account", "err", err)
		}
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
	cx := context.TODO()
	if c != nil {
		cx = c.Context()
	}
	one := func(l store.Login, e error) error {
		id, salt, verifier = l.ID, l.Salt, l.Verifier
		return e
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
			if pref, err = store.GuestLoginUser(cx, c.db(), uid); err != nil {
				return "", nil, nil, err
			}
		}
		if pref != "" {
			err = one(store.LoginGuestByEmail(cx, c.db(), pref, name))
			if err == nil || !errors.Is(err, sql.ErrNoRows) {
				return
			}
		}
	}
	if c != nil {
		if org, ok := s.hostOrg(c.r); ok {
			err = one(store.LoginByName(cx, c.db(), guestLogin(org, name)))
			if err == nil || !errors.Is(err, sql.ErrNoRows) {
				return
			}
		}
	}
	err = one(store.LoginByNameOrEmail(cx, c.db(), name))
	if !errors.Is(err, sql.ErrNoRows) || !strings.Contains(name, "@") {
		return
	}
	ids, qerr := store.GuestsWithEmail(cx, c.db(), name)
	if qerr != nil {
		return "", nil, nil, qerr
	}
	if len(ids) != 1 {
		return "", nil, nil, sql.ErrNoRows
	}
	err = one(store.LoginByID(cx, c.db(), ids[0]))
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
	guests, err := store.OrgGuests(c.Context(), c.db(), m.id)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, g := range guests {
		out = append(out, J{"GuestID": g.ID, "Email": publicEmail(g.Name), "CreateTime": g.Created,
			"Shares": g.Shares, "PendingInvitations": g.Pending, "Activated": boolInt(g.Keys > 0)})
	}
	return J{"Guests": out}, nil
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
		ok, err := store.IsOrgGuest(sys, tx, id, m.id)
		if err != nil {
			return err
		}
		if !ok {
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
var (
	guestInvitation = store.GuestInvitation
	guestMember     = store.GuestMember
)

// refuseGuestWrite refuses permissions other than viewing for the
// invitation or member id of shareID when it is a guest: a guest only ever
// views, as inviteUser makes sure too.
func refuseGuestWrite(q querier, which func(context.Context, store.Querier, string, string) (bool, error), id, shareID string, perms int) error {
	guest, err := which(context.TODO(), q, id, shareID)
	if err != nil {
		return err
	}
	if guest && perms != permRead {
		return errGuestReadOnly
	}
	return nil
}
