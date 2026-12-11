package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Legal holds and the organization's audit retention (docs/org-holds.md).
//
// A legal hold keeps an organization's data from being destroyed while a
// matter is open: with a hold on the whole organization, or on one member,
// nothing in the volumes it covers can be deleted permanently (emptying the
// trash, deleting from the trash, deleting an old revision, removing a
// device, a photo library or a shared drive), the accounts it covers cannot
// be deleted or removed from the organization, and the organization's
// audit log is not pruned. Moving items to the trash still works, since
// they can be restored. A hold has a name (the matter), is listed until it
// is released, and placing and releasing one are audited; releasing asks
// for the password again.
//
// The server holds encrypted data: a hold keeps the ciphertext and the
// keys, so whoever can decrypt it today still can.
//
// The audit retention lets an organization keep its audit log longer than
// the server's retention (Config.AuditRetention), never shorter.

const (
	maxActiveHolds        = 100
	maxHoldName           = 200
	minAuditRetentionDays = 30
	maxAuditRetentionDays = 3650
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
	s.handle("PUT /core/v4/organizations/audit-retention", true, s.setAuditRetention)
}

func (s *Server) serverAuditRetentionDays() int64 {
	keep := retention(s.cfg.AuditRetention, DefaultAuditRetention)
	if keep < 0 {
		return -1
	}
	return int64(keep / (24 * time.Hour))
}

func (s *Server) listLegalHolds(c *ctx) (J, error) {
	m, err := c.requireOrgAdmin()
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
		h := J{"ID": id, "Name": name, "MemberID": nil, "CreateTime": created, "Active": released == 0, "ReleaseTime": nil}
		if user != "" {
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
	var days int64
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT audit_retention_days FROM organizations WHERE id=?`, m.id).Scan(&days); err != nil {
		return nil, err
	}
	return J{"LegalHolds": holds, "AuditRetentionDays": days, "ServerAuditRetentionDays": s.serverAuditRetentionDays()}, nil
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
		_, err := tx.Exec(`INSERT OR IGNORE INTO legal_holds(id, org_id, name, member_user_id, created, created_by) VALUES(?,?,?,?,?,?)`,
			id, m.id, req.Name, userID, now, c.userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"LegalHold": J{"ID": id, "Name": req.Name, "MemberID": nilIfEmpty(derefOr(req.MemberID)), "CreateTime": now, "Active": true, "ReleaseTime": nil}}, nil
}

func derefOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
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
	res, err := s.st.DB.ExecContext(c.Context(), `UPDATE legal_holds SET released=1, released_at=?, released_by=? WHERE id=? AND org_id=? AND released=0`,
		store.Now(), c.userID, c.r.PathValue("holdID"), m.id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Legal hold not found")
	}
	return J{}, nil
}

func (s *Server) setAuditRetention(c *ctx) (J, error) {
	var req struct{ Days *int64 }
	if err := c.body(&req); err != nil || req.Days == nil {
		return nil, errBadInput
	}
	d := *req.Days
	if d != 0 && (d < minAuditRetentionDays || d > maxAuditRetentionDays) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Audit retention is 30 to 3650 days, or 0 for the server's")
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	if _, err := s.st.DB.ExecContext(c.Context(), `UPDATE organizations SET audit_retention_days=? WHERE id=?`, d, m.id); err != nil {
		return nil, err
	}
	return J{"AuditRetentionDays": d, "ServerAuditRetentionDays": s.serverAuditRetentionDays()}, nil
}

// pruneAuditEvents deletes audit events older than their retention: the
// server's, an organization's own where longer, and never those of an
// organization under a legal hold.
func (s *Server) pruneAuditEvents(ctx context.Context) (int64, error) {
	keep := retention(s.cfg.AuditRetention, DefaultAuditRetention)
	if keep < 0 {
		return 0, nil
	}
	serverDays := int64(keep / (24 * time.Hour))
	// The organizations that keep theirs longer: held ones, and those
	// with a retention beyond the server's.
	type special struct {
		tenant string
		days   int64 // -1: keep everything
	}
	var specials []special
	rows, err := s.st.DB.QueryContext(ctx, `SELECT id, audit_retention_days, (SELECT COUNT(*) FROM legal_holds h WHERE h.org_id=organizations.id AND h.released=0)
		FROM organizations WHERE audit_retention_days > ? OR id IN (SELECT org_id FROM legal_holds WHERE released=0)`, serverDays)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var sp special
		var holds int
		if err := rows.Scan(&sp.tenant, &sp.days, &holds); err != nil {
			rows.Close()
			return 0, err
		}
		if holds > 0 {
			sp.days = -1
		}
		specials = append(specials, sp)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	except := ""
	args := []any{s.now().Add(-keep).Unix()}
	if len(specials) > 0 {
		except = ` AND tenant_id NOT IN (` + strings.Repeat("?,", len(specials)-1) + `?)`
		for _, sp := range specials {
			args = append(args, sp.tenant)
		}
	}
	total, err := s.pruneWhere(ctx, `time < ?`+except, args...)
	if err != nil {
		return total, err
	}
	for _, sp := range specials {
		if sp.days < 0 {
			continue
		}
		n, err := s.pruneWhere(ctx, `time < ? AND tenant_id = ?`, s.now().Add(-time.Duration(sp.days)*24*time.Hour).Unix(), sp.tenant)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// pruneWhere deletes audit events matching cond, in batches.
func (s *Server) pruneWhere(ctx context.Context, cond string, args ...any) (int64, error) {
	var total int64
	for {
		res, err := s.st.DB.ExecContext(ctx, `DELETE FROM audit_events WHERE id IN (SELECT id FROM audit_events WHERE `+cond+` ORDER BY id LIMIT ?)`,
			append(args, pruneBatch)...)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < pruneBatch {
			return total, nil
		}
	}
}
