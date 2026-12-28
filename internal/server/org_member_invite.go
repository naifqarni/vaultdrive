package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Users invited by email. The admin's Add user form sends POST
// /core/v4/members with an Invitation instead of a password. The server
// makes the account, without keys or a usable password, and emails a link
// to the Account app's /join page. The link signs the user in once (POST
// /core/v4/auth/jwt) to choose a password and make their keys (POST
// /core/v4/keys/setup), after which they sign in like anyone else.
//
// Invited users are private by default (Config.InvitedUsers): their keys
// stay their own and the organization gets no copy, so admins cannot read
// their files. With InvitedUsersManaged, the server keeps the app's choice
// and a user who is not private gives the organization a copy of their key
// as they join, which the admin's app picks up (state ready).

// InvitedUsersManaged (Config.InvitedUsers) lets the organization manage the
// keys of invited users the admin did not make private.
const InvitedUsersManaged = "managed"

// joinLinkTTL is how long the link in an invitation email works.
const joinLinkTTL = 7 * 24 * time.Hour

// invitedPrivate reports whether a new invited user is private.
func (s *Server) invitedPrivate(asked bool) bool {
	return asked || !strings.EqualFold(strings.TrimSpace(s.cfg.InvitedUsers), InvitedUsersManaged)
}

type memberInvitation struct {
	Email, Data, Signature string
	PrivateIntent          bool
}

// inviteNewMember creates an invited user and emails them their link.
func (s *Server) inviteNewMember(c *ctx, org orgMembership, name string, maxSpace, maxVPN, maxAI, maxLumo int64, inv *memberInvitation) (J, error) {
	if s.cfg.Mailer == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This server has no email set up (SMTP), so it cannot send invitations. Create the user with a password instead")
	}
	invitee := normEmail(inv.Email)
	if local, domain, ok := cutLastAt(invitee); !ok || !emailLocalRE.MatchString(local) || !emailDomainRE.MatchString(domain) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid invitation email")
	}
	if !s.mailable(c, invitee) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This server cannot send email to addresses on its own domain")
	}
	// The address the user gets is the one in the signed invitation data
	// (the invitation email itself when users are named by email). A
	// private invitation from the app comes without it: the app adds the
	// address next, as for a private user created with a password.
	var data struct{ Address string }
	if inv.Data != "" {
		if err := json.Unmarshal([]byte(inv.Data), &data); err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid invitation data")
		}
	}
	var address string
	if !inv.PrivateIntent {
		if inv.Data == "" || inv.Signature == "" {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The invitation needs signed data")
		}
		local, domain, ok := cutLastAt(strings.TrimSpace(data.Address))
		if !ok {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid invitation address")
		}
		a, err := c.memberEmail(local, domain)
		if err != nil {
			return nil, err
		}
		address = a
	}
	// People on the sign-in domain of an organization on our single sign-on
	// are added there instead (idp_realm_members.go).
	signIn := address
	if signIn == "" {
		signIn = invitee
	}
	if j, done, err := s.inviteRealmMember(c, org, name, signIn, maxSpace, maxVPN, maxAI, maxLumo); done {
		return j, err
	}
	private := s.invitedPrivate(inv.PrivateIntent)
	memberID, userID := store.NewID(), store.NewID()
	token := newToken()
	err := s.st.TxContext(c.bg(), func(tx *sql.Tx) error {
		if err := s.checkOrgCapacity(tx, org.id, maxSpace, ""); err != nil {
			return err
		}
		var hasKey int
		tx.QueryRow(`SELECT COUNT(*) FROM organizations WHERE id=? AND private_key IS NOT NULL`, org.id).Scan(&hasKey)
		if hasKey == 0 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up the organization key first")
		}
		login := "member-" + memberID
		if address != "" {
			login = address
			taken := 0
			tx.QueryRow(`SELECT (SELECT COUNT(*) FROM users WHERE name=?1)+(SELECT COUNT(*) FROM addresses WHERE email=?1)`, address).Scan(&taken)
			if taken > 0 {
				return errf(http.StatusConflict, codeEmailTaken, "Email address already used")
			}
		}
		// No password yet: a random verifier nobody can sign in with,
		// replaced when the user joins.
		salt, verifier := make([]byte, 10), make([]byte, 256)
		rand.Read(salt)
		rand.Read(verifier)
		verifier[255] = 0
		if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,'',?,?)`,
			userID, login, name, salt, verifier, maxSpace, store.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,max_ai,max_lumo,temporary_password,created)
			VALUES(?,?,?,?,?,1,0,?,?,?,0,?)`, memberID, org.id, userID, memberRoleMember, boolInt(private), max(maxVPN, 0), max(maxAI, 0), max(maxLumo, 0),
			store.Now()); err != nil {
			return err
		}
		if address != "" {
			// The address is the admin's choice (the invitation data), the
			// link goes to the invitation email. Only when the two are the
			// same, and the user is private (nobody but the holder of the
			// link can choose the password), does joining prove the mailbox
			// is theirs. Otherwise an outside address is unproven, as one
			// an admin adds to a member (createMemberAddress): an admin
			// could invite "ceo@other.example" with the link sent to
			// themselves.
			proven := private && address == invitee
			vouched := proven || s.addressVouched(tx, org.id, address)
			// An unvouched address stays out of key transparency, so it
			// takes no spelling from anyone (checkAddressFree).
			if vouched {
				if err := s.checkAddressFree(tx, address); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord,unvouched) VALUES(?,?,?,1,?)`, store.NewID(), userID, address,
				boolInt(!vouched)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,invitation_data,invitation_signature,private_intent,created)
			VALUES(?,?,?,?,?,?,?,?)`, memberID, unprivPending, primaryEmail(tx, c.userID), invitee,
			nullIfEmpty(inv.Data), nullIfEmpty(inv.Signature), boolInt(private), store.Now()); err != nil {
			return err
		}
		if err := setJoinToken(tx, memberID, userID, token); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	s.mailJoinLink(c, org.id, invitee, token)
	return s.getMember(c.withPath("id", memberID))
}

func cutLastAt(email string) (local, domain string, ok bool) {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return "", "", false
	}
	return email[:at], email[at+1:], true
}

// setJoinToken stores the link about to be emailed to an invited user,
// in place of any earlier one; its 7 days start now.
func setJoinToken(tx *sql.Tx, memberID, userID, token string) error {
	now := time.Now()
	_, err := tx.Exec(`INSERT INTO org_join_tokens(member_id,user_id,token_hash,expires,sent_at) VALUES(?,?,?,?,?)
		ON CONFLICT(member_id) DO UPDATE SET token_hash=excluded.token_hash, expires=excluded.expires, sent_at=excluded.sent_at`,
		memberID, userID, hashToken(token), now.Add(joinLinkTTL).Unix(), now.Unix())
	return err
}

// holdJoinToken marks an invited user as waiting for a link that has not
// been emailed (sent_at 0). Its token is random and thrown away, so the
// row signs nobody in; setJoinToken replaces it when the link is sent.
func holdJoinToken(tx *sql.Tx, memberID, userID string) error {
	_, err := tx.Exec(`INSERT INTO org_join_tokens(member_id,user_id,token_hash,expires,sent_at) VALUES(?,?,?,?,0)`,
		memberID, userID, hashToken(newToken()), time.Now().Add(joinLinkTTL).Unix())
	return err
}

// mailJoinLink emails an invited user the link that lets them join.
func (s *Server) mailJoinLink(c *ctx, orgID, invitee, token string) {
	var orgName string
	c.db().QueryRow(`SELECT name FROM organizations WHERE id=?`, orgID).Scan(&orgName)
	inviter := primaryEmail(c.db(), c.userID)
	link := appURLFrom(s.orgSiteURLOrServerFor(c, orgID), "account") + "/join#token=" + token
	subject, body := orgJoinMail(s.mailLang(c.db(), invitee, c.userID), s.brand(), inviter, strings.TrimSpace(orgName), link, invitee)
	s.queueMail(mailOrgInvite, invitee, subject, body)
}

// resendJoinLink emails a new link to an invited user who has not joined.
func (s *Server) resendJoinLink(c *ctx) (J, error) {
	org, r, err := c.memberOf(c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	if s.cfg.Mailer == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server has no email set up (SMTP), so it cannot send invitations")
	}
	u, ok, err := getUnpriv(c.db(), r.id)
	if err != nil {
		return nil, err
	}
	var pending int
	c.db().QueryRow(`SELECT COUNT(*) FROM org_join_tokens WHERE member_id=?`, r.id).Scan(&pending)
	if !ok || pending == 0 || !r.userID.Valid {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This user has already joined")
	}
	token := newToken()
	if err := s.st.TxContext(c.bg(), func(tx *sql.Tx) error { return setJoinToken(tx, r.id, r.userID.String, token) }); err != nil {
		return nil, err
	}
	s.mailJoinLink(c, org.id, u.invitationEmail, token)
	return J{}, nil
}

// authJoinLink answers POST /core/v4/auth/jwt: the token from an invitation
// link signs the invited user in, to set their password and keys.
func (s *Server) authJoinLink(c *ctx) (J, error) {
	var req struct{ Token string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	var userID string
	var expires int64
	err := c.db().QueryRow(`SELECT user_id, expires FROM org_join_tokens WHERE token_hash=?`, hashToken(strings.TrimSpace(req.Token))).Scan(&userID, &expires)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && time.Now().Unix() > expires) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This invitation link is invalid or has expired. Ask your administrator to send a new one")
	}
	if err != nil {
		return nil, err
	}
	// Only where the account may sign in (mayUseHost, org_home.go).
	if ok, err := s.mayUseHost(c.r, userID); err != nil {
		return nil, err
	} else if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This invitation link is invalid or has expired. Ask your administrator to send a new one")
	}
	// The organization's session limits (org_session_limits.go).
	kind := signInKindOf(c.r.Header.Get("x-pm-appversion"))
	defer s.lockSignIns(userID)()
	state, err := s.newSignInDecision(c, userID, kind, false)
	if err != nil {
		return nil, err
	}
	uid, access, refresh, err := s.newSession(userID)
	if err != nil {
		return nil, err
	}
	if err := s.markSignIn(c, uid, kind, state); err != nil {
		return nil, err
	}
	return sessionJSON(uid, access, refresh), nil
}

// joinRequest is what an invited user's keys/setup adds: their password,
// and for a user the organization manages, their key for the organization.
type joinRequest struct {
	Auth               *srpAuth
	OrgActivationToken string
	OrgPrimaryUserKey  string
}

// finishJoin completes an invited user's first keys/setup, in its
// transaction. It reports false for anyone else.
func (s *Server) finishJoin(tx *sql.Tx, userID string, req joinRequest) (bool, error) {
	var memberID, orgID string
	err := tx.QueryRow(`SELECT t.member_id, m.org_id FROM org_join_tokens t JOIN org_members m ON m.id=t.member_id WHERE t.user_id=?`, userID).
		Scan(&memberID, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	salt, verifier, err := req.Auth.decode()
	if err != nil {
		return false, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Choose a password to join")
	}
	if _, err := tx.Exec(`UPDATE users SET srp_salt=?, srp_verifier=? WHERE id=?`, salt, verifier, userID); err != nil {
		return false, err
	}
	// No request left (an administrator cancelled it): nothing asks for
	// the organization's copy, so the keys are the user's own.
	private := true
	if err := tx.QueryRow(`SELECT private_intent FROM org_unprivatizations WHERE member_id=?`, memberID).Scan(&private); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if private {
		// Nothing for the organization: the user's keys are theirs alone.
		if _, err := tx.Exec(`DELETE FROM org_unprivatizations WHERE member_id=?`, memberID); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`UPDATE org_members SET private=1 WHERE id=?`, memberID); err != nil {
			return false, err
		}
	} else if err := storeOrgKeyCopy(tx, memberID, req); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM org_join_tokens WHERE member_id=?`, memberID); err != nil {
		return false, err
	}
	return true, s.notifyOrg(tx, orgID)
}

// storeOrgKeyCopy keeps the copy of a new member's key that their browser
// made for the organization, until an administrator's browser takes it.
func storeOrgKeyCopy(tx *sql.Tx, memberID string, req joinRequest) error {
	if req.OrgActivationToken == "" || req.OrgPrimaryUserKey == "" {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The organization's copy of the key is missing")
	}
	if _, err := parseLockedKey(req.OrgPrimaryUserKey); err != nil {
		return err
	}
	keys, _ := json.Marshal([]string{req.OrgPrimaryUserKey})
	res, err := tx.Exec(`UPDATE org_unprivatizations SET state=?, private_keys=?, activation_token=? WHERE member_id=?`,
		unprivReady, string(keys), req.OrgActivationToken, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your organization's request to manage your keys is gone. Ask your administrator")
	}
	return nil
}

// finishSSOJoin completes the first key setup of a member who was created
// by signing in through the identity provider: no password to choose, only
// the organization's copy of the key to keep. It does nothing for anyone
// else.
func (s *Server) finishSSOJoin(tx *sql.Tx, userID string, req joinRequest) error {
	var memberID, orgID string
	err := tx.QueryRow(`SELECT m.id, m.org_id FROM org_members m JOIN users u ON u.id=m.user_id
		JOIN org_unprivatizations p ON p.member_id=m.id WHERE u.id=? AND u.sso=1 AND p.state=? AND p.private_intent=0`, userID, unprivPending).
		Scan(&memberID, &orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := storeOrgKeyCopy(tx, memberID, req); err != nil {
		return err
	}
	return s.notifyOrg(tx, orgID)
}

func validMemberName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxMemberNameLength {
		return "", errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid name")
	}
	return name, nil
}
