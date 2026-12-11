package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Between organizations (docs/system-map.md, "Between organizations").
//
// Organizations are isolated by default. A member of one organization cannot
// find (public key lookup) or directly invite an account of another
// organization: to the share dialog that person looks like someone without an
// account, so sharing with them goes through an external invitation and a
// view-only guest account inside the sharing organization (guests.go).
//
// Two organizations whose administrators both agree are linked: their
// members find each other and share directly, as colleagues do. A link
// starts with one administrator asking for it, which gives them a one-time
// code; the other organization's administrator accepts with that code.
// Either side can remove the link at any time.
//
// Each organization chooses how far its members may share outside it
// (external_sharing): with guests and linked organizations (the default),
// with linked organizations only, or with nobody outside it. Refused
// attempts and every change are in the organization's audit log.
//
// Accounts that are not part of a real organization (no organization key:
// an organization of one, as every personal account has) are not isolated
// from one another, so personal accounts keep sharing as they always have.

const (
	sharingGuestsAndLinked = 0
	sharingLinkedOnly      = 1
	sharingInternalOnly    = 2

	orgLinkPending = 1
	orgLinkActive  = 2

	orgLinkCodeTTL = 7 * 24 * time.Hour
)

var (
	errOutsideOrg = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"This person is outside your organization. Share with them as a guest, or ask your administrator to link the two organizations")
	errSharingOff = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"Your organization does not allow sharing with people outside it")
	errSharingLinkedOnly = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"Your organization only allows sharing with linked organizations")
	errRecipientSharingOff = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"This person's organization does not accept shares from outside it")
	errOwnerSharingOff = errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"The organization this file belongs to does not allow sharing it with this person")
)

// tenantOf is a user's tenant: their organization, or the user themselves.
func tenantOf(q querier, userID string) (string, error) {
	var t string
	err := q.QueryRow(`SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&t)
	return t, err
}

// isRealOrg reports whether a tenant is an organization that has set up its
// key, as opposed to a personal account's organization of one.
func isRealOrg(q querier, tenant string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM organizations WHERE id=? AND private_key IS NOT NULL AND private_key<>''`, tenant).Scan(&n)
	return n > 0, err
}

// orgsLinked reports whether two organizations have an active link.
func orgsLinked(q querier, a, b string) (bool, error) {
	if a == "" || b == "" || a == b {
		return false, nil
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM org_links WHERE state=?3 AND ((org_a=?1 AND org_b=?2) OR (org_a=?2 AND org_b=?1))`,
		a, b, orgLinkActive).Scan(&n)
	return n > 0, err
}

// externalSharing is a tenant's sharing policy for people outside it.
func externalSharing(q querier, tenant string) (int, error) {
	var p int
	err := q.QueryRow(`SELECT external_sharing FROM organizations WHERE id=?`, tenant).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return sharingGuestsAndLinked, nil
	}
	return p, err
}

// tenantsReachable reports whether accounts of tenant from may find and
// directly share with accounts of tenant to: the same tenant, linked
// organizations, or two tenants neither of which is a real organization.
// The sharing policies are checked separately (checkDirectShare).
func tenantsReachable(q querier, from, to string) (bool, error) {
	if from == to {
		return true, nil
	}
	if ok, err := orgsLinked(q, from, to); err != nil || ok {
		return ok, err
	}
	for _, t := range []string{from, to} {
		if isOrg, err := isRealOrg(q, t); err != nil || isOrg {
			return false, err
		}
	}
	return true, nil
}

// userReachable reports whether an account of tenant from may find the
// account userID (public key lookup, direct invitations).
func (s *Server) userReachable(q querier, from, userID string) (bool, error) {
	to, err := tenantOf(q, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if g, err := guestHost(q, userID); err != nil {
		return false, err
	} else if g != "" && g != from {
		// A guest exists only for the organization that invited them.
		return false, nil
	}
	return tenantsReachable(q, from, to)
}

// sharingTenants are the tenants whose rules apply to sharing an item of
// shareID: the caller's, and the tenant of the volume the share is in when
// it is another one (a member of a linked organization who manages a share
// of this one). Each must allow what is shared, so that whoever manages a
// share never takes its data further than its own organization allows.
//
// Calendar sharing passes a calendar or event ID, which is no Drive share:
// only the caller's tenant applies to it.
func (c *ctx) sharingTenants(q querier, shareID string) ([]string, error) {
	t, err := shareTenant(q, shareID)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{c.tenantID}, nil
	}
	if err != nil {
		return nil, err
	}
	if t == "" || t == c.tenantID {
		return []string{c.tenantID}, nil
	}
	return []string{c.tenantID, t}, nil
}

// checkDirectShare decides whether the caller may invite the account
// inviteeID directly to a share. Within a tenant it always may; across
// tenants the account must be reachable and both sides' policies must allow
// it. This holds from the caller's tenant and from the share's
// (sharingTenants). A refusal is recorded in the refusing organization's
// audit log.
func (s *Server) checkDirectShare(c *ctx, q querier, inviteeID, shareID string) error {
	tenants, err := c.sharingTenants(q, shareID)
	if err != nil {
		return err
	}
	return s.checkDirectShareTenants(q, tenants, inviteeID, shareID)
}

// checkCalendarShare is checkDirectShare for a calendar (its members, and
// the attendees of its events): the calendar belongs to its owner's
// organization.
func (s *Server) checkCalendarShare(c *ctx, q querier, inviteeID, calendarID string) error {
	var t string
	err := q.QueryRow(`SELECT u.tenant_id FROM calendar_members m JOIN users u ON u.id=m.user_id
		WHERE m.calendar_id=? AND m.permissions & ? <> 0`, calendarID, calPermSuperOwner).Scan(&t)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	tenants := []string{c.tenantID}
	if t != "" && t != c.tenantID {
		tenants = append(tenants, t)
	}
	return s.checkDirectShareTenants(q, tenants, inviteeID, calendarID)
}

func (s *Server) checkDirectShareTenants(q querier, tenants []string, inviteeID, shareID string) error {
	for _, from := range tenants {
		if err := s.checkDirectShareFrom(q, from, inviteeID, shareID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) checkDirectShareFrom(q querier, from, inviteeID, shareID string) error {
	to, err := tenantOf(q, inviteeID)
	if err != nil {
		return err
	}
	if from == to {
		return nil
	}
	ok, err := s.userReachable(q, from, inviteeID)
	if err != nil {
		return err
	}
	if !ok {
		return refuse(from, "drive.share_outside_refused", "shareID="+shareID, errOutsideOrg)
	}
	linked, err := orgsLinked(q, from, to)
	if err != nil {
		return err
	}
	mine, err := externalSharing(q, from)
	if err != nil {
		return err
	}
	theirs, err := externalSharing(q, to)
	if err != nil {
		return err
	}
	switch {
	case mine == sharingInternalOnly:
		return refuse(from, "drive.share_outside_refused", "shareID="+shareID, errSharingOff)
	case mine == sharingLinkedOnly && !linked:
		return refuse(from, "drive.share_outside_refused", "shareID="+shareID, errSharingLinkedOnly)
	case theirs == sharingInternalOnly || (theirs == sharingLinkedOnly && !linked):
		return refuse(from, "drive.share_outside_refused", "shareID="+shareID, errRecipientSharingOff)
	}
	return s.checkOwnerPolicy(q, shareID, from, to)
}

// checkOwnerPolicy applies the sharing policy of the organization whose
// file a share is to someone who reshares it from another organization:
// a member of a linked organization with admin rights on the share must
// not take a file further outside its owner's organization than that
// organization allows. to is the tenant the file would reach, "" for a
// guest (who is made in the share's tenant, so only a policy of
// sharingGuestsAndLinked lets one in). A refusal goes to the owner's audit
// log.
func (s *Server) checkOwnerPolicy(q querier, shareID, from, to string) error {
	owner, err := shareTenant(q, shareID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // a calendar: checkCalendarShare checks its owner's tenant
	}
	if err != nil {
		return err
	}
	if owner == from || owner == to {
		return nil
	}
	p, err := externalSharing(q, owner)
	if err != nil {
		return err
	}
	switch {
	case p == sharingInternalOnly:
		return refuse(owner, "drive.share_outside_refused", "shareID="+shareID, errOwnerSharingOff)
	case p == sharingLinkedOnly && to == "":
		return refuse(owner, "drive.share_outside_refused", "shareID="+shareID, errOwnerSharingOff)
	case p == sharingLinkedOnly:
		linked, err := orgsLinked(q, owner, to)
		if err != nil {
			return err
		}
		if !linked {
			return refuse(owner, "drive.share_outside_refused", "shareID="+shareID, errOwnerSharingOff)
		}
	}
	return nil
}

// checkGuestShare decides whether the caller may invite someone who has no
// account they can reach (an external invitation, answered with a guest
// account or, between personal accounts, an account of their own). The
// caller's tenant and the share's must both allow guests.
func (s *Server) checkGuestShare(c *ctx, q querier, shareID string) error {
	if isGuest, err := guestHost(q, c.userID); err != nil {
		return err
	} else if isGuest != "" {
		return errGuestReadOnly
	}
	tenants, err := c.sharingTenants(q, shareID)
	if err != nil {
		return err
	}
	for _, t := range tenants {
		p, err := externalSharing(q, t)
		if err != nil {
			return err
		}
		switch p {
		case sharingInternalOnly:
			return refuse(t, "drive.share_outside_refused", "shareID="+shareID, errSharingOff)
		case sharingLinkedOnly:
			return refuse(t, "drive.share_outside_refused", "shareID="+shareID, errSharingLinkedOnly)
		}
	}
	return nil
}

// publicLinksAllowed is a tenant's public link policy: whether its
// members' items may have public links, and whether those links open.
func publicLinksAllowed(q querier, tenant string) (bool, error) {
	var on int
	err := q.QueryRow(`SELECT public_links FROM organizations WHERE id=?`, tenant).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return on != 0, err
}

var errPublicLinksOff = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"Your organization does not allow public links")

// checkPublicLink decides whether the caller may make a public link to an
// item of shareID: the caller's tenant and the share's must both allow
// public links.
func (s *Server) checkPublicLink(c *ctx, q querier, shareID string) error {
	tenants, err := c.sharingTenants(q, shareID)
	if err != nil {
		return err
	}
	for _, t := range tenants {
		on, err := publicLinksAllowed(q, t)
		if err != nil {
			return err
		}
		if !on {
			return refuse(t, "drive.public_link_refused", "shareID="+shareID, errPublicLinksOff)
		}
	}
	return s.checkOwnerPolicy(q, shareID, c.tenantID, "")
}

// auditedRefusal is an error that the organization's audit log records
// (wrapWith, after the transaction that refused has ended).
type auditedRefusal struct {
	err                    error
	tenant, action, target string
}

func (r *auditedRefusal) Error() string { return r.err.Error() }
func (r *auditedRefusal) Unwrap() error { return r.err }

func refuse(tenant, action, target string, err error) error {
	return &auditedRefusal{err: err, tenant: tenant, action: action, target: target}
}

// auditEvent records an action in a tenant's audit log outside the route
// table of audit.go: refusals, and the other side of a link.
func (s *Server) auditEvent(c *ctx, tenant, action, target string) {
	ctx := context.WithoutCancel(c.Context())
	if _, err := s.st.DB.ExecContext(ctx, `INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id)
		VALUES(?,?,?,?,?,?,?,?)`, tenant, store.Now(), c.userID, c.uid, action, target, s.clientIP(c.r), obs.RequestID(c.Context())); err != nil {
		s.log.Error("audit: insert", "err", err, "action", action)
	}
}

func (s *Server) orgLinkRoutes() {
	s.handle("GET /core/v4/organizations/links", true, s.listOrgLinks)
	s.handle("POST /core/v4/organizations/links", true, s.requestOrgLink)
	s.handle("POST /core/v4/organizations/links/accept", true, s.acceptOrgLink)
	s.handle("DELETE /core/v4/organizations/links/{linkID}", true, s.removeOrgLink)
	s.handle("GET /core/v4/organizations/sharing-policy", true, s.getSharingPolicy)
	s.handle("PUT /core/v4/organizations/sharing-policy", true, s.putSharingPolicy)
}

// requireRealOrgAdmin is requireOrgAdmin for the routes between
// organizations, which only a real organization has.
func (c *ctx) requireRealOrgAdmin() (orgMembership, error) {
	m, err := c.requireOrgAdmin()
	if err != nil {
		return m, err
	}
	isOrg, err := isRealOrg(c.s.st.DB, m.id)
	if err != nil {
		return m, err
	}
	if !isOrg {
		return m, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up your organization first")
	}
	return m, nil
}

func orgLinkJSON(q querier, me, id, a, b string, state int, created, expires, accepted int64) J {
	peer := b
	if peer == me {
		peer = a
	}
	var name string
	if peer != "" {
		q.QueryRow(`SELECT name FROM organizations WHERE id=?`, peer).Scan(&name)
	}
	j := J{"LinkID": id, "State": state, "PeerOrganizationID": nil, "PeerOrganizationName": nil,
		"RequestedByUs": a == me, "CreateTime": created, "AcceptTime": nil, "ExpireTime": nil}
	if peer != "" {
		j["PeerOrganizationID"], j["PeerOrganizationName"] = peer, name
	}
	if accepted > 0 {
		j["AcceptTime"] = accepted
	}
	if state == orgLinkPending {
		j["ExpireTime"] = expires
	}
	return j
}

func (s *Server) listOrgLinks(c *ctx) (J, error) {
	m, err := c.requireRealOrgAdmin()
	if err != nil {
		return nil, err
	}
	type row struct {
		id, a, b                   string
		state                      int
		created, expires, accepted int64
	}
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT id, org_a, org_b, state, created, expires, accepted FROM org_links
		WHERE (org_a=?1 OR org_b=?1) AND (state=?2 OR expires>?3) ORDER BY created`, m.id, orgLinkActive, store.Now())
	if err != nil {
		return nil, err
	}
	var found []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.a, &r.b, &r.state, &r.created, &r.expires, &r.accepted); err != nil {
			rows.Close()
			return nil, err
		}
		found = append(found, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, r := range found {
		out = append(out, orgLinkJSON(s.st.DB, m.id, r.id, r.a, r.b, r.state, r.created, r.expires, r.accepted))
	}
	return J{"Links": out}, nil
}

// requestOrgLink starts a link and returns the one-time code that the other
// organization's administrator accepts it with. Only its hash is kept.
func (s *Server) requestOrgLink(c *ctx) (J, error) {
	m, err := c.requireRealOrgAdmin()
	if err != nil {
		return nil, err
	}
	code := "vdlink-" + newToken()
	id, now := store.NewID(), store.Now()
	expires := now + int64(orgLinkCodeTTL.Seconds())
	if _, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO org_links(id,org_a,org_b,code_hash,state,created,expires) VALUES(?,?,'',?,?,?,?)`,
		id, m.id, hashToken(code), orgLinkPending, now, expires); err != nil {
		return nil, err
	}
	return J{"Link": orgLinkJSON(s.st.DB, m.id, id, m.id, "", orgLinkPending, now, expires, 0), "LinkCode": code}, nil
}

func (s *Server) acceptOrgLink(c *ctx) (J, error) {
	var req struct{ LinkCode string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	m, err := c.requireRealOrgAdmin()
	if err != nil {
		return nil, err
	}
	invalid := errf(http.StatusUnprocessableEntity, codeInvalidValue, "This link code is not valid or has expired")
	code := strings.TrimSpace(req.LinkCode)
	if code == "" {
		return nil, invalid
	}
	var id, from string
	var created int64
	now := store.Now()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT id, org_a, created FROM org_links WHERE code_hash=? AND state=? AND expires>?`,
			hashToken(code), orgLinkPending, now).Scan(&id, &from, &created)
		if errors.Is(err, sql.ErrNoRows) {
			return invalid
		}
		if err != nil {
			return err
		}
		if from == m.id {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Give this code to the administrator of the other organization")
		}
		if ok, err := orgsLinked(tx, from, m.id); err != nil {
			return err
		} else if ok {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "The two organizations are already linked")
		}
		_, err = tx.Exec(`UPDATE org_links SET org_b=?, state=?, code_hash=NULL, accepted=? WHERE id=?`, m.id, orgLinkActive, now, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The organization that asked sees the link in its own log too.
	s.auditEvent(c, from, "organization.link_accepted", "linkID="+id)
	return J{"Link": orgLinkJSON(s.st.DB, m.id, id, from, m.id, orgLinkActive, created, 0, now)}, nil
}

// removeOrgLink removes a link, or withdraws a request. Removing an active
// link ends what it allowed: the accounts of each organization lose their
// memberships of and pending invitations to the other's shares (each told by
// an event, and the share's activity records it), as if their organizations
// had never been linked. Guests and anything else are untouched.
func (s *Server) removeOrgLink(c *ctx) (J, error) {
	m, err := c.requireRealOrgAdmin()
	if err != nil {
		return nil, err
	}
	id := c.r.PathValue("linkID")
	var a, b string
	var state int
	revoked := 0
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT org_a, org_b, state FROM org_links WHERE id=? AND (org_a=?2 OR org_b=?2)`, id, m.id).Scan(&a, &b, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM org_links WHERE id=?`, id); err != nil {
			return err
		}
		if state != orgLinkActive || a == "" || b == "" {
			return nil
		}
		// Another active link between the same two cannot exist (accept
		// refuses it), so nothing else lets them reach each other now.
		for _, pair := range [][2]string{{a, b}, {b, a}} {
			n, err := revokeAcross(tx, c.userID, pair[0], pair[1])
			if err != nil {
				return err
			}
			revoked += n
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	peer := b
	if peer == m.id {
		peer = a
	}
	if peer != "" {
		s.auditEvent(c, peer, "organization.link_removed", "linkID="+id)
	}
	if revoked > 0 {
		s.auditEvent(c, m.id, "organization.link_access_revoked", "linkID="+id)
		if peer != "" {
			s.auditEvent(c, peer, "organization.link_access_revoked", "linkID="+id)
		}
	}
	return J{}, nil
}

// revokeAcross removes the memberships of and invitations to shares of
// owner's volumes held by accounts of tenant other (not guests: a guest's
// tenant is the organization hosting it). It returns how many it removed.
func revokeAcross(tx *sql.Tx, actor, owner, other string) (int, error) {
	const ofOwner = `share_id IN (SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE v.tenant_id=?1)`
	type row struct{ id, shareID, userID, email string }
	rows, err := tx.Query(`SELECT id, share_id, user_id, email FROM members WHERE `+ofOwner+`
		AND user_id IN (SELECT id FROM users WHERE tenant_id=?2 AND guest_of='')`, owner, other)
	if err != nil {
		return 0, err
	}
	var members []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.shareID, &r.userID, &r.email); err != nil {
			rows.Close()
			return 0, err
		}
		members = append(members, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	notified := map[string]bool{}
	for _, r := range members {
		if _, err := tx.Exec(`DELETE FROM members WHERE id=?`, r.id); err != nil {
			return 0, err
		}
		if err := shareActivity(tx, r.shareID, activity{Action: actShareRemove, Actor: actor, Target: r.userID, Detail: r.email}); err != nil {
			return 0, err
		}
		notified[r.userID] = true
	}
	rows, err = tx.Query(`SELECT DISTINCT invitee_user_id FROM invitations WHERE `+ofOwner+`
		AND invitee_user_id IN (SELECT id FROM users WHERE tenant_id=?2 AND guest_of='')`, owner, other)
	if err != nil {
		return 0, err
	}
	var invitees []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return 0, err
		}
		invitees = append(invitees, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`DELETE FROM invitations WHERE `+ofOwner+`
		AND invitee_user_id IN (SELECT id FROM users WHERE tenant_id=?2 AND guest_of='')`, owner, other)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	for _, u := range invitees {
		notified[u] = true
	}
	for u := range notified {
		if err := addUserEvent(tx, u, userEventShare); err != nil {
			return 0, err
		}
	}
	return len(members) + int(n), nil
}

func (s *Server) sharingPolicyJSON(orgID string) (J, error) {
	p, err := externalSharing(s.st.DB, orgID)
	if err != nil {
		return nil, err
	}
	links, err := publicLinksAllowed(s.st.DB, orgID)
	if err != nil {
		return nil, err
	}
	return J{"ExternalSharing": p, "PublicLinks": boolInt(links)}, nil
}

func (s *Server) getSharingPolicy(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.security_policy.read")
	if err != nil {
		return nil, err
	}
	return s.sharingPolicyJSON(m.id)
}

// putSharingPolicy changes either or both of ExternalSharing (0, 1 or 2)
// and PublicLinks (0 off, 1 on). Turning public links off also closes the
// organization's existing links (activeURLIn) until they are turned on again.
func (s *Server) putSharingPolicy(c *ctx) (J, error) {
	// RemoveOutsideAccess confirms what a stricter ExternalSharing removes:
	// the total from the refusal that listed it (sharing_policy_cut.go).
	var req struct{ ExternalSharing, PublicLinks, RemoveOutsideAccess *int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ExternalSharing == nil && req.PublicLinks == nil {
		return nil, errBadInput
	}
	if req.ExternalSharing != nil && (*req.ExternalSharing < sharingGuestsAndLinked || *req.ExternalSharing > sharingInternalOnly) {
		return nil, errBadInput
	}
	if req.PublicLinks != nil && *req.PublicLinks != 0 && *req.PublicLinks != 1 {
		return nil, errBadInput
	}
	m, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	var removed outsideCounts
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if req.ExternalSharing != nil {
			p := *req.ExternalSharing
			old, err := externalSharing(tx, m.id)
			if err != nil {
				return err
			}
			if p > old {
				if removed, err = tightenSharing(tx, c.userID, m.id, p, req.RemoveOutsideAccess); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE organizations SET external_sharing=? WHERE id=?`, p, m.id); err != nil {
				return err
			}
		}
		if req.PublicLinks != nil {
			if _, err := tx.Exec(`UPDATE organizations SET public_links=? WHERE id=?`, *req.PublicLinks, m.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if removed.total() > 0 {
		s.auditEvent(c, m.id, "organization.outside_access_removed",
			fmt.Sprintf("members=%d invitations=%d external_invitations=%d", removed.Members, removed.Invitations, removed.ExternalInvitations))
	}
	res, err := s.sharingPolicyJSON(m.id)
	if err != nil {
		return nil, err
	}
	res["Removed"] = removed.json()
	return res, nil
}
