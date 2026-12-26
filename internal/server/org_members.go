package server

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Organization keys and members (multi-user support, part 2).
//
// The admin's client generates the organization key, locks it with a random
// token and encrypts that token to the admin's user key (a "passwordless"
// organization key). Members the admin creates get a user key that the
// admin's client locks twice: with the member's password (their own copy)
// and with a token encrypted to the organization key (the organization's
// copy). Their address key tokens are encrypted to both. Other admins get
// the organization key token as a key packet for their own key. The server
// stores all of it and checks who may do what.

const maxMemberNameLength = 100

func (s *Server) memberRoutes() {
	s.handle("POST /core/v4/organizations/keys", true, s.setOrganizationKeys)
	s.handle("PUT /core/v4/organizations/keys", true, s.setOrganizationKeys)
	s.handle("PUT /core/v4/organizations/keys/activate", true, s.activateOrganizationKey)
	s.handle("PUT /core/v4/organizations/keys/signature", true, s.setOrganizationKeySignature)
	s.handle("GET /core/v4/organizations/keys/backup", true, s.getOrganizationBackupKey)
	s.handle("POST /core/v4/organizations/keys/backup", true, s.setOrganizationBackupKey)
	s.handle("DELETE /core/v4/organizations/membership", true, s.leaveOrganization)
	s.handle("GET /core/v4/organizations/members/without-recovery/count", true, func(c *ctx) (J, error) {
		if _, err := c.requireOrgAdminFor("account.user.read"); err != nil {
			return nil, err
		}
		return J{"Count": 0}, nil
	})

	s.handle("GET /core/v4/members", true, s.listOrgMembers)
	s.handle("POST /core/v4/members", true, s.createMember)
	s.handle("GET /core/v4/members/me", true, s.getSelfMember)
	s.handle("GET /core/v4/members/organizations", true, s.listUserOrganizations)
	s.handle("POST /core/v4/members/addresses/available", true, s.memberAddressAvailable)
	s.handle("GET /core/v4/members/{id}", true, s.getMember)
	s.handle("DELETE /core/v4/members/{id}", true, s.deleteMember)
	s.handle("GET /core/v4/members/{id}/addresses", true, s.listMemberAddresses)
	s.handle("POST /core/v4/members/{id}/addresses", true, s.createMemberAddress)
	s.handle("PUT /core/v4/members/{id}/addresses/order", true, s.orderMemberAddresses)
	// "/members/invitations/{id}" and "/members/{id}/name" overlap in Go's
	// router, so one pattern serves every PUT on a member.
	put := func(name string, h handler) alt {
		return alt{second: name, param: "id", h: s.wrap("PUT /core/v4/members/{id}/"+name, true, h)}
	}
	s.dispatch("PUT /core/v4/members/{a}/{b}", []alt{
		{first: "invitations", param: "id", h: s.wrap("PUT /core/v4/members/invitations/{id}", true, s.editMemberInvitation)},
		put("name", s.setMemberName),
		put("quota", s.setMemberQuota),
		put("role", s.setMemberRole),
		put("vpn", s.setMemberLimit("max_vpn", "MaxVPN")),
		put("ai", s.setMemberLimit("max_ai", "MaxAI")),
		put("lumo", s.setMemberLimit("max_lumo", "MaxLumo")),
		put("disable", s.setMemberState(memberStateDisabled)),
		put("enable", s.setMemberState(memberStateEnabled)),
		put("privatize", s.privatizeMember),
		put("2fa-grace", s.resetMemberTwoFactorGrace),
	})
	s.handle("POST /members/{id}/keys/setup", true, s.setupMemberKeys)
	s.handle("POST /members/{id}/keys", true, s.createMemberAddressKey)
	s.handle("DELETE /members/{id}/sessions", true, s.revokeMemberSessions)

	// The organization's domain is the server's own: member addresses are
	// made on it. It is always verified.
	s.handle("GET /domains", true, s.listDomains)
	// Premium domains are Proton's own short domains, which the Account
	// app's domain store loads before Users and addresses renders: none.
	// (GET /domains/available is served with sign-up.)
	s.handle("GET /domains/premium", true, func(c *ctx) (J, error) {
		return J{"Domains": []string{}}, nil
	})
}

// requirePasswordScope asks for the password before a sensitive
// organization change, as Proton's API does; the client then shows its
// password prompt and retries.
func (c *ctx) requirePasswordScope(p srpProof) error {
	proof, err := c.s.requirePassword(c, p)
	if err != nil {
		return err
	}
	// The client checks the server proof of an inline password proof.
	c.serverProof = proof
	return nil
}

// ---- Organization key ----

type orgKeyToken struct {
	MemberID            string
	TokenKeyPacket      string
	Signature           string
	SignatureAddressID  string
	EncryptionAddressID string
}

// setOrganizationKeys stores a new organization key (first setup, or a
// rotation with PUT) with the tokens of every member key re-encrypted to it.
func (s *Server) setOrganizationKeys(c *ctx) (J, error) {
	var req struct {
		PrivateKey       string
		Signature        string
		Token            string
		BackupPrivateKey string
		BackupKeySalt    string
		Members          []struct {
			ID               string
			UserKeyTokens    []struct{ ID, Token string }
			AddressKeyTokens []struct {
				ID, Token, Signature, OrgSignature string
			}
		}
		Tokens           []struct{ ID, Token string } // legacy key format
		AdminInvitations []orgKeyToken
		AdminActivations []orgKeyToken
		IsKeyReset       bool
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	if err := c.requirePasswordScope(req.srpProof); err != nil {
		return nil, err
	}
	if _, err := parseLockedKey(req.PrivateKey); err != nil {
		return nil, err
	}
	passwordless := req.Token != "" && req.Signature != ""
	migrate := strings.HasSuffix(c.r.URL.Path, "/keys/migrate")
	if migrate && !passwordless {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The migrated organization key needs a token and a signature")
	}
	if !passwordless && req.BackupPrivateKey == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The organization key needs a token and a signature")
	}
	var dataPacket []byte
	if passwordless {
		msg, err := crypto.NewPGPMessageFromArmored(req.Token)
		if err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid organization key token")
		}
		split, err := msg.SplitMessage()
		if err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid organization key token")
		}
		dataPacket = split.GetBinaryDataPacket()
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var had sql.NullString
		var wasPasswordless int
		if err := tx.QueryRow(`SELECT private_key, passwordless FROM organizations WHERE id=?`, m.id).Scan(&had, &wasPasswordless); err != nil {
			return err
		}
		if migrate {
			if !had.Valid || wasPasswordless == 1 {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Only a legacy organization key can be migrated")
			}
		} else if c.r.Method == http.MethodPost && had.Valid && !req.IsKeyReset {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "The organization key is already set up")
		}
		if c.r.Method == http.MethodPut && !had.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "The organization has no key yet")
		}
		pl := 0
		if passwordless {
			pl = 1
		}
		if _, err := tx.Exec(`UPDATE organizations SET private_key=?, token=?, signature=?, passwordless=?, backup_private_key=?, backup_key_salt=?,
			fingerprint_signature=NULL, fingerprint_signature_address=NULL WHERE id=?`,
			req.PrivateKey, nullIfEmpty(req.Token), nullIfEmpty(req.Signature), pl, nullIfEmpty(req.BackupPrivateKey), nullIfEmpty(req.BackupKeySalt), m.id); err != nil {
			return err
		}
		// The admin who made the key holds it through the organization's own
		// token; every other admin loses access until given a copy below.
		if _, err := tx.Exec(`UPDATE org_members SET org_key_token=NULL, org_key_signature=NULL, org_key_signature_address_id=NULL,
			org_key_encryption_address_id=NULL, org_key_state=CASE WHEN role=2 THEN ? ELSE 0 END WHERE org_id=?`, orgKeyMissing, m.id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE org_members SET org_key_state=? WHERE id=?`, orgKeyActive, m.memberID); err != nil {
			return err
		}
		for _, list := range []struct {
			tokens []orgKeyToken
			state  int
		}{{req.AdminActivations, orgKeyActive}, {req.AdminInvitations, orgKeyPending}} {
			for _, t := range list.tokens {
				if err := s.storeAdminToken(tx, m.id, t, dataPacket, list.state); err != nil {
					return err
				}
			}
		}
		for _, mem := range req.Members {
			uid, err := orgMemberUser(tx, m.id, mem.ID)
			if err != nil {
				return err
			}
			for _, k := range mem.UserKeyTokens {
				if _, err := tx.Exec(`UPDATE org_member_keys SET org_token=? WHERE key_id IN (SELECT id FROM user_keys WHERE id=? AND user_id=?)`, k.Token, k.ID, uid); err != nil {
					return err
				}
			}
			for _, k := range mem.AddressKeyTokens {
				res, err := tx.Exec(`UPDATE address_keys SET token=?, signature=? WHERE id=? AND address_id IN (SELECT id FROM addresses WHERE user_id=?)`, k.Token, k.Signature, k.ID, uid)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 1 && k.OrgSignature != "" {
					if _, err := tx.Exec(`INSERT INTO org_address_keys(key_id, org_signature) VALUES(?,?) ON CONFLICT(key_id) DO UPDATE SET org_signature=excluded.org_signature`, k.ID, k.OrgSignature); err != nil {
						return err
					}
				}
			}
		}
		for _, t := range req.Tokens {
			if _, err := tx.Exec(`UPDATE org_member_keys SET org_token=? WHERE key_id=? AND key_id IN (SELECT k.id FROM user_keys k JOIN org_members m ON m.user_id=k.user_id WHERE m.org_id=?)`, t.Token, t.ID, m.id); err != nil {
				return err
			}
		}
		return s.notifyOrg(tx, m.id)
	})
	if err != nil {
		return nil, err
	}
	return s.getOrganizationKeys(c)
}

// storeAdminToken gives an admin their copy of the organization key token:
// the client's key packet for one of the admin's keys, joined to the data
// packet of the organization's token.
func (s *Server) storeAdminToken(tx *sql.Tx, orgID string, t orgKeyToken, dataPacket []byte, state int) error {
	if _, err := orgMemberUser(tx, orgID, t.MemberID); err != nil {
		return err
	}
	keyPacket, err := base64.StdEncoding.DecodeString(t.TokenKeyPacket)
	if err != nil || len(keyPacket) == 0 || len(dataPacket) == 0 || t.Signature == "" {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid organization key token")
	}
	armored, err := crypto.NewPGPSplitMessage(keyPacket, dataPacket).GetPGPMessage().GetArmored()
	if err != nil {
		return errBadInput
	}
	var sigAddr any
	if t.SignatureAddressID != "" {
		var email string
		if err := tx.QueryRow(`SELECT a.email FROM addresses a JOIN org_members m ON m.user_id=a.user_id WHERE a.id=? AND m.org_id=?`, t.SignatureAddressID, orgID).Scan(&email); err != nil {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Signature address not found")
		}
		sigAddr = email
	}
	_, err = tx.Exec(`UPDATE org_members SET org_key_token=?, org_key_signature=?, org_key_signature_address_id=?, org_key_encryption_address_id=?, org_key_state=?
		WHERE id=? AND org_id=?`, armored, t.Signature, sigAddr, nullIfEmpty(t.EncryptionAddressID), state, t.MemberID, orgID)
	return err
}

// orgMemberUser returns the user of a member of an organization.
func orgMemberUser(q querier, orgID, memberID string) (string, error) {
	var uid sql.NullString
	err := q.QueryRow(`SELECT user_id FROM org_members WHERE id=? AND org_id=?`, memberID, orgID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !uid.Valid) {
		return "", errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
	}
	return uid.String, err
}

// activateOrganizationKey: an invited admin replaces their invitation with
// an activation for their own user key.
func (s *Server) activateOrganizationKey(c *ctx) (J, error) {
	var req struct{ TokenKeyPacket, Signature, PrivateKey string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// Only an invitation from an administrator who holds the key can
		// be turned into an activation: otherwise an administrator could
		// mark themselves as holding a key nobody gave them.
		var state int
		if err := tx.QueryRow(`SELECT org_key_state FROM org_members WHERE id=?`, m.memberID).Scan(&state); err != nil {
			return err
		}
		if state != orgKeyPending && state != orgKeyActive {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "No administrator has invited you to the organization key")
		}
		var token sql.NullString
		if err := tx.QueryRow(`SELECT token FROM organizations WHERE id=?`, m.id).Scan(&token); err != nil {
			return err
		}
		if !token.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "The organization has no key")
		}
		msg, err := crypto.NewPGPMessageFromArmored(token.String)
		if err != nil {
			return err
		}
		split, err := msg.SplitMessage()
		if err != nil {
			return err
		}
		if err := s.storeAdminToken(tx, m.id, orgKeyToken{MemberID: m.memberID, TokenKeyPacket: req.TokenKeyPacket, Signature: req.Signature},
			split.GetBinaryDataPacket(), orgKeyActive); err != nil {
			return err
		}
		return s.notifyOrg(tx, m.id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) setOrganizationKeySignature(c *ctx) (J, error) {
	var req struct{ AddressID, Signature string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var email string
	if err := c.db().QueryRow(`SELECT email FROM addresses WHERE id=? AND user_id=?`, req.AddressID, c.userID).Scan(&email); err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "Address not found")
	}
	if req.Signature == "" {
		return nil, errBadInput
	}
	if _, err := c.db().Exec(`UPDATE organizations SET fingerprint_signature=?, fingerprint_signature_address=? WHERE id=? AND private_key IS NOT NULL`,
		req.Signature, email, m.id); err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) getOrganizationBackupKey(c *ctx) (J, error) {
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	var pk, salt sql.NullString
	if err := c.db().QueryRow(`SELECT backup_private_key, backup_key_salt FROM organizations WHERE id=?`, m.id).Scan(&pk, &salt); err != nil {
		return nil, err
	}
	if !pk.Valid {
		return nil, errNotFound
	}
	return J{"PrivateKey": pk.String, "KeySalt": salt.String}, nil
}

func (s *Server) setOrganizationBackupKey(c *ctx) (J, error) {
	var req struct{ PrivateKey, KeySalt string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	m, err := c.requireOrgAdmin()
	if err != nil {
		return nil, err
	}
	if _, err := parseLockedKey(req.PrivateKey); err != nil {
		return nil, err
	}
	if _, err := c.db().Exec(`UPDATE organizations SET backup_private_key=?, backup_key_salt=? WHERE id=?`, req.PrivateKey, req.KeySalt, m.id); err != nil {
		return nil, err
	}
	return J{}, nil
}

// leaveOrganization: a member who is not the owner leaves and gets an
// organization of their own again.
func (s *Server) leaveOrganization(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, errNotFound
	}
	m, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	if m.owner {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The owner cannot leave their own organization")
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		// A member under a legal hold stays, with their data, until the
		// hold is released (org_holds.go).
		if err := refuseIfUserHeld(tx, c.userID); err != nil {
			return err
		}
		if err := handOverOrgVolumes(tx, m.id, c.userID, c.userID); err != nil {
			return err
		}
		if err := stripOrgAccess(tx, m.id, c.userID); err != nil {
			return err
		}
		if err := detachOrgAddresses(tx, m.id, c.userID); err != nil {
			return err
		}
		if err := endSessionsOpenedAsMembers(tx, c.userID); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM org_members WHERE id=?`, `DELETE FROM org_unprivatizations WHERE member_id=?`, `DELETE FROM org_invited_members WHERE member_id=?`, `DELETE FROM org_role_assignments WHERE member_id=?`} {
			if _, err := tx.Exec(q, m.memberID); err != nil {
				return err
			}
		}
		if err := s.notifyOrg(tx, m.id); err != nil {
			return err
		}
		return addUserEvent(tx, c.userID, userEventOrg)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// ---- Members ----

type memberRow struct {
	id, orgID         string
	userID            sql.NullString
	role, private     int
	state             int
	owner             bool
	maxVPN, maxAI     int64
	maxLumo           int64
	orgKeyState       int
	inviteEmail       sql.NullString
	inviteMaxSpace    sql.NullInt64
	name, displayName sql.NullString
	maxSpace          sql.NullInt64
	created           int64
	twoFactorGrace    int64
}

const memberColumns = `m.id, m.org_id, m.user_id, m.role, m.private, m.state, m.owner, m.max_vpn, m.max_ai, m.max_lumo, m.org_key_state,
	m.invite_email, m.invite_max_space, u.name, u.display_name, u.max_space, m.created, m.two_factor_grace_from`

func scanMember(sc interface{ Scan(...any) error }) (memberRow, error) {
	var r memberRow
	err := sc.Scan(&r.id, &r.orgID, &r.userID, &r.role, &r.private, &r.state, &r.owner, &r.maxVPN, &r.maxAI, &r.maxLumo, &r.orgKeyState,
		&r.inviteEmail, &r.inviteMaxSpace, &r.name, &r.displayName, &r.maxSpace, &r.created, &r.twoFactorGrace)
	r.name.String = publicEmail(r.name.String)
	return r, err
}

// memberOf returns a member of the caller's organization; only admins may
// look at members other than themselves.
func (c *ctx) memberOf(memberID string, adminOnly bool) (orgMembership, memberRow, error) {
	var org orgMembership
	var err error
	if adminOnly {
		org, err = c.requireOrgAdminFor("account.user.update")
	} else {
		if !c.s.planEnabled() {
			return org, memberRow{}, errNotFound
		}
		org, err = c.s.orgOf(c.db(), c.userID)
	}
	if err != nil {
		return org, memberRow{}, err
	}
	if memberID == "me" {
		memberID = org.memberID
	}
	if !adminOnly && memberID != org.memberID {
		// Another member's details take the role that may read users.
		ok, err := c.orgAdminMay(c.db(), org, "account.user.read")
		if err != nil {
			return org, memberRow{}, err
		}
		if !ok {
			return org, memberRow{}, errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
		}
	}
	r, err := scanMember(c.db().QueryRow(`SELECT `+memberColumns+` FROM org_members m LEFT JOIN users u ON u.id=m.user_id
		WHERE m.id=? AND m.org_id=?`, memberID, org.id))
	if errors.Is(err, sql.ErrNoRows) {
		return org, r, errf(http.StatusUnprocessableEntity, codeNotExists, "Member not found")
	}
	if err != nil {
		return org, r, err
	}
	if adminOnly {
		if err := c.manages(c.db(), org, r.id, r.role); err != nil {
			return org, r, err
		}
	}
	return org, r, nil
}

// manages refuses an administrator without the Owner role acting on another
// administrator: they manage plain members and themselves.
func (c *ctx) manages(q querier, org orgMembership, memberID string, memberRole int) error {
	if memberRole != memberRoleAdmin || memberID == org.memberID {
		return nil
	}
	owner, err := memberGrants(q, org.memberID, permOwner)
	if err != nil {
		return err
	}
	if !owner {
		return errf(http.StatusForbidden, codeNotAllowed, "Only an Owner can manage another administrator")
	}
	return nil
}

// managesMember is manages for a member known by ID.
func (c *ctx) managesMember(q querier, org orgMembership, memberID string) error {
	var role int
	if err := q.QueryRow(`SELECT role FROM org_members WHERE id=? AND org_id=?`, memberID, org.id).Scan(&role); err != nil {
		return err
	}
	return c.manages(q, org, memberID, role)
}

// memberJSON is the Member object an admin (or the member) sees.
func (s *Server) memberJSON(q querier, r memberRow, selfUserID string, withAddresses bool) (J, error) {
	name := r.displayName.String
	if name == "" {
		name = r.name.String
	}
	if !r.userID.Valid {
		name = r.inviteEmail.String
	}
	maxSpace := r.maxSpace.Int64
	if !r.userID.Valid {
		maxSpace = r.inviteMaxSpace.Int64
	}
	out := J{
		"ID": r.id, "Role": r.role, "Private": r.private, "Type": 0, "AccessToOrgKey": r.orgKeyState, "ToMigrate": 0,
		"MaxSpace": maxSpace, "MaxVPN": r.maxVPN, "MaxAI": r.maxAI, "MaxLumo": r.maxLumo, "NumAI": r.maxAI, "NumLumo": r.maxLumo,
		"Name": name, "UsedSpace": 0, "Self": 0, "Subscriber": 0, "Keys": []J{}, "PublicKey": "", "BrokenSKL": 0,
		"2faStatus": 0, "State": r.state, "TwoFactorRequiredTime": nil, "SSO": 0, "Unprivatization": unprivatizationJSON(q, r.id), "Flags": 0,
	}
	// When the organization's two-factor requirement is enforced for this
	// member (org_2fa_enforce.go).
	if o := s.twoFactorRequired(r.orgID); o.req != 0 {
		if deadline, ok := s.twoFactorDeadline(o, r.role, r.created, r.twoFactorGrace); ok {
			out["TwoFactorRequiredTime"] = deadline
		}
	}

	if r.owner {
		out["Subscriber"] = 1
	}
	if !r.userID.Valid {
		out["State"] = memberStateInvited
		if withAddresses {
			out["Addresses"] = []J{}
		}
		return out, nil
	}
	uid := r.userID.String
	if uid == selfUserID {
		out["Self"] = 1
	}
	used, err := s.usedSpace(q, uid)
	if err != nil {
		return nil, err
	}
	out["UsedSpace"] = used
	// An authenticator app counts once it is confirmed, not while a secret
	// waits for its first code.
	twoFA, err := s.twoFactorEnabled(uid)
	if err != nil {
		return nil, err
	}
	out["2faStatus"] = twoFA

	// The user keys: the organization's copy for readable members, so that
	// admins can unlock them; for private members only that keys exist.
	rows, err := q.Query(`SELECT k.id, k.private_key, k.is_primary, k.active, mk.org_private_key, mk.org_token FROM user_keys k
		LEFT JOIN org_member_keys mk ON mk.key_id=k.id WHERE k.user_id=? ORDER BY k.active DESC, k.is_primary DESC`, uid)
	if err != nil {
		return nil, err
	}
	keys := []J{}
	for rows.Next() {
		var id, pk string
		var primary, active int
		var orgPK, orgToken sql.NullString
		if err := rows.Scan(&id, &pk, &primary, &active, &orgPK, &orgToken); err != nil {
			rows.Close()
			return nil, err
		}
		k := J{"ID": id, "Primary": primary, "Active": active, "Version": 3, "Flags": 3}
		if r.private == 0 && orgPK.Valid {
			k["PrivateKey"], k["Token"] = orgPK.String, orgToken.String
		} else {
			k["PrivateKey"] = pk
		}
		if pub, err := armoredPublicKey(pk); err == nil {
			if key, err := crypto.NewKeyFromArmored(pub); err == nil {
				k["Fingerprint"] = key.GetFingerprint()
				k["Fingerprints"] = []string{key.GetFingerprint()}
				if primary == 1 {
					out["PublicKey"] = pub
				}
			}
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out["Keys"] = keys
	if withAddresses {
		arows, err := q.Query(`SELECT id, email FROM addresses WHERE user_id=? ORDER BY ord`, uid)
		if err != nil {
			return nil, err
		}
		addrs := []J{}
		for arows.Next() {
			var id, email string
			if err := arows.Scan(&id, &email); err != nil {
				arows.Close()
				return nil, err
			}
			addrs = append(addrs, J{"ID": id, "Email": publicEmail(email), "Status": 1, "Type": 1, "Permissions": 7})
		}
		arows.Close()
		if err := arows.Err(); err != nil {
			return nil, err
		}
		out["Addresses"] = addrs
	}
	return out, nil
}

func (s *Server) listOrgMembers(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Multi-user support is not enabled on this server")
	}
	org, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > 500 {
		size = 500
	}
	if page < 0 {
		page = 0
	}
	withAddresses := q.Get("IncludeAddresses") == "1"
	where, args := `m.org_id=?`, []any{org.id}
	// Without the role that may read users, the list holds only the caller.
	if ok, err := c.orgAdminMay(c.db(), org, "account.user.read"); err != nil {
		return nil, err
	} else if !ok {
		where, args = `m.id=?`, []any{org.memberID}
	}
	var total int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM org_members m WHERE `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := c.db().Query(`SELECT `+memberColumns+` FROM org_members m LEFT JOIN users u ON u.id=m.user_id
		WHERE `+where+` ORDER BY m.owner DESC, m.created, m.id LIMIT ? OFFSET ?`, append(args, size, page*size)...)
	if err != nil {
		return nil, err
	}
	var list []memberRow
	for rows.Next() {
		r, err := scanMember(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, r := range list {
		j, err := s.memberJSON(c.db(), r, c.userID, withAddresses)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return J{"Members": out, "Total": total}, nil
}

func (s *Server) getMember(c *ctx) (J, error) {
	_, r, err := c.memberOf(c.r.PathValue("id"), false)
	if err != nil {
		return nil, err
	}
	j, err := s.memberJSON(c.db(), r, c.userID, false)
	if err != nil {
		return nil, err
	}
	return J{"Member": j}, nil
}

func (s *Server) getSelfMember(c *ctx) (J, error) {
	if !s.planEnabled() {
		return nil, errf(http.StatusUnprocessableEntity, codeNotExists, "You are not a member of an organization")
	}
	_, r, err := c.memberOf("me", false)
	if err != nil {
		return nil, err
	}
	j, err := s.memberJSON(c.db(), r, c.userID, false)
	if err != nil {
		return nil, err
	}
	return J{"Member": j}, nil
}

// listUserOrganizations lists the organizations the user belongs to: one.
func (s *Server) listUserOrganizations(c *ctx) (J, error) {
	if !s.planEnabled() {
		return J{"Organizations": []J{}}, nil
	}
	org, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var name string
	var members int
	c.db().QueryRow(`SELECT name, (SELECT COUNT(*) FROM org_members WHERE org_id=?1) FROM organizations WHERE id=?1`, org.id).Scan(&name, &members)
	addrIDs := []string{}
	rows, err := c.db().Query(`SELECT id FROM addresses WHERE user_id=? ORDER BY ord`, c.userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		addrIDs = append(addrIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	p, err := s.orgPlan(c.db(), org.id)
	if err != nil {
		return nil, err
	}
	return J{"Organizations": []J{{
		"MemberRole": org.role, "MemberState": memberStateEnabled, "MaxMembers": p.MaxMembers, "Status": 1,
		"UsedMembers": members, "OrganizationID": org.id, "OrganizationName": name, "IsPrimary": true, "AddressIDs": addrIDs,
	}}}, nil
}

// createMember creates a sub-user: an account in the organization that
// signs in with the password the admin chose (its SRP verifier is in Auth).
// Its keys and addresses are added next.
func (s *Server) createMember(c *ctx) (J, error) {
	var req struct {
		Name              string
		Private           int
		MaxSpace          int64
		MaxVPN            int64
		MaxAI             int64
		MaxLumo           int64
		TemporaryPassword bool
		Auth              *srpAuth
		Invitation        *memberInvitation
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, err := c.requireOrgAdminFor("account.user.create")
	if err != nil {
		return nil, err
	}
	if err := c.requirePasswordScope(req.srpProof); err != nil {
		return nil, err
	}
	name, err := validMemberName(req.Name)
	if err != nil {
		return nil, err
	}
	if req.Invitation != nil {
		return s.inviteNewMember(c, org, name, req.MaxSpace, req.MaxVPN, req.MaxAI, req.MaxLumo, req.Invitation)
	}
	if req.Auth == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"Login links are not supported: create the user with a password, or invite them by email")
	}
	if req.Private != 0 && req.Private != 1 {
		return nil, errBadInput
	}
	salt, verifier, err := req.Auth.decode()
	if err != nil {
		return nil, err
	}
	memberID, userID := store.NewID(), store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := s.checkOrgCapacity(tx, org.id, req.MaxSpace, ""); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,'',?,?)`,
			userID, "member-"+memberID, name, salt, verifier, req.MaxSpace, store.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,temporary_password,created)
			VALUES(?,?,?,?,?,1,0,?,?,?,?,?)`, memberID, org.id, userID, memberRoleMember, req.Private, max(req.MaxVPN, 0), max(req.MaxAI, 0), max(req.MaxLumo, 0),
			boolInt(req.TemporaryPassword), store.Now()); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.getMember(c.withPath("id", memberID))
}

// noMember is passed to checkOrgCapacity as exceptMember when storage is
// shared out to something other than a member: no member is left out of the
// sum, and no seat is taken.
const noMember = "-"

// checkOrgCapacity checks that the organization has room for one more
// member (when exceptMember is empty) and for maxSpace more storage. The
// pool is shared between the members and the organization's shared drives.
func (s *Server) checkOrgCapacity(tx *sql.Tx, orgID string, maxSpace int64, exceptMember string) error {
	// Two admins sharing out storage at once must see each other's shares.
	if err := store.Lock(tx, "org:"+orgID); err != nil {
		return err
	}
	p, err := s.orgPlan(tx, orgID)
	if err != nil {
		return err
	}
	if maxSpace < 0 {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid storage")
	}
	members, assigned, err := orgAssignedSpace(tx, orgID, exceptMember)
	if err != nil {
		return err
	}
	if exceptMember == "" && members >= p.MaxMembers {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The organization has no users left")
	}
	if assigned+maxSpace > p.OrgMaxSpace {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Not enough storage left in the organization")
	}
	return nil
}

// orgAssignedSpace counts an organization's members, but exceptMember, and
// the storage given out of its pool: to its members, to the invitations
// they have not accepted yet, and to its shared drives.
func orgAssignedSpace(q querier, orgID, exceptMember string) (members, assigned int64, err error) {
	if err := q.QueryRow(`SELECT COUNT(*), COALESCE(SUM(COALESCE(u.max_space, m.invite_max_space, 0)),0) FROM org_members m
		LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=? AND m.id<>?`, orgID, exceptMember).Scan(&members, &assigned); err != nil {
		return 0, 0, err
	}
	var drives int64
	if err := q.QueryRow(`SELECT COALESCE(SUM(max_space),0) FROM volumes WHERE org_id=? AND state=1`, orgID).Scan(&drives); err != nil {
		return 0, 0, err
	}
	return members, assigned + drives, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// withPath returns a copy of the request context with a path value set.
func (c *ctx) withPath(name, value string) *ctx {
	r := c.r.Clone(c.r.Context())
	r.SetPathValue(name, value)
	cc := *c
	cc.r = r
	return &cc
}

func (s *Server) memberAddressAvailable(c *ctx) (J, error) {
	var req struct{ Local, Domain string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if _, err := c.requireOrgAdminFor("account.user.create"); err != nil {
		return nil, err
	}
	email, err := c.memberEmail(req.Local, req.Domain)
	if err != nil {
		return nil, err
	}
	taken, err := s.nameTaken(email)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, errf(http.StatusConflict, codeEmailTaken, "Email address already used")
	}
	return J{}, nil
}

// memberEmail checks and joins the parts of a new member address: any email
// address (memberEmails) on a domain no other organization claims
// (org_domain_claims.go), or one on the server's domain.
func (c *ctx) memberEmail(local, domain string) (string, error) {
	local, domain = strings.TrimSpace(local), strings.ToLower(strings.TrimSpace(domain))
	if strings.EqualFold(domain, c.domain()) {
		if !usernameRE.MatchString(local) {
			return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid address")
		}
		return strings.ToLower(local) + "@" + strings.ToLower(c.domain()), nil
	}
	if !c.s.memberEmails() {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "This domain is not available")
	}
	email := strings.ToLower(local) + "@" + domain
	if !emailLocalRE.MatchString(local) || !emailDomainRE.MatchString(domain) || len(email) > maxEmailLength {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid address")
	}
	// A domain another organization claimed is theirs: answered as any
	// domain that is not available, so the answer does not name the owner.
	if taken, err := domainClaimedByOther(c.db(), domain, c.tenantID); err != nil {
		return "", err
	} else if taken {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "This domain is not available")
	}
	return email, nil
}

// The parts of an email address a member may be named by: a dot-atom local
// part and a host name with a top-level domain.
var (
	emailLocalRE  = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+/=?^_{|}~-]+(\.[A-Za-z0-9!#$%&'*+/=?^_{|}~-]+)*$`)
	emailDomainRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
)

const maxEmailLength = 254

func (s *Server) listMemberAddresses(c *ctx) (J, error) {
	_, r, err := c.memberOf(c.r.PathValue("id"), false)
	if err != nil {
		return nil, err
	}
	if !r.userID.Valid {
		return J{"Addresses": []J{}, "Total": 0}, nil
	}
	all, err := s.getAddresses(&ctx{s: s, w: c.w, r: c.r, userID: r.userID.String})
	if err != nil {
		return nil, err
	}
	list := all["Addresses"].([]J)
	s.addOrgSignatures(list)
	return J{"Addresses": list, "Total": len(list)}, nil
}

// addOrgSignatures adds the organization signatures of member address keys.
func (s *Server) addOrgSignatures(addresses []J) {
	for _, a := range addresses {
		keys, _ := a["Keys"].([]J)
		for _, k := range keys {
			var sig string
			if err := s.st.DB.QueryRow(`SELECT org_signature FROM org_address_keys WHERE key_id=?`, k["ID"]).Scan(&sig); err == nil {
				k["OrgSignature"] = sig
			}
		}
	}
}

func (s *Server) createMemberAddress(c *ctx) (J, error) {
	var req struct {
		Local, Domain string
		DisableE2EE   bool
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if !r.userID.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user has not joined yet")
	}
	email, err := c.memberEmail(req.Local, req.Domain)
	if err != nil {
		return nil, err
	}
	if r.id == org.memberID && !s.addressVouched(c.db(), org.id, email) {
		on, err := s.orgSettingOn(org.id, "SelfOutsideAddressesDisabled")
		if err != nil {
			return nil, err
		}
		if on {
			return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
				"Your organization does not let administrators add an outside address to their own account")
		}
	}
	uid := r.userID.String
	// A person added through our single sign-on already has their address;
	// the app adds it again for a private user.
	var existing string
	if err := s.st.DB.QueryRowContext(c.Context(), `SELECT a.id FROM addresses a JOIN users u ON u.id=a.user_id WHERE a.user_id=? AND a.email=? AND u.sso=1`, uid, email).Scan(&existing); err == nil {
		return s.addressByID(&ctx{s: s, w: c.w, r: c.r, userID: uid}, existing)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := s.enrolRealmAddress(c, org.id, uid, email); err != nil {
		return nil, err
	}
	addrID := store.NewID()
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE name=?1`, email).Scan(&n); err != nil || n > 0 {
			if err == nil {
				err = errf(http.StatusConflict, codeEmailTaken, "Email address already used")
			}
			return err
		}
		var ord int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(ord),0)+1 FROM addresses WHERE user_id=?`, uid).Scan(&ord); err != nil {
			return err
		}
		vouched := s.addressVouched(tx, org.id, email)
		// An unvouched outside address stays out of key transparency, so
		// another organization may attach another spelling of it.
		if vouched {
			if err := s.checkAddressFree(tx, email); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord,unvouched) VALUES(?,?,?,?,?)`, addrID, uid, email, ord,
			boolInt(!vouched)); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return errf(http.StatusConflict, codeEmailTaken, "Email address already used")
			}
			return err
		}
		// A new member signs in with their first address; their login
		// name becomes that address too.
		if ord == 1 {
			if _, err := tx.Exec(`UPDATE users SET name=? WHERE id=? AND name=?`, email, uid, "member-"+r.id); err != nil {
				return err
			}
		}
		if err := addUserEvent(tx, uid, userEventUser); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.addressByID(&ctx{s: s, w: c.w, r: c.r, userID: uid}, addrID)
}

func (s *Server) orderMemberAddresses(c *ctx) (J, error) {
	var req struct{ AddressIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	_, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if !r.userID.Valid {
		return nil, errNotFound
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		for i, id := range req.AddressIDs {
			res, err := tx.Exec(`UPDATE addresses SET ord=? WHERE id=? AND user_id=?`, i+1, id, r.userID.String)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return errf(http.StatusUnprocessableEntity, codeNotExists, "Address not found")
			}
		}
		return addUserEvent(tx, r.userID.String, userEventUser)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// setupMemberKeys stores a new member's first user key (the member's copy,
// locked with their password, and the organization's copy) and its address
// keys.
func (s *Server) setupMemberKeys(c *ctx) (J, error) {
	var req struct {
		KeySalt     string
		AddressKeys []struct {
			AddressID, PrivateKey, Token, Signature, OrgSignature string
			SignedKeyList                                         *signedKeyList
		}
		UserKey struct{ PrivateKey, OrgPrivateKey, OrgToken string }
		Auth    *srpAuth
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if !r.userID.Valid || r.private == 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Keys of this user are set up by the user")
	}
	if salt, err := base64.StdEncoding.DecodeString(req.KeySalt); err != nil || len(salt) != 16 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key salt")
	}
	if k, err := parseLockedKey(req.UserKey.PrivateKey); err != nil {
		return nil, err
	} else if keyVersion(k) != 4 {
		// As at sign-up: post-quantum (v6) keys come with the upgrade (keys_pqc.go).
		return nil, errV6NotEnabled()
	}
	if err := sameKey(req.UserKey.OrgPrivateKey, req.UserKey.PrivateKey); err != nil {
		return nil, err
	}
	if req.UserKey.OrgToken == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The organization copy needs a token")
	}
	var srpSalt, verifier []byte
	if req.Auth != nil {
		if srpSalt, verifier, err = req.Auth.decode(); err != nil {
			return nil, err
		}
	}
	uid := r.userID.String
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=?`, uid).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeKeysAlreadySet, "Keys are already set up")
		}
		var private int
		if err := tx.QueryRow(`SELECT private FROM org_members WHERE id=?`, r.id).Scan(&private); err != nil {
			return err
		}
		if private == 1 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Keys of this user are set up by the user")
		}
		keyID := store.NewID()
		if _, err := tx.Exec(`INSERT INTO user_keys(id,user_id,private_key,is_primary) VALUES(?,?,?,1)`, keyID, uid, req.UserKey.PrivateKey); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO org_member_keys(key_id,org_private_key,org_token) VALUES(?,?,?)`, keyID, req.UserKey.OrgPrivateKey, req.UserKey.OrgToken); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET key_salt=? WHERE id=?`, req.KeySalt, uid); err != nil {
			return err
		}
		if verifier != nil {
			if _, err := tx.Exec(`UPDATE users SET srp_salt=?, srp_verifier=? WHERE id=?`, srpSalt, verifier, uid); err != nil {
				return err
			}
		}
		inputs := make([]addressKeyInput, 0, len(req.AddressKeys))
		for i, ak := range req.AddressKeys {
			in := addressKeyInput{AddressID: ak.AddressID, PrivateKey: ak.PrivateKey, Token: ak.Token, Signature: ak.Signature, Primary: boolInt(i == 0), SignedKeyList: ak.SignedKeyList}
			inputs = append(inputs, in)
			id, err := s.insertAddressKey(tx, uid, in)
			if err != nil {
				return err
			}
			if ak.OrgSignature != "" {
				if _, err := tx.Exec(`INSERT INTO org_address_keys(key_id,org_signature) VALUES(?,?)`, id, ak.OrgSignature); err != nil {
					return err
				}
			}
		}
		if err := s.recordSetupSKLs(tx, inputs); err != nil {
			return err
		}
		if err := addUserEvent(tx, uid, userEventUser); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.getMember(c)
}

// createMemberAddressKey adds a key to one of a member's addresses.
func (s *Server) createMemberAddressKey(c *ctx) (J, error) {
	var req struct {
		AddressID, PrivateKey, Token, Signature, OrgSignature string
		Primary                                               int
		SignedKeyList                                         *signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if !r.userID.Valid || r.private == 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Keys of this user are set up by the user")
	}
	var id string
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		if id, err = s.insertAddressKey(tx, r.userID.String, addressKeyInput{AddressID: req.AddressID, PrivateKey: req.PrivateKey, Token: req.Token, Signature: req.Signature, Primary: req.Primary}); err != nil {
			return err
		}
		if err := s.recordSKL(tx, req.AddressID, req.SignedKeyList); err != nil {
			return err
		}
		if req.OrgSignature != "" {
			if _, err := tx.Exec(`INSERT INTO org_address_keys(key_id,org_signature) VALUES(?,?)`, id, req.OrgSignature); err != nil {
				return err
			}
		}
		if err := addUserEvent(tx, r.userID.String, userEventUser); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return J{"MemberKey": J{"ID": id, "Primary": req.Primary, "Active": 1, "Version": 3, "PrivateKey": req.PrivateKey, "Token": req.Token, "Signature": req.Signature}}, nil
}

func (s *Server) setMemberName(c *ctx) (J, error) {
	var req struct{ Name string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxMemberNameLength {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid name")
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if !r.userID.Valid {
			return errNotFound
		}
		_, err := tx.Exec(`UPDATE users SET display_name=? WHERE id=?`, name, r.userID.String)
		return err
	})
}

func (s *Server) setMemberQuota(c *ctx) (J, error) {
	var req struct{ MaxSpace int64 }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		// Storage from a tier is changed where the tier comes from
		// (org_storage_tiers.go); checked under the lock tier changes take.
		if err := store.Lock(tx, "org:"+org.id); err != nil {
			return err
		}
		if err := memberOnTier(tx, r.id); err != nil {
			return err
		}
		if err := s.checkOrgCapacity(tx, org.id, req.MaxSpace, r.id); err != nil {
			return err
		}
		if !r.userID.Valid {
			_, err := tx.Exec(`UPDATE org_members SET invite_max_space=? WHERE id=?`, req.MaxSpace, r.id)
			return err
		}
		_, err := tx.Exec(`UPDATE users SET max_space=? WHERE id=?`, req.MaxSpace, r.userID.String)
		return err
	})
}

func (s *Server) setMemberLimit(column, field string) handler {
	return func(c *ctx) (J, error) {
		var req map[string]int64
		if err := c.body(&req); err != nil {
			return nil, err
		}
		v, ok := req[field]
		if !ok || v < 0 {
			return nil, errBadInput
		}
		return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
			_, err := tx.Exec(`UPDATE org_members SET `+column+`=? WHERE id=?`, v, r.id)
			return err
		})
	}
}

func (s *Server) setMemberState(state int) handler {
	return func(c *ctx) (J, error) {
		// An organization on our single sign-on disables the person there
		// too (idp_realm_members.go).
		if org, r, err := c.memberOf(c.r.PathValue("id"), true); err == nil && !r.owner && r.id != org.memberID {
			action := "disable"
			if state == memberStateEnabled {
				action = "enable"
			}
			if err := s.realmFollowMember(c, org.id, r, action); err != nil {
				return nil, err
			}
		}
		return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
			if r.owner || r.id == org.memberID {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot disable yourself or the organization's owner")
			}
			// A pending invitation has no account to disable, and enabling
			// it would turn it into a member with no account; withdraw it
			// instead (DELETE /core/v4/members/{id}).
			if !r.userID.Valid {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user has not joined yet")
			}
			if _, err := tx.Exec(`UPDATE org_members SET state=? WHERE id=?`, state, r.id); err != nil {
				return err
			}
			// Disabled, the member is signed out everywhere and cannot sign
			// in again until enabled (signInRefusal).
			if state == memberStateDisabled && r.userID.Valid {
				return endUserSessionsTx(tx, r.userID.String)
			}
			return nil
		})
	}
}

// setMemberRole makes a member an admin or a plain member. A new admin of
// a passwordless organization comes with their copy of the organization
// key token: an activation for a readable member, an invitation for a
// private one.
func (s *Server) setMemberRole(c *ctx) (J, error) {
	var req struct {
		Role                      int
		OrganizationKeyActivation *orgKeyToken
		OrganizationKeyInvitation *orgKeyToken
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Role != memberRoleMember && req.Role != memberRoleAdmin {
		return nil, errBadInput
	}
	// Making an admin grants the Owner role (syncRolesWithAdmin), so only an
	// Owner changes who is an admin.
	if _, err := c.requireOrgAdminFor("account.role.assign"); err != nil {
		return nil, err
	}
	if err := c.requirePasswordScope(req.srpProof); err != nil {
		return nil, err
	}
	return s.updateOrgMember(c, func(tx *sql.Tx, org orgMembership, r memberRow) error {
		if r.owner && req.Role != memberRoleAdmin {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The organization's owner stays an admin")
		}
		if !r.userID.Valid {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The user has not joined yet")
		}
		// An administrator made by the realm keeps the roles the realm
		// gives; this route only hands them the organization key, and only
		// when one of those roles needs it.
		if byIdP, err := adminByRealm(tx, r.id); err != nil {
			return err
		} else if byIdP {
			stored, err := storedRoles(tx, r.id)
			if err != nil {
				return err
			}
			if req.Role != memberRoleAdmin || !holdsOrgKeyRole(stored) {
				return errRealmManaged
			}
		}
		if err := syncRolesWithAdmin(tx, r.id, req.Role == memberRoleAdmin); err != nil {
			return err
		}
		if req.Role == memberRoleMember {
			if err := handOverHeldVolumes(tx, org.id, r.userID.String); err != nil {
				return err
			}
			err := demoteMember(tx, r.id)
			if err == nil {
				err = addUserEvent(tx, r.userID.String, userEventUser)
			}
			return err
		}
		if _, err := tx.Exec(`UPDATE org_members SET role=2, org_key_state=? WHERE id=?`, orgKeyMissing, r.id); err != nil {
			return err
		}
		t, state := req.OrganizationKeyActivation, orgKeyActive
		if t == nil {
			t, state = req.OrganizationKeyInvitation, orgKeyPending
		}
		if t != nil && r.id == org.memberID {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Another administrator who holds the organization key has to give it to you")
		}
		if t != nil {
			var token sql.NullString
			if err := tx.QueryRow(`SELECT token FROM organizations WHERE id=?`, org.id).Scan(&token); err != nil {
				return err
			}
			msg, err := crypto.NewPGPMessageFromArmored(token.String)
			if err != nil {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The organization has no passwordless key")
			}
			split, err := msg.SplitMessage()
			if err != nil {
				return err
			}
			t.MemberID = r.id
			if err := s.storeAdminToken(tx, org.id, *t, split.GetBinaryDataPacket(), state); err != nil {
				return err
			}
		}
		return addUserEvent(tx, r.userID.String, userEventUser)
	})
}

// updateMember runs an admin's change to a member and answers the member.
func (s *Server) updateOrgMember(c *ctx, fn func(*sql.Tx, orgMembership, memberRow) error) (J, error) {
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := fn(tx, org, r); err != nil {
			return err
		}
		if r.userID.Valid {
			if err := addUserEvent(tx, r.userID.String, userEventOrg); err != nil {
				return err
			}
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return s.getMember(c)
}

// deleteMember removes a sub-user from the organization and closes their
// account: sessions, keys, addresses and sign-in are removed. Their files
// stay on disk until the operator removes them (see docs/self-hosting.md).
func (s *Server) deleteMember(c *ctx) (J, error) {
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	// The password proof, if any, comes in the body of the DELETE.
	var proof srpProof
	if c.r.ContentLength != 0 {
		_ = c.body(&proof)
	}
	if err := c.requirePasswordScope(proof); err != nil {
		return nil, err
	}
	if r.owner || r.id == org.memberID {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "You cannot delete yourself or the organization's owner")
	}
	// A legal hold refuses before anything changes, in the realm too; it is
	// checked again in the transaction.
	if r.userID.Valid {
		if err := refuseIfUserHeld(c.db(), r.userID.String); err != nil {
			return nil, err
		}
	}
	// Out of our single sign-on first, so they cannot sign in again and come
	// back as a new member (idp_realm_members.go).
	if err := s.realmFollowMember(c, org.id, r, "delete"); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if r.userID.Valid {
			if err := refuseIfUserHeld(tx, r.userID.String); err != nil { // org_holds.go
				return err
			}
		}
		invited := joinedByInvitation(tx, r.id)
		if r.userID.Valid {
			if err := handOverOrgVolumes(tx, org.id, r.userID.String, c.userID); err != nil {
				return err
			}
			if err := endSessionsOpenedAsMembers(tx, r.userID.String); err != nil {
				return err
			}
		}
		// The link in an invitation email no longer signs in a user who
		// was removed before joining.
		for _, q := range []string{`DELETE FROM org_unprivatizations WHERE member_id=?`, `DELETE FROM org_invited_members WHERE member_id=?`,
			`DELETE FROM org_role_assignments WHERE member_id=?`, `DELETE FROM org_join_tokens WHERE member_id=?`} {
			if _, err := tx.Exec(q, r.id); err != nil {
				return err
			}
		}
		if r.userID.Valid && invited {
			// A member who joined with their own account keeps it: they are
			// only taken out of the organization.
			uid := r.userID.String
			if err := stripOrgAccess(tx, org.id, uid); err != nil {
				return err
			}
			if err := detachOrgAddresses(tx, org.id, uid); err != nil {
				return err
			}
			if err := addUserEvent(tx, uid, userEventOrg); err != nil {
				return err
			}
		} else if r.userID.Valid {
			uid := r.userID.String
			// The account stays on the server, closed: its own public
			// links, Drive and Calendar, end with it, in the
			// organization's audit log (F1).
			if err := removeClosedAccountLinks(tx, org.id, uid, c.userID); err != nil {
				return err
			}
			// Its calendar members name the addresses deleted below.
			if err := closeAccountCalendars(tx, uid); err != nil {
				return err
			}
			for _, q := range []string{
				`DELETE FROM sessions WHERE user_id=?`,
				`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=?)`,
				`DELETE FROM address_keys WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
				`DELETE FROM address_settings WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
				`DELETE FROM signed_key_lists WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
				`DELETE FROM kt_verified_epochs WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
				`DELETE FROM addresses WHERE user_id=?`,
				`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id=?)`,
				// No recovery phrase either: a closed account must not open
				// again, or its shares would count as the organization's
				// (org_share_succession.go).
				`DELETE FROM mnemonic_keys WHERE user_id=?`,
				`DELETE FROM mnemonics WHERE user_id=?`,
			} {
				if _, err := tx.Exec(q, uid); err != nil {
					return err
				}
			}
			// The account can no longer sign in: its name is freed and its
			// verifier replaced with one no password matches.
			// closed_org keeps the organization's say over the shares the
			// account held (org_share_succession.go).
			if _, err := tx.Exec(`UPDATE users SET name=?, srp_verifier=?, closed_org=? WHERE id=?`, "deleted-"+uid, make([]byte, 256), org.id, uid); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM org_members WHERE id=?`, r.id); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) revokeMemberSessions(c *ctx) (J, error) {
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	// Only an Owner signs another administrator out.
	if err := c.managesMember(c.db(), org, c.r.PathValue("id")); err != nil {
		return nil, err
	}
	if r.userID.Valid && r.userID.String != c.userID {
		if err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error { return endUserSessionsTx(tx, r.userID.String) }); err != nil {
			return nil, err
		}
	}
	return J{}, nil
}

// listDomains lists the organization's domains: the server's own.
func (s *Server) listDomains(c *ctx) (J, error) {
	if !s.planEnabled() {
		return J{"Domains": []J{}, "Total": 0}, nil
	}
	org, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	d := c.domain()
	return J{"Domains": []J{{
		"ID": "domain-" + org.id, "DomainName": d, "VerifyCode": "", "DkimPublicKey": "", "State": 1,
		"CheckTime": org.created, "LastActiveTime": org.created, "WarnTime": 0, "VerifyState": 2, "MxState": 3,
		"SpfState": 3, "DKIM": J{"State": 4, "Config": []J{}}, "DmarcState": 3,
		"Flags": J{"mail-intent": true, "sso-intent": false, "dark-web-monitoring": false, "external-address": false},
	}}, "Total": 1}, nil
}
