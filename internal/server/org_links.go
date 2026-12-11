package server

import (
	"context"
	"database/sql"
	"errors"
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

// checkDirectShare decides whether the caller may invite the account
// inviteeID directly to a share. Within a tenant it always may; across
// tenants the account must be reachable and both sides' policies must allow
// it. A refusal is recorded in the caller's organization's audit log.
func (s *Server) checkDirectShare(c *ctx, q querier, inviteeID, shareID string) error {
	from := c.tenantID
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
// account or, between personal accounts, an account of their own).
func (s *Server) checkGuestShare(c *ctx, q querier, shareID string) error {
	if isGuest, err := guestHost(q, c.userID); err != nil {
		return err
	} else if isGuest != "" {
		return errGuestReadOnly
	}
	p, err := externalSharing(q, c.tenantID)
	if err != nil {
		return err
	}
	switch p {
	case sharingInternalOnly:
		return refuse(c.tenantID, "drive.share_outside_refused", "shareID="+shareID, errSharingOff)
	case sharingLinkedOnly:
		return refuse(c.tenantID, "drive.share_outside_refused", "shareID="+shareID, errSharingLinkedOnly)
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

func (s *Server) removeOrgLink(c *ctx) (J, error) {
	m, err := c.requireRealOrgAdmin()
	if err != nil {
		return nil, err
	}
	id := c.r.PathValue("linkID")
	var a, b string
	err = s.st.DB.QueryRowContext(c.Context(), `SELECT org_a, org_b FROM org_links WHERE id=? AND (org_a=?2 OR org_b=?2)`, id, m.id).Scan(&a, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.st.DB.ExecContext(c.Context(), `DELETE FROM org_links WHERE id=?`, id); err != nil {
		return nil, err
	}
	peer := b
	if peer == m.id {
		peer = a
	}
	if peer != "" {
		s.auditEvent(c, peer, "organization.link_removed", "linkID="+id)
	}
	return J{}, nil
}

func (s *Server) getSharingPolicy(c *ctx) (J, error) {
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	p, err := externalSharing(s.st.DB, m.id)
	if err != nil {
		return nil, err
	}
	return J{"ExternalSharing": p}, nil
}

func (s *Server) putSharingPolicy(c *ctx) (J, error) {
	var req struct{ ExternalSharing *int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.ExternalSharing == nil || *req.ExternalSharing < sharingGuestsAndLinked || *req.ExternalSharing > sharingInternalOnly {
		return nil, errBadInput
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	if _, err := s.st.DB.ExecContext(c.Context(), `UPDATE organizations SET external_sharing=? WHERE id=?`, *req.ExternalSharing, m.id); err != nil {
		return nil, err
	}
	return J{"ExternalSharing": *req.ExternalSharing}, nil
}
