package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Organization administration beyond creating members (multi-user, part 3):
//
//   - Invitations: an admin invites an account that already exists on this
//     server, by its address. The invitee sees the invitation in their own
//     account settings (nothing is emailed) and accepts or rejects it. On
//     accepting they join with their own keys, as a private member, and their
//     own empty organization goes away. Removing them later only takes them
//     out of the organization.
//   - Unprivatization: an admin asks a private member to let the
//     organization manage their keys. The member's client accepts by
//     sending their user keys locked with a token encrypted to the
//     organization key; the admin's client then finishes the job. Privatize
//     is the reverse: the organization's copies of a member's keys go away.
//   - Signing in as a member ("access account"), for members whose keys the
//     organization manages.
//   - Requiring two-factor authentication, the organization logo, and the
//     setting that lets members change their password without an admin.
//   - Moving a legacy (password-locked) organization key to the passwordless
//     format, and migrating member address keys to token-based keys.
//
// Reminder emails to members without two-factor authentication or without a
// recovery method are in org_remind.go.

const (
	unprivPending = 1
	unprivReady   = 2

	maxLogoBytes = 1 << 20
)

func (s *Server) orgAdminRoutes() {
	// Invitations, admin side.
	s.handle("POST /core/v4/members/invitations", true, s.inviteMember)
	// Invitations, invitee side.
	s.handle("GET /core/v4/users/invitations", true, s.listUserInvitations)
	s.handle("GET /core/v4/users/invitations/{id}", true, s.getUserInvitation)
	s.handle("POST /core/v4/users/invitations/{id}/accept", true, s.acceptUserInvitation)
	s.handle("POST /core/v4/users/invitations/{id}/reject", true, s.rejectUserInvitation)

	// Unprivatization and privatization.
	s.handle("GET /core/v4/members/me/unprivatize", true, s.getOwnUnprivatization)
	s.handle("POST /core/v4/members/me/unprivatize", true, s.acceptUnprivatization)
	s.handle("DELETE /core/v4/members/me/unprivatize", true, s.rejectUnprivatization)
	s.handle("POST /core/v4/members/{id}/unprivatize", true, s.requestUnprivatization)
	s.handle("DELETE /core/v4/members/{id}/unprivatize", true, s.cancelUnprivatization)
	s.handle("POST /core/v4/members/{id}/keys/unprivatize", true, s.unprivatizeMemberKeys)

	// Signing in as a member.
	s.handle("POST /core/v4/members/{id}/auth", true, s.authAsMember)

	// Members search (groups use it to pick members) and SCIM demotions.
	s.handle("GET /core/v4/members/search/summary", true, s.searchMembersSummary)
	s.handle("POST /core/v4/members/org-key-demotions", true, s.orgKeyDemotions)

	// Organization settings.
	s.handle("PUT /core/v4/organizations/require2fa", true, s.setRequire2FA(true))
	s.handle("DELETE /core/v4/organizations/require2fa", true, s.setRequire2FA(false))
	s.handle("PUT /core/v4/organizations/settings/admin-optional-for-password-change", true, s.setAdminOptionalForPasswordChange)
	s.handle("POST /core/v4/organizations/settings/logo", true, s.setOrganizationLogo)
	s.handle("DELETE /core/v4/organizations/settings/logo", true, s.deleteOrganizationLogo)
	s.handleRaw("GET /core/v4/organizations/logo/{logoId}", s.authenticate, s.getOrganizationLogo)

	// Key format migrations.
	s.handle("POST /core/v4/organizations/keys/migrate", true, s.setOrganizationKeys)
	s.handle("POST /members/{id}/keys/migrate", true, s.migrateMemberAddressKeys)

	// Reminder emails (org_remind.go).
	s.remindRoutes()
	s.handle("POST /core/v4/members/{id}/unprivatize/resend", true, s.resendJoinLink)
}

// ---- Invitations ----

// errNotInvitable answers every invitation an organization cannot send
// for a reason that lies outside it: no account has the address, the
// account is a guest of some organization, or it belongs to an
// organization with other users. One answer for all three, so that an
// administrator cannot use the invitation form to learn who is in another
// organization.
var errNotInvitable = errf(http.StatusUnprocessableEntity, codeNotExists,
	"This address can't be invited. Only accounts on this server that are not in another organization can be invited")

// userByEmail finds the account that owns an address on this server. Guest
// addresses ("guest:<organization>:<email>") are not addresses of their
// own: they exist only for the organization that invited the guest.
func userByEmail(q querier, email string) (string, error) {
	var uid string
	err := q.QueryRow(`SELECT a.user_id FROM addresses a JOIN users u ON u.id=a.user_id
		WHERE lower(a.email)=lower(?) AND a.email COLLATE "C" NOT ILIKE 'guest:%' AND u.guest_of=''`, strings.TrimSpace(email)).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotInvitable
	}
	return uid, err
}

// joinableOrg reports whether a user may leave their current organization
// for another one: they only own an organization nobody else is in. A guest
// belongs to the organization that invited them and joins no other.
func (s *Server) joinableOrg(q querier, userID string) (orgMembership, bool, error) {
	if host, err := guestHost(q, userID); err != nil || host != "" {
		return orgMembership{}, false, err
	}
	m, err := s.orgOf(q, userID)
	if err != nil {
		return m, false, err
	}
	var others int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND id<>?`, m.id, m.memberID).Scan(&others); err != nil {
		return m, false, err
	}
	return m, m.owner && others == 0, nil
}

func (s *Server) inviteMember(c *ctx) (J, error) {
	var req struct {
		Email                            string
		MaxSpace, MaxVPN, MaxAI, MaxLumo int64
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, err := c.requireOrgAdminFor("account.user.create")
	if err != nil {
		return nil, err
	}
	email := strings.TrimSpace(req.Email)
	if email == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid email address")
	}
	memberID := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// What depends only on this organization is checked first, and
		// everything about the account (does it exist, is it free to join)
		// gets one answer, errNotInvitable: the order of the checks must
		// not tell one case from another either.
		if err := s.checkOrgCapacity(tx, org.id, req.MaxSpace, ""); err != nil {
			return err
		}
		uid, err := userByEmail(tx, email)
		if err != nil {
			return err
		}
		if uid == c.userID {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot invite yourself")
		}
		var dup int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND (user_id=? OR lower(invite_email)=lower(?))`, org.id, uid, email).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "That account is already a member or invited")
		}
		if _, ok, err := s.joinableOrg(tx, uid); err != nil {
			return err
		} else if !ok {
			return errNotInvitable
		}
		if _, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,invite_email,invite_max_space,created)
			VALUES(?,?,NULL,?,1,?,0,?,?,?,?,?,?)`, memberID, org.id, memberRoleMember, memberStateInvited,
			max(req.MaxVPN, 0), max(req.MaxAI, 0), max(req.MaxLumo, 0), email, req.MaxSpace, store.Now()); err != nil {
			return err
		}
		if err := addUserEvent(tx, uid, userEventOrg); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.getMember(c.withPath("id", memberID))
}

func (s *Server) editMemberInvitation(c *ctx) (J, error) {
	var req struct{ MaxSpace, MaxVPN int64 }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if r.userID.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The invitation was already accepted")
		}
		if err := s.checkOrgCapacity(tx, org.id, req.MaxSpace, r.id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE org_members SET invite_max_space=?, max_vpn=? WHERE id=?`, req.MaxSpace, max(req.MaxVPN, 0), r.id)
		return err
	})
}

type invitationRow struct {
	id, orgID, orgName string
	maxSpace           int64
}

// pendingInvitations lists the invitations sent to any of a user's
// addresses.
func (s *Server) pendingInvitations(q querier, userID, id string) ([]invitationRow, error) {
	query := `SELECT m.id, m.org_id, o.name, COALESCE(m.invite_max_space,0) FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id IS NULL AND m.state=? AND lower(m.invite_email) IN (SELECT lower(email) FROM addresses WHERE user_id=?)`
	args := []any{memberStateInvited, userID}
	if id != "" {
		query += ` AND m.id=?`
		args = append(args, id)
	}
	rows, err := q.Query(query+` ORDER BY m.created`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []invitationRow
	for rows.Next() {
		var r invitationRow
		if err := rows.Scan(&r.id, &r.orgID, &r.orgName, &r.maxSpace); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Server) invitationJSON(q querier, userID string, r invitationRow) (J, error) {
	var inviter string
	q.QueryRow(`SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id WHERE m.org_id=? AND m.owner=1 ORDER BY a.ord LIMIT 1`, r.orgID).Scan(&inviter)
	_, joinable, err := s.joinableOrg(q, userID)
	if err != nil {
		return nil, err
	}
	return J{
		"ID": r.id, "InviterEmail": inviter, "MaxSpace": r.maxSpace, "OrganizationName": r.orgName,
		"Validation": J{
			"Valid": joinable, "IsLifetimeAccount": false, "HasSubscription": false, "HasOrgWithMembers": !joinable,
			"HasCustomDomains": false, "ExceedsMaxSpace": false, "ExceedsAddresses": false, "HasUnpaidInvoice": false,
			"ExceedsMaxAcceptedInvitations": false, "IsExternalUser": false,
		},
	}, nil
}

func (s *Server) listUserInvitations(c *ctx) (J, error) {
	if !s.planEnabled() {
		return J{"UserInvitations": []J{}}, nil
	}
	rows, err := s.pendingInvitations(c.db(), c.userID, "")
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, r := range rows {
		j, err := s.invitationJSON(c.db(), c.userID, r)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"UserInvitations": out}, nil
}

func (s *Server) oneInvitation(q querier, c *ctx) (invitationRow, error) {
	if !s.planEnabled() {
		return invitationRow{}, errNotFound
	}
	rows, err := s.pendingInvitations(q, c.userID, c.r.PathValue("id"))
	if err != nil {
		return invitationRow{}, err
	}
	if len(rows) == 0 {
		return invitationRow{}, errf(http.StatusUnprocessableEntity, codeNotExists, "Invitation not found")
	}
	return rows[0], nil
}

func (s *Server) getUserInvitation(c *ctx) (J, error) {
	r, err := s.oneInvitation(c.db(), c)
	if err != nil {
		return nil, err
	}
	j, err := s.invitationJSON(c.db(), c.userID, r)
	if err != nil {
		return nil, err
	}
	return J{"UserInvitation": j}, nil
}

func (s *Server) acceptUserInvitation(c *ctx) (J, error) {
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		inv, err := s.oneInvitation(tx, c)
		if err != nil {
			return err
		}
		own, ok, err := s.joinableOrg(tx, c.userID)
		if err != nil {
			return err
		}
		if !ok {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Remove the users of your own organization before joining another one")
		}
		// Shared drives belong to the organization, not to the account, and
		// the organization is about to go: they would be left without one,
		// while the tenant triggers moved them into the organization joined.
		var drives int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM volumes WHERE org_id=? AND state=1`, own.id).Scan(&drives); err != nil {
			return err
		}
		if drives > 0 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Delete your organization's shared drives before joining another organization")
		}
		// The account's own organization had nobody else in it: it goes.
		if _, err := tx.Exec(`DELETE FROM org_role_assignments WHERE member_id=?`, own.memberID); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM org_members WHERE org_id=?`, `DELETE FROM organizations WHERE id=?`} {
			if _, err := tx.Exec(q, own.id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE org_members SET user_id=?, state=?, private=1, invite_email=NULL WHERE id=?`, c.userID, memberStateEnabled, inv.id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET max_space=? WHERE id=?`, inv.maxSpace, c.userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO org_invited_members(member_id) VALUES(?) ON CONFLICT DO NOTHING`, inv.id); err != nil {
			return err
		}
		if err := addUserEvent(tx, c.userID, userEventUser); err != nil {
			return err
		}
		return s.notifyOrg(tx, inv.orgID)
	})
	if err != nil {
		return nil, err
	}
	// The caller's tenant is now the organization joined.
	tenantMoved(c.db())
	return J{}, nil
}

func (s *Server) rejectUserInvitation(c *ctx) (J, error) {
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		inv, err := s.oneInvitation(tx, c)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM org_members WHERE id=?`, inv.id); err != nil {
			return err
		}
		return s.notifyOrg(tx, inv.orgID)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// joinedByInvitation reports whether a member joined with an account of
// their own.
func joinedByInvitation(q querier, memberID string) bool {
	var n int
	q.QueryRow(`SELECT COUNT(*) FROM org_invited_members WHERE member_id=?`, memberID).Scan(&n)
	return n > 0
}

// ---- Unprivatization ----

type unprivRow struct {
	state                         int
	adminEmail, invitationEmail   string
	invitationData, invitationSig sql.NullString
	privateKeys, activationToken  sql.NullString
	privateIntent                 bool
}

func getUnpriv(q querier, memberID string) (unprivRow, bool, error) {
	var u unprivRow
	err := q.QueryRow(`SELECT state, admin_email, invitation_email, invitation_data, invitation_signature, private_keys, activation_token, private_intent
		FROM org_unprivatizations WHERE member_id=?`, memberID).
		Scan(&u.state, &u.adminEmail, &u.invitationEmail, &u.invitationData, &u.invitationSig, &u.privateKeys, &u.activationToken, &u.privateIntent)
	if errors.Is(err, sql.ErrNoRows) {
		return u, false, nil
	}
	return u, err == nil, err
}

// unprivatizationJSON is Member.Unprivatization, as admins see it.
func unprivatizationJSON(q querier, memberID string) any {
	u, ok, err := getUnpriv(q, memberID)
	if err != nil || !ok {
		return nil
	}
	var keys any
	if u.privateKeys.Valid {
		var list []string
		json.Unmarshal([]byte(u.privateKeys.String), &list)
		keys = list
	}
	return J{
		"State": u.state, "PrivateKeys": keys, "ActivationToken": nullString(u.activationToken), "PrivateIntent": u.privateIntent,
		"InvitationData": nullString(u.invitationData), "InvitationSignature": nullString(u.invitationSig),
		"InvitationEmail": u.invitationEmail,
	}
}

func nullString(v sql.NullString) any {
	if !v.Valid {
		return nil
	}
	return v.String
}

// primaryEmail is the first address of a user.
func primaryEmail(q querier, userID string) string {
	var email string
	q.QueryRow(`SELECT email FROM addresses WHERE user_id=? ORDER BY ord LIMIT 1`, userID).Scan(&email)
	return publicEmail(email)
}

// requestUnprivatization: an admin asks a private member to let the
// organization manage their keys. InvitationData is signed by the admin's
// address key; the member's client checks it.
func (s *Server) requestUnprivatization(c *ctx) (J, error) {
	var req struct{ InvitationData, InvitationSignature string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.InvitationData == "" || req.InvitationSignature == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The request needs signed invitation data")
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if !r.userID.Valid || r.private == 0 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only private users can be asked to let the organization manage their keys")
		}
		var hasKey int
		tx.QueryRow(`SELECT private_key IS NOT NULL FROM organizations WHERE id=?`, org.id).Scan(&hasKey)
		if hasKey == 0 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up the organization key first")
		}
		_, err := tx.Exec(`INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,invitation_data,invitation_signature,created)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(member_id) DO UPDATE SET state=excluded.state, admin_email=excluded.admin_email,
			invitation_email=excluded.invitation_email, invitation_data=excluded.invitation_data, invitation_signature=excluded.invitation_signature,
			private_keys=NULL, activation_token=NULL, created=excluded.created`,
			r.id, unprivPending, primaryEmail(tx, c.userID), primaryEmail(tx, r.userID.String), req.InvitationData, req.InvitationSignature, store.Now())
		return err
	})
}

func (s *Server) cancelUnprivatization(c *ctx) (J, error) {
	return s.updateOrgMember(c, func(tx *sql.Tx, _ orgMembership, r memberRow) error {
		if _, err := tx.Exec(`DELETE FROM org_unprivatizations WHERE member_id=?`, r.id); err != nil {
			return err
		}
		// A managed invitation or sign-in through the identity provider
		// whose copy the organization never took: with the request gone,
		// nothing would give it one, so the member's keys are their own.
		if !r.userID.Valid || r.private == 1 {
			return nil
		}
		res, err := tx.Exec(`UPDATE org_members SET private=1 WHERE id=? AND private=0 AND NOT EXISTS
			(SELECT 1 FROM user_keys k JOIN org_member_keys mk ON mk.key_id=k.id WHERE k.user_id=?)`, r.id, r.userID.String)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		// As when a member is made private: nobody stays signed in as them.
		return endAdminSessionsOf(tx, r.userID.String)
	})
}

// ownUnpriv returns the caller's membership and pending request.
func (s *Server) ownUnpriv(c *ctx) (orgMembership, unprivRow, error) {
	if !s.planEnabled() {
		return orgMembership{}, unprivRow{}, errNotFound
	}
	m, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return m, unprivRow{}, err
	}
	u, ok, err := getUnpriv(c.db(), m.memberID)
	if err == nil && !ok {
		err = errf(http.StatusUnprocessableEntity, codeNotExists, "No request to manage your keys")
	}
	return m, u, err
}

func (s *Server) getOwnUnprivatization(c *ctx) (J, error) {
	m, u, err := s.ownUnpriv(c)
	if err != nil {
		return nil, err
	}
	if u.privateIntent {
		// A private invitation: nothing for the user's app to check or give.
		return J{
			"State": u.state, "InvitationData": nil, "InvitationSignature": nil, "InvitationEmail": u.invitationEmail,
			"AdminEmail": u.adminEmail, "OrgKeyFingerprintSignature": nil, "OrgPublicKey": nil, "PrivateIntent": true,
		}, nil
	}
	var orgKey, fpSig sql.NullString
	c.db().QueryRow(`SELECT private_key, fingerprint_signature FROM organizations WHERE id=?`, m.id).Scan(&orgKey, &fpSig)
	var pub any
	if orgKey.Valid {
		if p, err := armoredPublicKey(orgKey.String); err == nil {
			pub = p
		}
	}
	return J{
		"State": u.state, "InvitationData": nullString(u.invitationData), "InvitationSignature": nullString(u.invitationSig),
		"InvitationEmail": u.invitationEmail, "AdminEmail": u.adminEmail, "OrgKeyFingerprintSignature": nullString(fpSig),
		"OrgPublicKey": pub, "PrivateIntent": false,
	}, nil
}

// acceptUnprivatization: the member's client sends their user keys locked
// with a fresh token, and that token encrypted to the organization key.
func (s *Server) acceptUnprivatization(c *ctx) (J, error) {
	var req struct {
		OrgUserKeys        []string
		OrgActivationToken string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	m, u, err := s.ownUnpriv(c)
	if err != nil {
		return nil, err
	}
	if u.state != unprivPending {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The request was already answered")
	}
	if len(req.OrgUserKeys) == 0 || req.OrgActivationToken == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Keys and an activation token are required")
	}
	for _, k := range req.OrgUserKeys {
		if err := s.ownUserKey(c.userID, k); err != nil {
			return nil, err
		}
	}
	keys, _ := json.Marshal(req.OrgUserKeys)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// One copy of each user key: the administrator's browser can only
		// give the organization the keys it gets here, and it must have
		// all of them (unprivatizeMemberKeys).
		ids := map[string]bool{}
		for _, k := range req.OrgUserKeys {
			key, err := parseLockedKey(k)
			if err != nil {
				return err
			}
			id, err := s.userKeyByFingerprint(tx, c.userID, key.GetFingerprint())
			if err != nil {
				return err
			}
			ids[id] = true
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=? AND active=1`, c.userID).Scan(&n); err != nil {
			return err
		}
		if len(ids) != n {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Every user key must be included")
		}
		if _, err := tx.Exec(`UPDATE org_unprivatizations SET state=?, private_keys=?, activation_token=? WHERE member_id=?`,
			unprivReady, string(keys), req.OrgActivationToken, m.memberID); err != nil {
			return err
		}
		return s.notifyOrg(tx, m.id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// ownUserKey checks that a locked private key is one of the user's keys.
func (s *Server) ownUserKey(userID, armored string) error {
	k, err := parseLockedKey(armored)
	if err != nil {
		return err
	}
	if _, err := s.userKeyByFingerprint(s.st.DB, userID, k.GetFingerprint()); err != nil {
		return err
	}
	return nil
}

func (s *Server) userKeyByFingerprint(q querier, userID, fingerprint string) (string, error) {
	rows, err := q.Query(`SELECT id, private_key FROM user_keys WHERE user_id=? AND active=1`, userID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id, pk string
		if err := rows.Scan(&id, &pk); err != nil {
			return "", err
		}
		if k, err := crypto.NewKeyFromArmored(pk); err == nil && k.GetFingerprint() == fingerprint {
			return id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "The key is not one of the account's keys")
}

func (s *Server) rejectUnprivatization(c *ctx) (J, error) {
	m, _, err := s.ownUnpriv(c)
	if err != nil {
		return nil, err
	}
	// A member the organization already manages (a managed invitation, or
	// a sign-in through the identity provider) is not being asked: the
	// request carries the organization's copy of their keys to an
	// administrator, and without it nobody could ever reset their password.
	// Proton's apps offer no way to decline one.
	if m.private == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your organization manages your account keys")
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM org_unprivatizations WHERE member_id=? AND member_id IN
			(SELECT id FROM org_members WHERE id=? AND private=1)`, m.memberID, m.memberID); err != nil {
			return err
		}
		return s.notifyOrg(tx, m.id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// unprivatizeMemberKeys: the admin's client, having decrypted the member's
// keys with the activation token, stores the organization's copies: the
// user keys locked with a token encrypted to the organization key, and a
// key packet for each address key token, which the server adds to it.
func (s *Server) unprivatizeMemberKeys(c *ctx) (J, error) {
	var req struct {
		UserKeys    []struct{ OrgPrivateKey, OrgToken string }
		AddressKeys []struct {
			AddressKeyID, OrgSignature, OrgTokenKeyPacket string
		}
		OrganizationKeyActivation *orgKeyToken
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.UserKeys) == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The user keys are required")
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if !r.userID.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user's keys are already managed by the organization")
		}
		u, ok, err := getUnpriv(tx, r.id)
		if err != nil {
			return err
		}
		// A member who joined through the identity provider, or by an
		// invitation that let the organization manage their keys, is not
		// private, but their copy for the organization still waits here
		// for an administrator's browser to take it (finishSSOJoin).
		if r.private == 0 && (!ok || u.state != unprivReady) {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user's keys are already managed by the organization")
		}
		if !ok || u.state != unprivReady {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user has not accepted to let the organization manage their keys")
		}
		uid := r.userID.String
		for _, k := range req.UserKeys {
			key, err := parseLockedKey(k.OrgPrivateKey)
			if err != nil {
				return err
			}
			if k.OrgToken == "" {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Each user key needs an organization token")
			}
			id, err := s.userKeyByFingerprint(tx, uid, key.GetFingerprint())
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO org_member_keys(key_id, org_private_key, org_token) VALUES(?,?,?)
				ON CONFLICT(key_id) DO UPDATE SET org_private_key=excluded.org_private_key, org_token=excluded.org_token`, id, k.OrgPrivateKey, k.OrgToken); err != nil {
				return err
			}
		}
		for _, k := range req.AddressKeys {
			var token sql.NullString
			err := tx.QueryRow(`SELECT k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE k.id=? AND a.user_id=?`, k.AddressKeyID, uid).Scan(&token)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && !token.Valid) {
				return errf(http.StatusUnprocessableEntity, codeNotExists, "Address key not found")
			}
			if err != nil {
				return err
			}
			joined, err := addKeyPacket(token.String, k.OrgTokenKeyPacket)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE address_keys SET token=? WHERE id=?`, joined, k.AddressKeyID); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO org_address_keys(key_id, org_signature) VALUES(?,?) ON CONFLICT(key_id) DO UPDATE SET org_signature=excluded.org_signature`,
				k.AddressKeyID, k.OrgSignature); err != nil {
				return err
			}
		}
		if a := req.OrganizationKeyActivation; a != nil && r.role == memberRoleAdmin {
			var token string
			if err := tx.QueryRow(`SELECT token FROM organizations WHERE id=? AND token IS NOT NULL`, org.id).Scan(&token); err != nil {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The organization key is not passwordless")
			}
			data, err := tokenDataPacket(token)
			if err != nil {
				return err
			}
			a.MemberID = r.id
			if err := s.storeAdminToken(tx, org.id, *a, data, orgKeyActive); err != nil {
				return err
			}
		}
		// The organization must hold a copy of every user key, or an
		// administrator could not relock them all when changing the
		// member's password (replaceUserKeys). A key the member added after
		// accepting is not in the copies they gave.
		var missing int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM user_keys k LEFT JOIN org_member_keys mk ON mk.key_id=k.id
			WHERE k.user_id=? AND k.active=1 AND mk.key_id IS NULL`, uid).Scan(&missing); err != nil {
			return err
		}
		if missing > 0 {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
				"Every user key needs the organization's copy. Cancel the request and ask the user again")
		}
		if _, err := tx.Exec(`UPDATE org_members SET private=0 WHERE id=?`, r.id); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM org_unprivatizations WHERE member_id=?`, r.id)
		return err
	})
}

// tokenDataPacket is the data packet of an armored PGP message.
func tokenDataPacket(armored string) ([]byte, error) {
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid token")
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid token")
	}
	return split.GetBinaryDataPacket(), nil
}

// addKeyPacket adds one more recipient (a base64 key packet) to an armored
// token message.
func addKeyPacket(armored, keyPacketB64 string) (string, error) {
	kp, err := base64.StdEncoding.DecodeString(keyPacketB64)
	if err != nil || len(kp) == 0 {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key packet")
	}
	if _, err := packet.Read(bytes.NewReader(kp)); err != nil {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key packet")
	}
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid token")
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid token")
	}
	keys := append(append([]byte{}, split.GetBinaryKeyPacket()...), kp...)
	return crypto.NewPGPSplitMessage(keys, split.GetBinaryDataPacket()).GetPGPMessage().GetArmored()
}

// removeRecipients drops from an armored token message the key packets
// addressed to any of the given key IDs.
func removeRecipients(armored string, keyIDs map[uint64]bool) (string, error) {
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return "", err
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return "", err
	}
	var kept bytes.Buffer
	r := packet.NewReader(bytes.NewReader(split.GetBinaryKeyPacket()))
	for {
		p, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		ek, ok := p.(*packet.EncryptedKey)
		if !ok {
			continue
		}
		if keyIDs[ek.KeyId] {
			continue
		}
		if err := ek.Serialize(&kept); err != nil {
			return "", err
		}
	}
	if kept.Len() == 0 {
		return armored, nil // never leave a token nobody can open
	}
	return crypto.NewPGPSplitMessage(kept.Bytes(), split.GetBinaryDataPacket()).GetPGPMessage().GetArmored()
}

// keyIDs are the IDs of a key and its subkeys.
func keyIDs(armored string) map[uint64]bool {
	out := map[uint64]bool{}
	k, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return out
	}
	e := k.GetEntity()
	out[e.PrimaryKey.KeyId] = true
	for _, sub := range e.Subkeys {
		out[sub.PublicKey.KeyId] = true
	}
	return out
}

// privatizeMember removes the organization's copies of a member's keys, so
// that admins can no longer read their data or sign in as them.
func (s *Server) privatizeMember(c *ctx) (J, error) {
	var req struct{ OrgKeyResetPrivatization bool }
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if !r.userID.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user has not joined yet")
		}
		if r.private == 1 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user is already private")
		}
		if r.id == org.memberID {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot make yourself private")
		}
		// A legal hold keeps the keys too: the organization's copies are how
		// it reads the member's data today (org_holds.go).
		if err := refuseIfUserHeld(tx, r.userID.String); err != nil {
			return err
		}
		if err := stripOrgAccess(tx, org.id, r.userID.String); err != nil {
			return err
		}
		// Nor is anyone still signed in as them.
		if err := endAdminSessionsOf(tx, r.userID.String); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM org_unprivatizations WHERE member_id=?`, r.id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE org_members SET private=1 WHERE id=?`, r.id)
		return err
	})
}

// ---- Signing in as a member ----

// authAsMember gives an admin a session of a member whose keys the
// organization manages. The admin's client unlocks the member's keys with
// the organization key. The session is a child of the admin's, so it ends
// with it.
func (s *Server) authAsMember(c *ctx) (J, error) {
	var req struct {
		Unlock bool
		srpProof
	}
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	// Signing in as a member opens their mail and files: the Owner's alone.
	if _, err := c.requireOrgAdmin(); err != nil {
		return nil, err
	}
	_, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if !r.userID.Valid || r.private == 1 || r.state != memberStateEnabled {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only enabled users whose keys the organization manages can be accessed")
	}
	if r.userID.String == c.userID {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This is your own account")
	}
	// Changing the member's password needs the password scope, which the
	// admin proves for their own session: inline, as the app's password
	// prompt sends it with this very call ("Change password" on a user), or
	// beforehand. Checked before any session is made.
	if req.Unlock {
		if err := c.requirePasswordScope(req.srpProof); err != nil {
			return nil, err
		}
	}
	uid, access, refresh, err := s.newSession(r.userID.String)
	if err != nil {
		return nil, err
	}
	// by_admin marks the session as the admin's, not the member's own, for
	// good: it is never cleared and every fork of it carries it (pullFork),
	// with admin_user_id, who opened it (endSessionsOpenedAsMembers).
	if _, err := c.db().Exec(`UPDATE session_info SET parent_uid=?, by_admin=1, admin_user_id=? WHERE uid=?`, c.uid, c.userID, uid); err != nil {
		return nil, err
	}
	if _, err := c.db().Exec(`UPDATE sessions SET created=COALESCE((SELECT created FROM sessions WHERE uid=?1), created) WHERE uid=?2`, c.uid, uid); err != nil {
		return nil, err
	}
	if req.Unlock {
		if _, err := c.db().Exec(`UPDATE session_info SET scope_until=? WHERE uid=?`, time.Now().Add(passwordScopeTTL).Unix(), uid); err != nil {
			return nil, err
		}
	}
	localID, err := s.assignLocalID(c, uid, r.userID.String)
	if err != nil {
		return nil, err
	}
	// The member is told, as when an administrator lets a device of theirs in.
	var mails []int64
	if err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		mails, err = s.mailMemberNotice(tx, c, r.userID.String, mailAdminSignIn, adminSignInMail)
		return err
	}); err != nil {
		return nil, err
	}
	s.deliverSoon(mails)
	if err := s.setSessionCookies(c, uid, access, refresh); err != nil {
		return nil, err
	}
	out := sessionJSON(uid, access, refresh)
	out["UserID"] = r.userID.String
	out["LocalID"] = localID
	return out, nil
}

// ---- Search and demotions ----

func (s *Server) searchMembersSummary(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(c.r.URL.Query().Get("q")))
	limit := 20
	if n, err := strconv.Atoi(c.r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 100 {
		limit = n
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	rows, err := c.db().Query(`SELECT m.id, COALESCE(NULLIF(u.display_name,''), u.name), a.email FROM org_members m
		JOIN users u ON u.id=m.user_id JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND (lower(a.email) COLLATE "C" ILIKE ? ESCAPE '\' OR lower(COALESCE(u.display_name,'')) COLLATE "C" ILIKE ? ESCAPE '\')
		ORDER BY a.email LIMIT ?`, org.id, pattern, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, name, email string
		if err := rows.Scan(&id, &name, &email); err != nil {
			return nil, err
		}
		out = append(out, J{"ID": id, "Name": name, "Email": email})
	}
	return J{"MemberSummaries": out}, rows.Err()
}

// orgKeyDemotions demotes members flagged as needing it after a SCIM
// change. This server has no SCIM, so no member is ever flagged: the IDs
// are checked and nothing changes.
func (s *Server) orgKeyDemotions(c *ctx) (J, error) {
	var req struct{ MemberIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	if len(req.MemberIDs) > 1000 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Too many members")
	}
	for _, id := range req.MemberIDs {
		var n int
		c.db().QueryRow(`SELECT COUNT(*) FROM org_members WHERE id=? AND org_id=?`, id, org.id).Scan(&n)
		if n == 0 {
			return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
		}
	}
	return J{}, nil
}

// ---- Settings ----

// orgState reads the organization's own fields kept in its settings JSON
// (two-factor requirement) next to the client-visible settings.
func (s *Server) updateOrgSettings(orgID string, fn func(J) error) error {
	return s.st.TxContext(store.WithLocks(context.Background(), "org:"+orgID), func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRow(`SELECT settings FROM organizations WHERE id=?`, orgID).Scan(&raw); err != nil {
			return err
		}
		stored := J{}
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			return fmt.Errorf("organization %s settings: %w", orgID, err)
		}
		if err := fn(stored); err != nil {
			return err
		}
		out, _ := json.Marshal(stored)
		if _, err := tx.Exec(`UPDATE organizations SET settings=? WHERE id=?`, string(out), orgID); err != nil {
			return err
		}
		return s.notifyOrg(tx, orgID)
	})
}

// twoFactorRequired is the organization's two-factor requirement
// (org_2fa_enforce.go).
func (s *Server) twoFactorRequired(orgID string) orgTwoFactor {
	var raw string
	// Shown to administrators only; enforcement reads the requirement on
	// its own (twoFactorPolicyOf, authenticate).
	if err := s.st.DB.QueryRow(`SELECT settings FROM organizations WHERE id=?`, orgID).Scan(&raw); ignoreNoRows(err) != nil {
		s.log.Error("organization two-factor requirement: read", "err", err, "org", orgID)
	}
	return orgTwoFactorSetting(raw)
}

func (s *Server) setRequire2FA(on bool) handler {
	return func(c *ctx) (J, error) {
		var req struct {
			Require int
			// GracePeriodDays is the organization's own grace period, in
			// place of the server's (org_2fa_enforce.go). Left out, the
			// one already set stays.
			GracePeriodDays *int64
		}
		if on {
			if err := c.body(&req); err != nil {
				return nil, err
			}
			if req.Require != 1 && req.Require != 2 {
				return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Require is 1 (administrators) or 2 (everyone)")
			}
			// -1 goes back to the server's grace period.
			if g := req.GracePeriodDays; g != nil && (*g < -1 || *g > maxTwoFactorGraceDays) {
				return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "GracePeriodDays is 0 to 90, or -1 for the server's")
			}
		}
		org, err := c.requireOrgAdminFor("account.security_policy.update")
		if err != nil {
			return nil, err
		}
		// An administrator with no second factor must not set a
		// requirement that is enforced on them at once: they would lose
		// the console on their next request.
		var self *twoFactorPolicyRow
		if on {
			p, err := s.twoFactorPolicyOf(c.Context(), c.userID)
			if err != nil {
				return nil, err
			}
			enabled, err := s.twoFactorEnabled(c.userID)
			if err != nil {
				return nil, err
			}
			if enabled == 0 && !p.sso {
				self = &p
			}
		}
		err = s.updateOrgSettings(org.id, func(st J) error {
			if !on {
				delete(st, "_TwoFactorRequired")
				delete(st, "_TwoFactorRequiredSince")
				delete(st, "_TwoFactorGraceDays")
				return nil
			}
			// Turning the requirement on, or widening it from the
			// administrators to everyone, starts a new grace period.
			// Narrowing it, or sending the same one again, keeps the
			// running one.
			o := orgTwoFactorOf(st)
			if o.req == 0 || o.req < req.Require {
				o.since = store.Now()
			}
			o.req = req.Require
			if g := req.GracePeriodDays; g != nil && *g < 0 {
				o.graceDays = -1
				delete(st, "_TwoFactorGraceDays")
			} else if g != nil {
				o.graceDays = *g
				st["_TwoFactorGraceDays"] = o.graceDays
			}
			st["_TwoFactorRequired"], st["_TwoFactorRequiredSince"] = o.req, o.since
			if self != nil {
				if deadline, ok := s.twoFactorDeadline(o, self.role, self.memberCreated, self.graceFrom); ok && s.now().Unix() >= deadline {
					return errf(http.StatusUnprocessableEntity, codeNotAllowed,
						"Set up two-factor authentication on your own account first, or give members a grace period")
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return s.getOrganization(c)
	}
}

func (s *Server) setAdminOptionalForPasswordChange(c *ctx) (J, error) {
	var req struct{ AdminOptionalForPasswordChange *bool }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.AdminOptionalForPasswordChange == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "AdminOptionalForPasswordChange is required")
	}
	org, err := c.requireOrgAdminFor("account.security_policy.update")
	if err != nil {
		return nil, err
	}
	if err := s.updateOrgSettings(org.id, func(st J) error {
		st["AdminOptionalForPasswordChange"] = *req.AdminOptionalForPasswordChange
		return nil
	}); err != nil {
		return nil, err
	}
	return s.orgSettings(org.id)
}

// logoTypes are the image formats a logo may have, by their first bytes.
var logoTypes = []struct {
	magic []byte
	ctype string
}{
	{[]byte("\x89PNG\r\n\x1a\n"), "image/png"},
	{[]byte("\xff\xd8\xff"), "image/jpeg"},
	{[]byte("GIF8"), "image/gif"},
	{[]byte("RIFF"), "image/webp"},
}

func logoType(b []byte) string {
	for _, t := range logoTypes {
		if bytes.HasPrefix(b, t.magic) {
			return t.ctype
		}
	}
	return ""
}

func (s *Server) setOrganizationLogo(c *ctx) (J, error) {
	var req struct{ Image string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	data := req.Image
	if i := strings.Index(data, ";base64,"); strings.HasPrefix(data, "data:") && i > 0 {
		data = data[i+len(";base64,"):]
	}
	img, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(img) == 0 || logoType(img) == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The logo must be a PNG, JPEG, GIF or WebP image")
	}
	if len(img) > maxLogoBytes {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The logo is too large")
	}
	id := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE organizations SET logo=?, logo_id=? WHERE id=?`, img, id, org.id); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.orgSettings(org.id)
}

func (s *Server) deleteOrganizationLogo(c *ctx) (J, error) {
	org, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE organizations SET logo=NULL, logo_id=NULL WHERE id=?`, org.id); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.orgSettings(org.id)
}

// getOrganizationLogo serves the logo of the caller's organization.
func (s *Server) getOrganizationLogo(c *ctx) ([]byte, error) {
	if !s.planEnabled() {
		return nil, errNotFound
	}
	org, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var img []byte
	err = c.db().QueryRow(`SELECT logo FROM organizations WHERE id=? AND logo_id=? AND logo IS NOT NULL`, org.id, c.r.PathValue("logoId")).Scan(&img)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	c.w.Header().Set("Cache-Control", "private, max-age=86400")
	return img, nil
}

// ---- Member address key migration ----

// migrateMemberAddressKeys is POST /core/v4/keys/migrate for a member whose
// keys the organization manages, done by an admin: the member's address
// keys are re-locked with tokens, each also signed with the organization
// key.
func (s *Server) migrateMemberAddressKeys(c *ctx) (J, error) {
	var req struct {
		AddressKeys []struct {
			ID, PrivateKey, Token, Signature, OrgSignature string
		}
		SignedKeyLists map[string]*signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.AddressKeys) == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "No keys to migrate")
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, _ orgMembership, r memberRow) error {
		if !r.userID.Valid || (r.private == 1 && r.userID.String != c.userID) {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The organization does not manage this user's keys")
		}
		seen := map[string]bool{}
		var addresses []string
		for _, k := range req.AddressKeys {
			if seen[k.ID] {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "A key is listed twice")
			}
			seen[k.ID] = true
			addressID, pub, err := s.ownAddressKeyIn(tx, r.userID.String, k.ID)
			if err != nil {
				return err
			}
			if !slices.Contains(addresses, addressID) {
				addresses = append(addresses, addressID)
			}
			if k.Token == "" || k.Signature == "" {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Address keys need a token and a signature")
			}
			if err := sameKey(k.PrivateKey, pub); err != nil {
				return err
			}
		}
		for _, k := range req.AddressKeys {
			if _, err := tx.Exec(`UPDATE address_keys SET private_key=?, token=?, signature=? WHERE id=?`, k.PrivateKey, k.Token, k.Signature, k.ID); err != nil {
				return err
			}
			if k.OrgSignature != "" {
				if _, err := tx.Exec(`INSERT INTO org_address_keys(key_id, org_signature) VALUES(?,?) ON CONFLICT(key_id) DO UPDATE SET org_signature=excluded.org_signature`,
					k.ID, k.OrgSignature); err != nil {
					return err
				}
			}
		}
		for _, addressID := range addresses {
			if err := s.migrationSKL(tx, addressID, req.SignedKeyLists[addressID]); err != nil {
				return err
			}
		}
		return nil
	})
}

// leftAddressPrefix marks an address an organization gave a member who has
// since left it: "left:<address ID>:<email>". The colon keeps it from ever
// being an email anyone can sign in with, be found by, or be given again
// by mistake, and it frees the email for the organization.
const leftAddressPrefix = "left:"

// detachOrgAddresses takes from a user who leaves an organization, keeping
// their own account, the addresses the organization gave them: those on a
// domain the organization verified or signs in with (addressVouched, but
// not the server's own domain), and outside addresses nobody vouched for,
// which only an administrator adds. The address they sign in with is
// theirs and stays. A detached address keeps its keys, so whatever the
// user encrypted with it still opens, but its email is no longer theirs:
// they cannot sign in with it, be found or shared with by it, or pass an
// email check with it, and the organization can give it to someone else.
func detachOrgAddresses(tx *sql.Tx, orgID, uid string) error {
	domains := map[string]bool{}
	drows, err := tx.Query(`SELECT domain FROM org_domains WHERE org_id=?1 AND verified<>0 UNION SELECT domain FROM sso_providers WHERE org_id=?1`, orgID)
	if err != nil {
		return err
	}
	for drows.Next() {
		var d string
		if err := drows.Scan(&d); err != nil {
			drows.Close()
			return err
		}
		domains[strings.ToLower(d)] = true
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT a.id, a.email, a.unvouched FROM addresses a JOIN users u ON u.id=a.user_id
		WHERE a.user_id=? AND lower(a.email)<>lower(u.name) AND a.email COLLATE "C" NOT ILIKE 'guest:%' AND a.email COLLATE "C" NOT ILIKE 'left:%'`, uid)
	if err != nil {
		return err
	}
	type addr struct{ id, email string }
	var gone []addr
	for rows.Next() {
		var a addr
		var unvouched bool
		if err := rows.Scan(&a.id, &a.email, &unvouched); err != nil {
			rows.Close()
			return err
		}
		_, domain, _ := cutLastAt(a.email)
		if unvouched || domains[strings.ToLower(domain)] {
			gone = append(gone, a)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range gone {
		// Last, so that the user's apps keep using an address of their own;
		// unvouched, so that key transparency and email checks leave it out.
		if _, err := tx.Exec(`UPDATE addresses SET email=?, ord=ord+100000, unvouched=1 WHERE id=?`, leftAddressPrefix+a.id+":"+a.email, a.id); err != nil {
			return err
		}
	}
	if len(gone) == 0 {
		return nil
	}
	return addUserEvent(tx, uid, userEventUser)
}

// stripOrgAccess removes the organization's copies of a user's keys: the
// user keys locked for the organization, and the organization key's key
// packets in the user's address key tokens.
func stripOrgAccess(tx *sql.Tx, orgID, uid string) error {
	var orgKey sql.NullString
	tx.QueryRow(`SELECT private_key FROM organizations WHERE id=?`, orgID).Scan(&orgKey)
	ids := keyIDs(orgKey.String)
	rows, err := tx.Query(`SELECT k.id, k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=? AND k.token IS NOT NULL`, uid)
	if err != nil {
		return err
	}
	type tok struct{ id, token string }
	var toks []tok
	for rows.Next() {
		var t tok
		if err := rows.Scan(&t.id, &t.token); err != nil {
			rows.Close()
			return err
		}
		toks = append(toks, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range toks {
		stripped, err := removeRecipients(t.token, ids)
		if err != nil {
			continue
		}
		if _, err := tx.Exec(`UPDATE address_keys SET token=? WHERE id=?`, stripped, t.id); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id=?)`,
		`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=?)`,
	} {
		if _, err := tx.Exec(q, uid); err != nil {
			return err
		}
	}
	return nil
}
