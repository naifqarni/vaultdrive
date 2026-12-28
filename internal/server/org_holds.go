package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Legal holds (docs/org-holds.md).
//
// A legal hold keeps an organization's data from being destroyed while a
// matter is open: with a hold on the whole organization, or on one member,
// nothing in the volumes it covers can be deleted permanently (emptying the
// trash, deleting from the trash, deleting an old revision, removing a
// device, a photo library or a shared drive), the accounts it covers cannot
// be deleted or removed from the organization, and the organization's
// audit log is kept whole (auditRetentionOverrides reports it as kept
// forever, whatever retention the organization chose). Moving items to the trash still works, since
// they can be restored. A hold has a name (the matter), is listed until it
// is released, and placing and releasing one are audited; releasing asks
// for the password again.
//
// The server holds encrypted data: a hold keeps the ciphertext and the
// keys, so whoever can decrypt it today still can.

const (
	maxActiveHolds = 100
	maxHoldName    = 200
)

var errUnderHold = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"This is under a legal hold of your organization and cannot be deleted permanently")

// volumeHeld reports whether a legal hold covers a volume: one on the whole
// organization the volume belongs to, or one on its owner.
func volumeHeld(q querier, volumeID string) (bool, error) {
	return store.VolumeHeld(context.TODO(), q, volumeID)
}

// userHeld reports whether a legal hold covers an account.
func userHeld(q querier, userID string) (bool, error) {
	return store.UserHeld(context.TODO(), q, userID)
}

func refuseIfVolumeHeld(q querier, volumeID string) error {
	held, err := volumeHeld(q, volumeID)
	if err != nil {
		return err
	}
	if held {
		return errUnderHold
	}
	return nil
}

func refuseIfUserHeld(q querier, userID string) error {
	held, err := userHeld(q, userID)
	if err != nil {
		return err
	}
	if held {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This account is under a legal hold of its organization and cannot be deleted or removed")
	}
	return nil
}

func (s *Server) orgHoldRoutes() {
	s.handle("GET /core/v4/organizations/legal-holds", true, s.listLegalHolds)
	s.handle("POST /core/v4/organizations/legal-holds", true, s.placeLegalHold)
	s.handle("DELETE /core/v4/organizations/legal-holds/{holdID}", true, s.releaseLegalHold)
}

// heldOrganizations lists the organizations under an active legal hold,
// on the whole organization or on one of its members: retention keeps all
// of their audit log (auditRetentionOverrides).
func (s *Server) heldOrganizations(ctx context.Context) ([]string, error) {
	return store.HeldOrganizations(ctx, s.st.DB)
}

func (s *Server) listLegalHolds(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.data_retention.read")
	if err != nil {
		return nil, err
	}
	list, err := store.OrgLegalHolds(c.Context(), s.st.DB, m.id)
	if err != nil {
		return nil, err
	}
	holds := []J{}
	for _, l := range list {
		h := J{"ID": l.ID, "Name": l.Name, "Scope": holdScope(l.MemberUserID), "MemberID": nil, "CreateTime": l.Created, "Active": !l.Released, "ReleaseTime": nil}
		if l.MemberUserID != "" {
			// null once the member has left: Scope still says it is a
			// member's hold, not the organization's.
			h["MemberID"] = nilIfEmpty(l.MemberID)
		}
		if l.Released {
			h["ReleaseTime"] = l.ReleasedAt
		}
		holds = append(holds, h)
	}
	return J{"LegalHolds": holds}, nil
}

func (s *Server) placeLegalHold(c *ctx) (J, error) {
	var req struct {
		Name     string
		MemberID *string
	}
	if err := c.body(&req); err != nil {
		return nil, errBadInput
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > maxHoldName {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "A legal hold needs a name of up to 200 characters")
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	userID := ""
	if req.MemberID != nil && *req.MemberID != "" {
		u, err := store.OrgMemberUserID(c.Context(), s.st.DB, m.id, *req.MemberID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !u.Valid) {
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
		}
		if err != nil {
			return nil, err
		}
		userID = u.String
	}
	id, now := store.NewID(), store.Now()
	err = s.st.TxContext(store.WithLocks(c.Context(), "holds:"+m.id), func(tx *sql.Tx) error {
		n, err := store.ActiveHoldCount(c.Context(), tx, m.id)
		if err != nil {
			return err
		}
		if n >= maxActiveHolds {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "An organization can have up to 100 legal holds at once")
		}
		return store.PlaceLegalHold(c.Context(), tx, id, m.id, req.Name, userID, now, c.userID)
	})
	if err != nil {
		return nil, err
	}
	memberID := ""
	if userID != "" {
		memberID = *req.MemberID
	}
	s.auditEvent(c, m.id, "organization.legal_hold_place", holdAuditTarget(id, req.Name, userID, memberID))
	return J{"LegalHold": J{"ID": id, "Name": req.Name, "Scope": holdScope(userID), "MemberID": nilIfEmpty(memberID), "CreateTime": now, "Active": true, "ReleaseTime": nil}}, nil
}

// holdScope says what a hold covers: "member" for one member's account
// (member_user_id), "organization" for the whole organization.
func holdScope(memberUserID string) string {
	if memberUserID != "" {
		return "member"
	}
	return "organization"
}

// holdAuditTarget is the detail of a hold's audit event: its ID, scope,
// the member it covers (by member ID, or by user ID once the member has
// left) and its name, quoted, last.
func holdAuditTarget(id, name, userID, memberID string) string {
	t := "holdID=" + id + ",scope=" + holdScope(userID)
	switch {
	case memberID != "":
		t += ",memberID=" + memberID
	case userID != "":
		t += ",userID=" + userID
	}
	return t + ",name=" + strconv.Quote(name)
}

func (s *Server) releaseLegalHold(c *ctx) (J, error) {
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var proof srpProof
	if c.r.ContentLength != 0 {
		_ = c.body(&proof)
	}
	if err := c.requirePasswordScope(proof); err != nil {
		return nil, err
	}
	id := c.r.PathValue("holdID")
	var name, userID, memberID string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		h, err := store.ReleaseLegalHold(c.Context(), tx, id, m.id, store.Now(), c.userID)
		if errors.Is(err, store.ErrNotFound) {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Legal hold not found")
		}
		name, userID, memberID = h.Name, h.MemberUserID, h.MemberID
		return err
	})
	if err != nil {
		return nil, err
	}
	s.auditEvent(c, m.id, "organization.legal_hold_release", holdAuditTarget(id, name, userID, memberID))
	return J{}, nil
}
