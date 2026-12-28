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
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM legal_holds h, volumes v WHERE v.id=? AND h.released=0
		AND ((h.member_user_id='' AND h.org_id IN (v.tenant_id, v.org_id)) OR h.member_user_id=v.user_id)`, volumeID).Scan(&n)
	return n > 0, err
}

// userHeld reports whether a legal hold covers an account.
func userHeld(q querier, userID string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM legal_holds h WHERE h.released=0 AND (h.member_user_id=?1
		OR (h.member_user_id='' AND h.org_id IN (SELECT tenant_id FROM users WHERE id=?1 UNION SELECT org_id FROM org_members WHERE user_id=?1)))`, userID).Scan(&n)
	return n > 0, err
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
	rows, err := s.st.DB.QueryContext(ctx, `SELECT DISTINCT org_id FROM legal_holds WHERE released=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Server) listLegalHolds(c *ctx) (J, error) {
	m, err := c.requireOrgAdminFor("account.data_retention.read")
	if err != nil {
		return nil, err
	}
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT h.id, h.name, h.member_user_id, COALESCE(om.id,''), h.created, h.released, h.released_at
		FROM legal_holds h LEFT JOIN org_members om ON om.user_id=h.member_user_id AND om.org_id=h.org_id AND h.member_user_id<>''
		WHERE h.org_id=? ORDER BY h.released, h.created DESC`, m.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	holds := []J{}
	for rows.Next() {
		var id, name, user, member string
		var created, released, releasedAt int64
		if err := rows.Scan(&id, &name, &user, &member, &created, &released, &releasedAt); err != nil {
			return nil, err
		}
		h := J{"ID": id, "Name": name, "Scope": holdScope(user), "MemberID": nil, "CreateTime": created, "Active": released == 0, "ReleaseTime": nil}
		if user != "" {
			// null once the member has left: Scope still says it is a
			// member's hold, not the organization's.
			h["MemberID"] = nilIfEmpty(member)
		}
		if released != 0 {
			h["ReleaseTime"] = releasedAt
		}
		holds = append(holds, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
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
		var u sql.NullString
		err := s.st.DB.QueryRowContext(c.Context(), `SELECT user_id FROM org_members WHERE id=? AND org_id=?`, *req.MemberID, m.id).Scan(&u)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !u.Valid) {
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
		}
		if err != nil {
			return nil, err
		}
		userID = u.String
	}
	id, now := store.NewID(), store.Now()
	err = s.st.TxContext(store.WithLocks(c.Context(), "holds:"+m.id), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM legal_holds WHERE org_id=? AND released=0`, m.id).Scan(&n); err != nil {
			return err
		}
		if n >= maxActiveHolds {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "An organization can have up to 100 legal holds at once")
		}
		_, err := tx.Exec(`INSERT INTO legal_holds(id, org_id, name, member_user_id, created, created_by) VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			id, m.id, req.Name, userID, now, c.userID)
		return err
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
		res, err := tx.Exec(`UPDATE legal_holds SET released=1, released_at=?, released_by=? WHERE id=? AND org_id=? AND released=0`,
			store.Now(), c.userID, id, m.id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Legal hold not found")
		}
		return tx.QueryRow(`SELECT h.name, h.member_user_id, COALESCE(om.id,'') FROM legal_holds h
			LEFT JOIN org_members om ON om.user_id=h.member_user_id AND om.org_id=h.org_id AND h.member_user_id<>''
			WHERE h.id=?`, id).Scan(&name, &userID, &memberID)
	})
	if err != nil {
		return nil, err
	}
	s.auditEvent(c, m.id, "organization.legal_hold_release", holdAuditTarget(id, name, userID, memberID))
	return J{}, nil
}
