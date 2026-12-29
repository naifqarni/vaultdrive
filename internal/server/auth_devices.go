package server

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Device sign-in, for members who sign in through their organization's
// identity provider (docs/inventory/sso.md).
//
// Such a member has no password to derive their key passphrase from. Each
// browser makes a random device secret and keeps it; the server keeps the
// passphrase encrypted with that secret. A browser that has an active
// device gets the ciphertext back when it presents the device token, and is
// in. A new browser has to be activated first: with the backup password, by
// another signed-in browser of the same member, or by an administrator.
//
// The server only stores rows and opaque ciphertext. It cannot tell a right
// secret from a wrong one, so every rule here is about who may write a row.

const (
	authDeviceInactive     = 0
	authDeviceActive       = 1
	authDevicePending      = 2
	authDevicePendingAdmin = 3
	authDeviceRejected     = 4

	codeAuthDeviceNotFound     = 10300
	codeAuthDeviceNotActive    = 10301
	codeAuthDeviceTokenInvalid = 10302
	codeAuthDeviceRejected     = 10303

	maxAuthDevices       = 50
	maxAuthDeviceNameLen = 128
	maxDeviceCiphertext  = 16 << 10
)

var errAuthDeviceNotFound = errf(http.StatusUnprocessableEntity, codeAuthDeviceNotFound, "Device not found")

func (s *Server) authDeviceRoutes() {
	s.handle("GET /auth/v4/devices", true, s.listAuthDevices)
	s.handle("POST /auth/v4/devices", true, s.createAuthDevice)
	s.handle("DELETE /auth/v4/devices", true, s.deleteOtherAuthDevices)
	s.handle("GET /auth/v4/devices/{deviceId}", true, s.getAuthDevice)
	s.handle("POST /auth/v4/devices/{deviceId}", true, s.activateAuthDevice)
	s.handle("POST /auth/v4/devices/{deviceId}/associate", true, s.associateAuthDevice)
	s.handle("PUT /auth/v4/devices/{deviceId}/admin", true, s.askAdminForAuthDevice)
	s.handle("PUT /auth/v4/devices/{deviceId}/reject", true, s.rejectAuthDevice)
	s.handle("DELETE /auth/v4/devices/{deviceId}", true, s.deleteAuthDevice)

	s.handle("GET /core/v4/members/devices/pending", true, s.pendingMemberAuthDevices)
	// The client asks for /core/v4/members/devices/{deviceId}. That pattern
	// cannot stand next to /core/v4/members/{id}/addresses (neither is more
	// specific), so the first segment is checked in the handler.
	s.handle("GET /core/v4/members/{id}/{deviceId}", true, s.getMemberAuthDevice)
	s.handle("POST /core/v4/members/{id}/devices/reset", true, s.resetMemberAuthDevice)
	s.handle("PUT /core/v4/members/{id}/devices/{deviceId}/reject", true, s.rejectMemberAuthDevice)
}

type authDevice struct {
	id, userID, name           string
	state, codeVersion         int
	activationToken, addressID sql.NullString
	secret                     sql.NullString
	tokenHash                  string
	created, activated         int64
	rejected, lastActivity     int64
}

func fromStoreDevice(d store.AuthDevice) authDevice {
	return authDevice{id: d.ID, userID: d.UserID, name: d.Name, state: d.State, codeVersion: d.CodeVersion,
		activationToken: d.ActivationToken, addressID: d.AddressID, secret: d.Secret, tokenHash: d.TokenHash,
		created: d.Created, activated: d.Activated, rejected: d.Rejected, lastActivity: d.LastActivity}
}

// json is the AuthDevice object. The device token is only there for the
// call that made the device.
func (d authDevice) json(token string) J {
	j := J{
		"ID": d.id, "State": d.state, "Name": d.name, "LocalizedClientName": "Web", "Platform": "Web",
		"CreateTime": d.created, "ActivateTime": nil, "RejectTime": d.rejected, "LastActivityTime": d.lastActivity,
		"ActivationToken": nil, "ActivationAddressID": nil, "DeviceToken": token,
		"ConfirmationCodeVersion": d.codeVersion, "IsRecovery": false,
	}
	if d.activated > 0 {
		j["ActivateTime"] = d.activated
	}
	// The activation token is what lets someone else activate the device,
	// so it is only shown while the device waits for that.
	if d.state == authDevicePending || d.state == authDevicePendingAdmin {
		j["ActivationToken"] = nullString(d.activationToken)
		j["ActivationAddressID"] = nullString(d.addressID)
	}
	return j
}

// isSSO reports whether the account signs in through an identity provider.
func isSSO(q querier, userID string) (bool, error) {
	sso, err := store.UserSignsInBySSO(context.TODO(), q, userID)
	if errors.Is(err, store.ErrNotFound) {
		return false, sql.ErrNoRows // callers tell a missing account apart this way
	}
	return sso, err
}

// ownAuthDevice loads one of the caller's devices.
func ownAuthDevice(q querier, userID, id string) (authDevice, error) {
	d, err := store.UserAuthDevice(context.TODO(), q, userID, id)
	if errors.Is(err, store.ErrNotFound) {
		return authDevice{}, errAuthDeviceNotFound
	}
	return fromStoreDevice(d), err
}

func validDeviceCiphertext(v string) bool {
	return v != "" && len(v) <= maxDeviceCiphertext
}

func (s *Server) listAuthDevices(c *ctx) (J, error) {
	devices, err := store.UserAuthDevices(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, d := range devices {
		out = append(out, fromStoreDevice(d).json(""))
	}
	return J{"AuthDevices": out}, nil
}

func (s *Server) getAuthDevice(c *ctx) (J, error) {
	d, err := ownAuthDevice(c.db(), c.userID, c.r.PathValue("deviceId"))
	if err != nil {
		return nil, err
	}
	return J{"AuthDevice": d.json("")}, nil
}

// createAuthDevice registers this browser. Without an activation token the
// device waits for the member's first key setup (they have no keys yet);
// with one it waits to be activated.
func (s *Server) createAuthDevice(c *ctx) (J, error) {
	var req struct {
		Name                    string
		ActivationToken         string
		ConfirmationCodeVersion int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxAuthDeviceNameLen {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid device name")
	}
	if req.ConfirmationCodeVersion == 0 {
		req.ConfirmationCodeVersion = 1
	}
	if req.ConfirmationCodeVersion != 1 && req.ConfirmationCodeVersion != 2 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unknown confirmation code version")
	}
	if len(req.ActivationToken) > maxDeviceCiphertext {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "The activation token is too long")
	}
	token := newToken()
	now := store.Now()
	d := authDevice{id: store.NewID(), userID: c.userID, name: name, state: authDeviceInactive,
		codeVersion: req.ConfirmationCodeVersion, tokenHash: hashToken(token), created: now, lastActivity: now}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		sso, err := isSSO(tx, c.userID)
		if err != nil {
			return err
		}
		if !sso {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Device sign-in is for accounts that use single sign-on")
		}
		cx := context.TODO()
		n, err := store.AuthDeviceCount(cx, tx, c.userID)
		if err != nil {
			return err
		}
		if n >= maxAuthDevices {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Too many devices. Remove one first")
		}
		if req.ActivationToken != "" {
			// Encrypted to the member's primary address key, which is how
			// their other devices and their administrators can read it.
			addr, err := store.FirstAddressID(cx, tx, c.userID)
			if errors.Is(err, store.ErrNotFound) {
				return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The account has no address yet")
			}
			if err != nil {
				return err
			}
			d.state = authDevicePending
			d.activationToken = sql.NullString{String: req.ActivationToken, Valid: true}
			d.addressID = sql.NullString{String: addr, Valid: true}
		}
		return store.AddAuthDevice(cx, tx, store.AuthDevice{ID: d.id, UserID: d.userID, State: d.state, Name: d.name, TokenHash: d.tokenHash,
			ActivationToken: d.activationToken, AddressID: d.addressID, CodeVersion: d.codeVersion, Created: now, LastActivity: now}, c.uid)
	})
	if err != nil {
		return nil, err
	}
	return J{"AuthDevice": d.json(token)}, nil
}

// activateAuthDevice stores the key passphrase encrypted with the device's
// secret. The caller is the new browser after the member typed the backup
// password, or another browser of the member after comparing the code.
func (s *Server) activateAuthDevice(c *ctx) (J, error) {
	var req struct{ EncryptedSecret string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !validDeviceCiphertext(req.EncryptedSecret) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The encrypted secret is required")
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		d, err := ownAuthDevice(tx, c.userID, c.r.PathValue("deviceId"))
		if err != nil {
			return err
		}
		if d.state == authDeviceRejected {
			return errf(http.StatusUnprocessableEntity, codeAuthDeviceRejected, "This device was rejected")
		}
		keys, err := store.UserKeyCount(context.TODO(), tx, c.userID)
		if err != nil {
			return err
		}
		if keys == 0 {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Set up the account's keys first")
		}
		return activateDevice(tx, d.id, req.EncryptedSecret)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// activateDevice makes a device active with the given ciphertext. The
// activation token has served its purpose and is dropped.
func activateDevice(q querier, id, secret string) error {
	// A member moved to single sign-on has now opened their keys on a
	// device: the welcome that explains the move is not needed again.
	return store.ActivateAuthDevice(context.TODO(), q, id, secret, authDeviceActive, store.Now())
}

// associateAuthDevice gives a browser the ciphertext for its device. The
// client tells four failures apart: not found, wrong token and rejected
// make it forget the device and start a new one; not active makes it wait.
func (s *Server) associateAuthDevice(c *ctx) (J, error) {
	var req struct{ DeviceToken string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	d, err := ownAuthDevice(c.db(), c.userID, c.r.PathValue("deviceId"))
	if err != nil {
		return nil, err
	}
	if req.DeviceToken == "" || subtle.ConstantTimeCompare([]byte(hashToken(req.DeviceToken)), []byte(d.tokenHash)) != 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeAuthDeviceTokenInvalid, "Invalid device token")
	}
	switch {
	case d.state == authDeviceRejected:
		return nil, errf(http.StatusUnprocessableEntity, codeAuthDeviceRejected, "This device was rejected")
	case d.state != authDeviceActive || !d.secret.Valid:
		// Still seen, so the member's other devices show it as waiting.
		if err := store.TouchAuthDevice(c.Context(), c.db(), d.id, c.uid, store.Now()); err != nil {
			return nil, err
		}
		return nil, errf(http.StatusUnprocessableEntity, codeAuthDeviceNotActive, "This device is not active yet")
	}
	if err := store.TouchAuthDevice(c.Context(), c.db(), d.id, c.uid, store.Now()); err != nil {
		return nil, err
	}
	return J{"AuthDevice": J{"ID": d.id, "EncryptedSecret": d.secret.String}}, nil
}

// askAdminForAuthDevice puts a pending device in front of the
// organization's administrators.
func (s *Server) askAdminForAuthDevice(c *ctx) (J, error) {
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		d, err := ownAuthDevice(tx, c.userID, c.r.PathValue("deviceId"))
		if err != nil {
			return err
		}
		if d.state != authDevicePending && d.state != authDevicePendingAdmin {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This device is not waiting to be activated")
		}
		org, err := s.findOrg(tx, c.userID)
		if errors.Is(err, store.ErrNotFound) {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The account has no organization")
		}
		if err != nil {
			return err
		}
		if on, err := adminDeviceApproval(tx, org.id); err != nil {
			return err
		} else if !on {
			return errAdminDeviceApprovalOff
		}
		if err := store.SetAuthDeviceState(context.TODO(), tx, d.id, authDevicePendingAdmin); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) rejectAuthDevice(c *ctx) (J, error) {
	d, err := ownAuthDevice(c.db(), c.userID, c.r.PathValue("deviceId"))
	if err != nil {
		return nil, err
	}
	if err := rejectDevice(c.db(), d.id); err != nil {
		return nil, err
	}
	return J{}, nil
}

// rejectDevice refuses a device. Its ciphertext goes too: a rejected device
// that was active must not be able to read the passphrase again.
func rejectDevice(q querier, id string) error {
	return store.RejectAuthDevice(context.TODO(), q, id, authDeviceRejected, store.Now())
}

func (s *Server) deleteAuthDevice(c *ctx) (J, error) {
	err := store.DeleteUserAuthDevice(c.Context(), c.db(), c.userID, c.r.PathValue("deviceId"))
	if errors.Is(err, store.ErrNotFound) {
		return nil, errAuthDeviceNotFound
	}
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// deleteOtherAuthDevices keeps only the device this session uses.
func (s *Server) deleteOtherAuthDevices(c *ctx) (J, error) {
	if err := store.DeleteAuthDevicesOutside(c.Context(), c.db(), c.userID, c.uid); err != nil {
		return nil, err
	}
	return J{}, nil
}

// setSessionDeviceSecret is for the two key routes that carry an
// EncryptedSecret: the first key setup and a backup password change. The
// passphrase just changed, so the device of this session gets the new
// ciphertext and every other device of the account, whose ciphertext holds
// the old passphrase, is removed. It does nothing for other accounts.
func setSessionDeviceSecret(tx *sql.Tx, userID, sessionUID, secret string) error {
	sso, err := isSSO(tx, userID)
	if err != nil || !sso {
		return err
	}
	if !validDeviceCiphertext(secret) {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The device's encrypted secret is required")
	}
	cx := context.TODO()
	id, err := store.SessionAuthDevice(cx, tx, userID, sessionUID, authDeviceRejected)
	if errors.Is(err, store.ErrNotFound) {
		return errf(http.StatusUnprocessableEntity, codeAuthDeviceNotFound, "This browser has no device yet")
	}
	if err != nil {
		return err
	}
	if err := store.DeleteOtherAuthDevices(cx, tx, userID, id); err != nil {
		return err
	}
	if err := store.SetSSOTemporary(cx, tx, userID, false); err != nil {
		return err
	}
	return activateDevice(tx, id, secret)
}

// ---- Administrators ----

func memberDeviceJSON(d authDevice, memberID string) J {
	j := d.json("")
	j["MemberID"] = memberID
	return j
}

// pendingMemberAuthDevices lists the devices whose members asked an
// administrator to let them in.
func (s *Server) pendingMemberAuthDevices(c *ctx) (J, error) {
	out := []J{}
	if !s.planEnabled() {
		return J{"MemberAuthDevices": out}, nil
	}
	org, err := s.orgOf(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	// The same role as the full list (getMemberAuthDevice) is needed.
	if ok, err := c.orgAdminMay(c.db(), org, "account.user.read"); err != nil || !ok {
		return J{"MemberAuthDevices": out}, err
	}
	if on, err := adminDeviceApproval(c.db(), org.id); err != nil || !on {
		return J{"MemberAuthDevices": out}, err
	}
	devices, err := store.OrgAuthDevicesIn(c.Context(), c.db(), org.id, authDevicePendingAdmin)
	if err != nil {
		return nil, err
	}
	for _, d := range devices {
		out = append(out, memberDeviceJSON(fromStoreDevice(d.AuthDevice), d.MemberID))
	}
	return J{"MemberAuthDevices": out}, nil
}

// memberDevice loads a device of a member of an administrator's
// organization. With a member ID the device must be that member's.
func memberDevice(q querier, org orgMembership, deviceID, memberID string) (authDevice, string, error) {
	d, err := store.OrgMemberAuthDevice(context.TODO(), q, org.id, deviceID, memberID)
	if errors.Is(err, store.ErrNotFound) {
		return authDevice{}, "", errAuthDeviceNotFound
	}
	return fromStoreDevice(d.AuthDevice), d.MemberID, err
}

func (s *Server) getMemberAuthDevice(c *ctx) (J, error) {
	if c.r.PathValue("id") != "devices" {
		return nil, errNotFound
	}
	org, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	d, memberID, err := memberDevice(c.db(), org, c.r.PathValue("deviceId"), "")
	if err != nil {
		return nil, err
	}
	if err := c.managesMember(c.db(), org, memberID); err != nil {
		return nil, err
	}
	return J{"MemberAuthDevice": memberDeviceJSON(d, memberID)}, nil
}

// resetMemberAuthDevice is an administrator letting a member's new device
// in. The administrator cannot learn the member's passphrase, so they lock
// the member's keys again under a new one (they hold a copy of the keys
// through the organization key) and give it to the new device. Every other
// device and session of the member ends, and the member has to choose a
// new backup password.
func (s *Server) resetMemberAuthDevice(c *ctx) (J, error) {
	var req struct {
		AuthDeviceID    string
		EncryptedSecret string
		UserKeys        []userKeyInput
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !validDeviceCiphertext(req.EncryptedSecret) || len(req.UserKeys) == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "The encrypted secret and the user keys are required")
	}
	for _, k := range req.UserKeys {
		if _, err := parseLockedKey(k.PrivateKey); err != nil {
			return nil, err
		}
	}
	org, err := c.requireOrgAdminFor("account.user.update")
	if err != nil {
		return nil, err
	}
	var userID, keep string
	var mails []int64
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if on, err := adminDeviceApproval(tx, org.id); err != nil {
			return err
		} else if !on {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your organization does not let administrators approve new devices")
		}
		mails = nil
		d, memberID, err := memberDevice(tx, org, req.AuthDeviceID, c.r.PathValue("id"))
		if err != nil {
			return err
		}
		if err := c.managesMember(tx, org, memberID); err != nil {
			return err
		}
		if d.state != authDevicePending && d.state != authDevicePendingAdmin {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This device is not waiting to be activated")
		}
		userID = d.userID
		if err := replaceUserKeys(tx, userID, req.UserKeys); err != nil {
			return err
		}
		cx := context.TODO()
		if err := store.DeleteOtherAuthDevices(cx, tx, userID, d.id); err != nil {
			return err
		}
		if err := activateDevice(tx, d.id, req.EncryptedSecret); err != nil {
			return err
		}
		if err := store.SetSSOTemporary(cx, tx, userID, true); err != nil {
			return err
		}
		if keep, err = store.AuthDeviceSession(cx, tx, d.id); err != nil {
			return err
		}
		if err := addUserEvent(tx, userID, userEventOrg); err != nil {
			return err
		}
		// The device now holds the member's keys. The audit entry and the
		// member's email commit with the keys, so nothing that happens
		// after (a dropped connection, a crash) can leave the hand-over
		// without a trace (docs/threat-model.md, section 5.2).
		if err := appendAuditTx(tx, auditRecord{tenant: org.id, user: c.userID, session: c.uid, action: "member.device_admin_reset",
			target: "id=" + c.r.PathValue("id") + ",device=" + d.id, ip: s.clientIP(c.r), requestID: obs.RequestID(c.Context())}); err != nil {
			return err
		}
		if mails, err = s.mailMemberNotice(tx, c, userID, mailDeviceAdmin, deviceAdminResetMail(d.name)); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	s.deliverSoon(mails)
	// The member's other sessions hold the old passphrase.
	if err := s.endUserSessionsExcept(c, userID, keep); err != nil {
		return nil, err
	}
	return J{}, nil
}

// memberNotice is a security email to a member about something an
// administrator did to their account: subject and body, given the language,
// the brand, the member's address, the administrator's address and the time.
type memberNotice func(lang, brand, member, admin string, when time.Time) (subject, body string)

// mailMemberNotice stores a memberNotice in tx for every address of the
// member that receives mail, and for the address their identity provider
// vouched for (a single sign-on account's login). Every address, because an
// administrator can add addresses to a member and reorder them: the email
// must still reach the member's real mailbox, so it cannot go to the first
// address only. Whether an address receives mail is decided by the server's
// configured domain, never by the request's Host header.
func (s *Server) mailMemberNotice(tx *sql.Tx, c *ctx, userID, kind string, n memberNotice) ([]int64, error) {
	if s.cfg.Mailer == nil {
		return nil, nil
	}
	to, err := memberNoticeRecipients(tx, userID)
	if err != nil {
		return nil, err
	}
	admin, err := store.FirstAddressEmail(context.TODO(), tx, c.userID)
	if err != nil {
		return nil, err
	}
	if admin == "" {
		admin = "An administrator"
	} else {
		admin = publicEmail(admin)
	}
	brand := s.brand()
	when := time.Unix(store.Now(), 0)
	lang := s.userMailLang(tx, userID)
	var ids []int64
	for _, addr := range to {
		if !s.outsideAddress(addr, s.cfg.PublicURL) {
			continue
		}
		subject, body := n(lang, brand, addr, admin, when)
		id, err := s.enqueueMailTx(tx, kind, addr, subject, body)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// memberNoticeRecipients lists the addresses of a member, and the login of a
// single sign-on account (the address its provider vouched for), once each.
func memberNoticeRecipients(q querier, userID string) ([]string, error) {
	all, err := store.NoticeRecipients(context.TODO(), q, userID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, e := range all {
		e = strings.ToLower(publicEmail(e))
		if e != "" && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out, nil
}

// deviceAdminResetMail tells a member that an administrator let a new
// device of theirs in. The administrator's browser gave that device the
// member's keys, so whoever holds it can read everything the member can.
func deviceAdminResetMail(deviceName string) memberNotice {
	return func(lang, brand, member, admin string, at time.Time) (string, string) {
		when := mailDateTime(lang, at)
		if lang == langArabic {
			return fmt.Sprintf("سُمح لجهاز جديد بالدخول إلى حسابك على %s", brand), fmt.Sprintf(
				`سمح %[1]s، أحد مسؤولي مؤسستك، لجهاز جديد بالدخول إلى حسابك على %[2]s (%[3]s) في %[4]s.

اسم الجهاز كما أرسله الجهاز: "%[5]s"

أصبح هذا الجهاز يحمل مفاتيحك ويستطيع فتح جميع ملفاتك. سُجّل خروجك من متصفحاتك الأخرى، وسيُطلب منك اختيار كلمة مرور احتياطية جديدة.

إذا كنت قد طلبت هذا من مسؤولك، فلا حاجة لفعل شيء. وإن لم تطلبه، فأبلغ مسؤولي مؤسستك أو فريق الأمن فورًا: قد يكون أحدهم يسجّل الدخول باسمك.
`, admin, brand, member, when, deviceLabel(deviceName))
		}
		return fmt.Sprintf("A new device was let in to your %s account", brand), fmt.Sprintf(
			`%s, an administrator of your organization, let a new device in to your %s account (%s) on %s.

Device name, as the device gave it: "%s"

That device now has your keys and can open all of your files. Your other browsers were signed out, and you will be asked to choose a new backup password.

If you asked your administrator for this, there is nothing to do. If you did not, tell your organization's administrators or security team at once: someone may be signing in as you.
`, admin, brand, member, when, deviceLabel(deviceName))
	}
}

// adminSignInMail tells a member that an administrator signed in to their
// account. The administrator's app unlocks the member's keys with the
// organization key, so this is as strong as letting a device in.
func adminSignInMail(lang, brand, member, admin string, at time.Time) (string, string) {
	when := mailDateTime(lang, at)
	if lang == langArabic {
		return fmt.Sprintf("سجّل أحد المسؤولين الدخول إلى حسابك على %s", brand), fmt.Sprintf(
			`سجّل %[1]s، أحد مسؤولي مؤسستك، الدخول إلى حسابك على %[2]s (%[3]s) في %[4]s.

أثناء تسجيل دخوله يستطيع فتح جميع ملفاتك.

إذا كنت تتوقع هذا، فلا حاجة لفعل شيء. وإن لم تكن تتوقعه، فأبلغ مسؤولي مؤسستك أو فريق الأمن.
`, admin, brand, member, when)
	}
	return fmt.Sprintf("An administrator signed in to your %s account", brand), fmt.Sprintf(
		`%s, an administrator of your organization, signed in to your %s account (%s) on %s.

While signed in they can open all of your files.

If you expected this, there is nothing to do. If you did not, tell your organization's administrators or security team.
`, admin, brand, member, when)
}

// deviceLabel is a device's name as the client sent it, made safe to put in
// a plain-text email: one line, no control or format characters (such as
// bidirectional overrides, which could reorder the line) and no quotes, at
// most 80 characters.
func deviceLabel(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || r == '"' {
			return -1
		}
		return r
	}, name)
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }), " ")
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80]) + "..."
	}
	if name == "" {
		return "(no name)"
	}
	return name
}

// replaceUserKeys stores every user key of an account locked under a new
// passphrase. All of them must be given: one left out could no longer be
// unlocked.
func replaceUserKeys(tx *sql.Tx, userID string, keys []userKeyInput) error {
	cx := context.TODO()
	n, err := store.ActiveUserKeyCount(cx, tx, userID)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, k := range keys {
		// The same key under a new passphrase, never another key: whoever
		// sends these could otherwise swap a member's keys for their own.
		stored, err := store.ActiveUserKey(cx, tx, userID, k.ID)
		if errors.Is(err, store.ErrNotFound) {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Unknown key "+k.ID)
		}
		if err != nil {
			return err
		}
		if err := sameKey(k.PrivateKey, stored); err != nil {
			return err
		}
		if seen[k.ID] {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Unknown key "+k.ID)
		}
		err = store.RelockUserKey(cx, tx, userID, k.ID, k.PrivateKey, armoredKeyVersion(k.PrivateKey))
		if errors.Is(err, store.ErrNotFound) {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Unknown key "+k.ID)
		}
		if err != nil {
			return err
		}
		seen[k.ID] = true
	}
	if len(seen) != n {
		return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "All user keys must be updated together")
	}
	return nil
}

// endUserSessionsExcept ends every session of an account except one.
func (s *Server) endUserSessionsExcept(c *ctx, userID, keep string) error {
	// Not cut off by the client leaving (endSession is not either): these
	// sessions hold what the change just replaced.
	uids, err := store.SessionsOfExcept(c.bg(), c.db(), userID, keep)
	if err != nil {
		return err
	}
	for _, u := range uids {
		if err := s.endSession(c, u, false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) rejectMemberAuthDevice(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.user.update")
	if err != nil {
		return nil, err
	}
	d, memberID, err := memberDevice(c.db(), org, c.r.PathValue("deviceId"), c.r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if err := c.managesMember(c.db(), org, memberID); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := rejectDevice(tx, d.id); err != nil {
			return err
		}
		return s.notifyOrg(tx, org.id)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}
