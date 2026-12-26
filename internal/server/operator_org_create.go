package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// createOrg makes an organization with its first administrator in one
// step: the organization with its name, user limit and storage pool, and
// an account for the administrator, who owns it.
//
// The administrator's keys are made here from a one-time password, which
// the answer carries once for the operator to pass on. The administrator
// signs in with it, changes it, and sets up the organization's key in the
// web app (Organization, Multi-user support); only their browser can make
// that key.
func (a *adminAPI) createOrg(r *http.Request) (any, error) {
	var req struct {
		Name, AdminEmail, AdminName string
		MaxSpace, MaxMembers        int64
		AdminMaxSpace               int64
		// Invite makes the administrator an account with no password,
		// to be invited by email to choose their own, in place of the
		// one-time password. Left out, it is used whenever the server can
		// send the email. The email is not sent here: the operator sends
		// it from the organization's page once its setup looks right
		// (sendOrgInvite), unless SendInvite asks for it now.
		Invite     *bool
		SendInvite bool
		// Domain is the organization's web address (org_domains.go), set
		// before the invitation goes out so that its link uses it.
		Domain string
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	if !a.s.planEnabled() {
		return nil, adminErr(http.StatusConflict, "Organizations are off on this server (the plan is \"free\")")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > maxOrgNameLength {
		return nil, adminErr(http.StatusBadRequest, "Give the organization a name of at most "+strconv.Itoa(maxOrgNameLength)+" characters")
	}
	email := normEmail(req.AdminEmail)
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || strings.ContainsAny(email, " <>") {
		return nil, adminErr(http.StatusBadRequest, "Enter the first administrator's email address")
	}
	if req.MaxSpace < 0 || req.MaxSpace > maxAdminQuota || req.MaxMembers < 0 || req.MaxMembers > maxAdminMembers || req.AdminMaxSpace < 0 {
		return nil, adminErr(http.StatusBadRequest, "MaxSpace must be a number of bytes between 0 and 1 PiB, and MaxMembers a number between 0 and 1,000,000")
	}
	def := a.s.plan()
	pool, quota := req.MaxSpace, req.AdminMaxSpace
	if pool == 0 {
		pool = def.OrgMaxSpace
	}
	if quota == 0 {
		quota = min(a.s.cfg.SignupQuota, pool)
	}
	if quota > pool {
		return nil, adminErr(http.StatusBadRequest, "The administrator's storage is more than the organization's")
	}
	var taken int
	if err := a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT COUNT(*) FROM users WHERE LOWER(name)=?1 OR id IN (SELECT user_id FROM addresses WHERE LOWER(email)=?1)`,
		email).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, adminErr(http.StatusConflict, "An account with this email address already exists. Its owner can set up an organization from the web app")
	}
	if err := a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT COUNT(*) FROM organizations WHERE LOWER(name)=?`, strings.ToLower(name)).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, adminErr(http.StatusConflict, "An organization with this name already exists")
	}

	domain := ""
	if strings.TrimSpace(req.Domain) != "" {
		d, err := a.normOrgDomain(req.Domain)
		if err != nil {
			return nil, err
		}
		if other, err := a.domainUser(r.Context(), d); err != nil {
			return nil, err
		} else if other != "" {
			return nil, adminErr(http.StatusConflict, "Another organization already uses "+other)
		}
		domain = d
	}

	canInvite, why := a.canInviteAdmin(email)
	if req.Invite != nil && *req.Invite && !canInvite {
		return nil, adminErr(http.StatusBadRequest, why)
	}
	if canInvite && (req.Invite == nil || *req.Invite) {
		return a.createOrgInvited(r, name, email, strings.TrimSpace(req.AdminName), domain, req.MaxSpace, req.MaxMembers, quota, req.SendInvite)
	}

	raw := make([]byte, 10)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	password := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw))
	userID, err := account.Create(a.s.st, account.Params{Name: email, Email: email, Password: []byte(password), MaxSpace: quota})
	if err != nil {
		return nil, err
	}
	orgID, memberID, now := store.NewID(), store.NewID(), store.Now()
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		if display := strings.TrimSpace(req.AdminName); display != "" && len(display) <= maxMemberNameLength {
			if _, err := tx.Exec(`UPDATE users SET display_name=? WHERE id=?`, display, userID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO organizations(id,name,created,max_space,max_members) VALUES(?,?,?,?,?)`,
			orgID, name, now, req.MaxSpace, req.MaxMembers); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,1,?,?)`,
			memberID, orgID, userID, memberRoleAdmin, planMaxVPN, now)
		return err
	})
	if err != nil {
		// Do not leave an account nobody knows the password of.
		if derr := a.s.st.TxContext(store.System(context.Background(), "operator console"), func(tx *sql.Tx) error { return deleteUserTx(tx, userID) }); derr != nil {
			a.s.log.Error("create organization: removing the administrator's account", "err", derr, "user", userID)
		}
		return nil, err
	}
	a.record(r, orgID, "operator.org_create", "organization="+orgID+",admin="+email)
	out := J{"ID": orgID, "Name": name, "AdminEmail": email, "AdminUserID": userID, "TemporaryPassword": password,
		"Invited": false, "InviteUnavailable": why}
	a.createOrgDomain(r, orgID, domain, out)
	return out, nil
}

// canInviteAdmin reports whether the first administrator can be invited by
// email, and why not otherwise.
func (a *adminAPI) canInviteAdmin(email string) (bool, string) {
	base := strings.TrimRight(a.s.cfg.PublicURL, "/")
	switch {
	case a.s.cfg.Mailer == nil:
		return false, "This server has no email set up (SMTP), so it cannot send the invitation"
	case base == "":
		return false, "The server's public URL is not set (VAULTDRIVE_PUBLIC_URL), so the invitation's link cannot be made"
	case !a.s.outsideAddress(email, base):
		return false, "This server cannot send email to addresses on its own domain"
	}
	return true, ""
}

// createOrgInvited makes the organization with an administrator who has no
// password yet, to be emailed a link to the Account app's /join page.
// There they choose their password and their browser makes their keys, as
// for a user an administrator invites by email (org_member_invite.go); the
// operator never sees a password of theirs.
//
// The link is not emailed now, unless send asks for it: the organization's
// web address needs a minute or two for its certificate, and its sign-in
// may still be set up, so a link sent at once can lead to a certificate
// warning or a sign-in that does not work yet. The operator sends it from
// the organization's page (sendOrgInvite), and its 7 days start then.
func (a *adminAPI) createOrgInvited(r *http.Request, name, email, display, domain string, maxSpace, maxMembers, quota int64, send bool) (any, error) {
	if display == "" || len(display) > maxMemberNameLength {
		display = email
	}
	orgID, memberID, userID, now := store.NewID(), store.NewID(), store.NewID(), store.Now()
	// No password yet: a random verifier nobody can sign in with, replaced
	// when the administrator joins.
	salt, verifier := make([]byte, 10), make([]byte, 256)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if _, err := rand.Read(verifier); err != nil {
		return nil, err
	}
	verifier[255] = 0
	err := a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,'',?,?)`,
			userID, email, display, salt, verifier, quota, now); err != nil {
			return err
		}
		if err := a.s.checkAddressFree(tx, email); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, store.NewID(), userID, email); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO organizations(id,name,created,max_space,max_members) VALUES(?,?,?,?,?)`,
			orgID, name, now, maxSpace, maxMembers); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO org_members(id,org_id,user_id,role,private,state,owner,max_vpn,created) VALUES(?,?,?,?,1,1,1,?,?)`,
			memberID, orgID, userID, memberRoleAdmin, planMaxVPN, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO org_unprivatizations(member_id,state,admin_email,invitation_email,private_intent,created) VALUES(?,?,'',?,1,?)`,
			memberID, unprivPending, email, now); err != nil {
			return err
		}
		return holdJoinToken(tx, memberID, userID)
	})
	if err != nil {
		return nil, err
	}
	a.record(r, orgID, "operator.org_create", "organization="+orgID+",admin="+email+",invited=true")
	out := J{"ID": orgID, "Name": name, "AdminEmail": email, "AdminUserID": userID, "Invited": true, "InviteSent": false}
	a.createOrgDomain(r, orgID, domain, out)
	// The organization exists whatever happens to the email: a failed send
	// is reported beside it, for the operator to send from its page.
	if send {
		if _, err := a.sendAdminInvite(r, orgID); err != nil {
			var ae *adminError
			if errors.As(err, &ae) {
				out["InviteError"] = ae.msg
			} else {
				a.s.log.Error("operator: sending a new organization's invitation", "org", orgID, "err", err)
				out["InviteError"] = "The invitation could not be sent"
			}
		} else {
			out["InviteSent"] = true
		}
	}
	return out, nil
}

// mailAdminJoinLink emails a new organization's first administrator the
// link that lets them choose their password.
func (a *adminAPI) mailAdminJoinLink(ctx context.Context, orgID, orgName, email, token string) {
	link := appURLFrom(a.s.orgSiteURLOrServer(ctx, orgID), "account") + "/join#token=" + token
	subject, body := orgAdminJoinMail(a.s.mailLang(a.s.st.DB, email, ""), a.s.brand(), orgName, link, email)
	a.s.queueMail(mailOrgInvite, email, subject, body)
}

// sendOrgInvite emails an organization's first administrator, who has not
// chosen a password yet, the link to do so: the first time once the
// operator has checked the organization's setup, or a new link in place of
// the last one. The operator panel warns before a first send while the web
// address does not work yet, but does not stop it.
func (a *adminAPI) sendOrgInvite(r *http.Request) (any, error) {
	return a.sendAdminInvite(r, r.PathValue("id"))
}

func (a *adminAPI) sendAdminInvite(r *http.Request, id string) (J, error) {
	var name, memberID, userID, email string
	var sentAt int64
	err := a.s.st.SystemQ("operator console").QueryRowContext(r.Context(), `SELECT o.name, m.id, m.user_id, p.invitation_email, t.sent_at FROM organizations o
		JOIN org_members m ON m.org_id=o.id AND m.owner=1 JOIN org_join_tokens t ON t.member_id=m.id
		JOIN org_unprivatizations p ON p.member_id=m.id WHERE o.id=?`, id).Scan(&name, &memberID, &userID, &email, &sentAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, adminErr(http.StatusConflict, "This organization's administrator has no invitation waiting")
	}
	if err != nil {
		return nil, err
	}
	if ok, why := a.canInviteAdmin(email); !ok {
		return nil, adminErr(http.StatusBadRequest, why)
	}
	// A compare-and-set on sent_at: of two sends at once (a double click,
	// two operators), one goes out and the other is told so.
	token, now := newToken(), time.Now()
	expires := now.Add(joinLinkTTL).Unix()
	res, err := a.s.st.DB.ExecContext(r.Context(), `UPDATE org_join_tokens SET token_hash=?, expires=?, sent_at=? WHERE member_id=? AND sent_at=?`,
		hashToken(token), expires, now.Unix(), memberID, sentAt)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, adminErr(http.StatusConflict, "The invitation was just sent by someone else. Reload the page")
	}
	a.mailAdminJoinLink(r.Context(), id, name, email, token)
	if sentAt == 0 {
		a.record(r, id, "operator.org_invite_sent", "organization="+id+",admin="+email)
	} else {
		a.record(r, id, "operator.org_invite_resent", "organization="+id+",admin="+email)
	}
	return J{"AdminEmail": email, "SentTime": now.Unix(), "ExpireTime": expires}, nil
}

// createOrgDomain gives a new organization its web address, when the
// operator chose one, and says in out how it went: the organization exists
// either way, and the operator can set the address again from its page.
func (a *adminAPI) createOrgDomain(r *http.Request, orgID, domain string, out J) {
	if domain == "" {
		return
	}
	if _, err := a.assignOrgDomain(r.Context(), orgID, domain); err != nil {
		var ae *adminError
		if errors.As(err, &ae) {
			out["DomainError"] = ae.msg
		} else {
			a.s.log.Error("operator: setting a new organization's domain", "org", orgID, "err", err)
			out["DomainError"] = "The web address could not be set"
		}
		return
	}
	a.record(r, orgID, "operator.org_domain", "organization="+orgID+",domain="+domain)
	var verified bool
	a.s.st.DB.QueryRowContext(r.Context(), `SELECT verified FROM org_domains WHERE org_id=?`, orgID).Scan(&verified)
	out["Domain"] = domain
	out["DomainVerified"] = verified
}

// domainUser is the domain of another organization that domain would
// overlap, or "" when it is free.
func (a *adminAPI) domainUser(ctx context.Context, domain string) (string, error) {
	rows, err := a.s.st.DB.QueryContext(ctx, `SELECT domain FROM org_domains`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			return "", err
		}
		if o == domain || strings.HasSuffix(domain, "."+o) || strings.HasSuffix(o, "."+domain) {
			return o, nil
		}
	}
	return "", rows.Err()
}
