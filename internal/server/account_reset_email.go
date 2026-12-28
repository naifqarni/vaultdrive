package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Password reset by email, as on Proton (Forgot password? on the sign-in
// page).
//
//  1. GET core/v4/users/reset lists the ways to reset an account.
//  2. POST core/v4/reset mails a code to the account's recovery email.
//  3. GET core/v4/reset/{username}/{code} checks the code and returns what
//     the client needs to make new keys: the addresses, and the old user
//     keys with their recovery file secrets (for a device backup).
//  4. POST core/v4/keys/reset, with the code, sets the new password with a
//     new user key and new address keys.
//
// The server cannot read the old keys, and a code proves only that someone
// reads the recovery mailbox, so a reset gives the account back but not the
// old data: files, calendars and contacts stay locked under the old keys.
// They are kept (inactive), so that the old password, a recovery file or a
// device backup opens them again (reactivateUserKey, locked_volumes.go). The
// reset marks the recovery phrase outdated (it held the old keys), so the
// Recovery page and the reset page say before anyone resets that the old
// files stay locked, and the done mail asks for a new phrase.
//
// Who can reset by email: an account with a verified recovery email whose
// owner turned on "Allow recovery by email" (Email.Reset), on a server that
// sends mail and whose operator turned the option on (Config.EmailReset). Never
// an account that signs in through single sign-on, nor a member whose
// organization manages their keys: their administrator resets them, as on
// Proton (NOT_ALLOWED on keys/reset for such members).
//
// Against attackers:
//   - The lookup and the request for a code answer the same for any
//     username, so they do not tell who has an account or a recovery email
//     (no masked address is shown at all).
//   - A code is 8 random digits, kept as an HMAC bound to the recovery
//     address and the current password, valid 15 minutes and 5 tries (each
//     taken before the compare); a new one replaces it. Requests are limited
//     per account and per client address, and wrong codes count against the
//     sign-in limits.
//   - Administrators of an organization, closed accounts and disabled
//     members can't be reset; an old stored Email.Reset doesn't count
//     without the opt-in made with the password (resetOptedIn).
//   - Using the code ends every session of the account and any pending
//     session recovery, in the same transaction, and emails the recovery
//     address and the account's addresses that receive mail. Two-factor
//     authentication stays on: for an account that has it, the new password
//     alone does not sign in (Proton turns it off; this server does not, so
//     that a mailbox is not enough to take over such an account). An
//     account without a second factor is as safe as its recovery mailbox,
//     as with any email reset; organizations turn it off for their members
//     unless they choose otherwise (resetByCodeDisabled).
const (
	resetCodeDigits   = 8
	resetCodeTTL      = 15 * time.Minute
	resetCodeAttempts = 5
	// resetSendsAccount and resetSendsIP are how many codes one account, and
	// one client address, can ask for per login-limit window.
	resetSendsAccount = 3
	resetSendsIP      = 10

	mailPasswordResetCode = "password_reset_code"
	mailPasswordResetDone = "password_reset_done"

	// emailResetOptInKey, in user_settings, records that the owner turned
	// on "Allow recovery by email" with their password (resetOptedIn).
	emailResetOptInKey = "_emailResetOptIn"
)

func (s *Server) passwordResetRoutes() {
	s.handle("POST /core/v4/reset", false, s.requestResetCode)
	s.handle("GET /core/v4/reset/{username}/{token}", false, s.validateResetCode)
	s.handle("POST /core/v4/keys/reset", false, s.resetKeys)
	s.handle("POST /core/v4/verify/phone", true, s.verifyPhone)
}

// emailResetEnabled says whether this server offers password reset by
// email at all.
func (s *Server) emailResetEnabled() bool { return s.cfg.Mailer != nil && s.cfg.EmailReset }

// resetEmailOf returns the recovery email an account can be reset with, or
// "" when it cannot be reset by email.
func (s *Server) resetEmailOf(q querier, userID string) (string, error) {
	if userID == "" || !s.emailResetEnabled() {
		return "", nil
	}
	if ok, err := s.resettable(q, userID, emailResetOptInKey); err != nil || !ok {
		return "", err
	}
	st, _, err := storedSettings(q, userID)
	if err != nil {
		return "", err
	}
	email, _ := st["Email"].(map[string]any)
	addr, _ := email["Value"].(string)
	status, _ := email["Status"].(float64)
	reset, _ := email["Reset"].(float64)
	addr = normEmail(addr)
	if addr == "" || status != 1 || reset != 1 || !validEmail(addr) {
		return "", nil
	}
	return addr, nil
}

// resettable says whether an account may be reset with a code (by email or
// text message): it is open, not disabled, not blocked (resetBlockedReason),
// and its owner opted in with their password (optInKey).
func (s *Server) resettable(q querier, userID, optInKey string) (bool, error) {
	var suspended, scimSuspended int
	var name, closedOrg string
	if err := q.QueryRow(`SELECT suspended, scim_suspended, name, closed_org FROM users WHERE id=?`, userID).Scan(&suspended, &scimSuspended, &name, &closedOrg); err != nil {
		return false, ignoreNoRows(err)
	}
	// A closed account (an organization removed it, org_members.go
	// deleteMember) must not open again, nor a disabled member's.
	if suspended != 0 || scimSuspended != 0 || closedOrg != "" || name == "deleted-"+userID {
		return false, nil
	}
	var disabled int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND state=0`, userID).Scan(&disabled); err != nil || disabled > 0 {
		return false, err
	}
	if ok, err := resetOptedIn(q, userID, optInKey); err != nil || !ok {
		return false, err
	}
	if reason, err := s.resetBlockedReason(q, userID); err != nil || reason != "" {
		return false, err
	}
	return true, nil
}

// resetBlockedReason says why an account can never be reset by email, or
// "": it signs in through single sign-on, or its organization manages its
// keys (an administrator resets it, with the organization's copies).
func (s *Server) resetBlockedReason(q querier, userID string) (string, error) {
	if sso, err := isSSO(q, userID); err != nil || sso {
		return "Your account signs in through your organization. Ask your administrator to recover it", err
	}
	if refused, err := s.passwordRefusedBySSO(q, userID); err != nil || refused {
		return "Your organization requires single sign-on. Ask your administrator to recover your account", err
	}
	var managed int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND private=0`, userID).Scan(&managed); err != nil {
		return "", err
	}
	if managed > 0 {
		return "Your organization manages your account. Ask your administrator to reset your password", nil
	}
	// An administrator of an organization (one with a key, or with other
	// members; every account is the owner of its own one) holds the
	// organization's key: a reset would leave it locked under the old keys,
	// and a mailbox would be enough to take over the organization.
	var admin int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members m JOIN organizations o ON o.id=m.org_id
		WHERE m.user_id=? AND (m.role=? OR m.owner=1)
		AND (COALESCE(o.private_key,'')<>'' OR (SELECT COUNT(*) FROM org_members x WHERE x.org_id=o.id)>1)`, userID, memberRoleAdmin).Scan(&admin); err != nil {
		return "", err
	}
	if admin > 0 {
		return "Organization administrators can't reset their password by email or text message. Use your recovery phrase, or ask another administrator", nil
	}
	if off, err := resetByCodeDisabledByOrg(q, userID); err != nil || off {
		return "Your organization doesn't allow password reset by email or text message. Use your recovery phrase", err
	}
	return "", nil
}

// resetByCodeDisabledByOrg says whether the account's organization turned
// off reset by email and text message (resetByCodeDisabled; a real
// organization has it off unless it turned it on). It reads through q, so
// that it works inside resetKeys' transaction.
func resetByCodeDisabledByOrg(q querier, userID string) (bool, error) {
	var orgID, raw string
	err := q.QueryRow(`SELECT o.id, o.settings FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=?`, userID).Scan(&orgID, &raw)
	if err != nil {
		return false, ignoreNoRows(err)
	}
	var settings map[string]any
	json.Unmarshal([]byte(raw), &settings)
	withOthers, err := orgWithOthers(q, orgID)
	if err != nil {
		return false, err
	}
	return resetByCodeDisabled(settings, withOthers), nil
}

// resetOptedIn says whether the owner turned on "Allow recovery by email"
// (emailResetOptInKey) or "by phone" (phoneResetOptInKey) on a server that
// offers it (updateResetOptIn), with their password and second factor. A
// stored Email.Reset alone may come from a version that had no reset by
// email, and does not count.
func resetOptedIn(q querier, userID, key string) (bool, error) {
	var raw string
	if err := q.QueryRow(`SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw); err != nil {
		return false, ignoreNoRows(err)
	}
	var saved map[string]any
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return false, err
	}
	return saved[key] == true, nil
}

// recoveryMethodsWithCodes answers GET core/v4/users/reset on a server
// with reset by email or text message: the same for every username, without
// looking it up, so the answer does not tell who has an account, a recovery
// email or phone, or a recovery phrase. A method the account lacks fails
// when used, like a wrong code or phrase. Not even a masked address or
// number is shown: a made-up one can be told apart from real ones (by
// spelling the name another way, or by its shape), so the page says "its
// recovery email" (web/scripts/ledger-auth.mjs).
func (s *Server) recoveryMethodsWithCodes(name string) (J, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errBadInput
	}
	var methods []string
	if s.emailResetEnabled() {
		methods = append(methods, "email")
	}
	if s.smsResetEnabled() {
		methods = append(methods, "sms")
	}
	return J{"Type": "internal", "Methods": append(methods, "mnemonic"), "Email": "", "Phone": "", "HasEmergencyContacts": false}, nil
}

// Where a reset code is sent: the column password_reset_codes.channel.
const (
	resetChannelEmail = "email"
	resetChannelSMS   = "sms"
)

// resetDestOf returns where an account's code for channel goes (its
// recovery email or phone), or "" when it cannot be reset that way.
func (s *Server) resetDestOf(q querier, userID, channel string) (string, error) {
	if channel == resetChannelSMS {
		return s.resetPhoneOf(q, userID)
	}
	return s.resetEmailOf(q, userID)
}

// resetBinding is the destination a code's HMAC is bound to: the address
// for email (as before there were channels), "sms:" and the number for SMS,
// so that a code never redeems for another channel.
func resetBinding(channel, dest string) string {
	if channel == resetChannelSMS {
		return "sms:" + dest
	}
	return dest
}

// resetCodeHash binds a code to the account, the recovery address it was
// sent to and the password it replaces: once the address or the password
// changes, a code sent before no longer works.
func (s *Server) resetCodeHash(userID, addr string, srpSalt []byte, code string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("password-reset:" + userID + ":" + addr + ":" + hex.EncodeToString(srpSalt) + ":" + code))
	return hex.EncodeToString(m.Sum(nil))
}

// resetCodeBinding is what a code is bound to now (resetCodeHash): the
// password's salt and verifier, so that any password change voids it.
func resetCodeBinding(q querier, userID string) ([]byte, error) {
	var salt, verifier []byte
	if err := q.QueryRow(`SELECT srp_salt, srp_verifier FROM users WHERE id=?`, userID).Scan(&salt, &verifier); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(append(append([]byte{}, salt...), verifier...))
	return sum[:], nil
}

// reserveAll takes one attempt from every counter, or none when one is used
// up (sign-in's reserve, so that parallel requests can't overrun a limit).
func (s *Server) reserveAll(ls []failLimit) bool {
	for i, l := range ls {
		if !s.reserve(l.key, l.max) {
			for _, taken := range ls[:i] {
				s.unreserve(taken.key)
			}
			return false
		}
	}
	return true
}

func newResetCode() (string, error) {
	limit := big.NewInt(1)
	for range resetCodeDigits {
		limit.Mul(limit, big.NewInt(10))
	}
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", resetCodeDigits, n), nil
}

// requestResetCode sends a reset code to the recovery email, or by text
// message to the recovery phone. The answer is the same whether or not the
// account exists or can be reset that way.
func (s *Server) requestResetCode(c *ctx) (J, error) {
	var req struct{ Username, Method, Email, Phone string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	// The web client asks for "phone" (requestLoginResetToken).
	channel := resetChannelEmail
	switch {
	case req.Method == "phone" || req.Method == "sms" || (req.Method == "" && req.Phone != ""):
		channel = resetChannelSMS
	case req.Method != "" && req.Method != "email":
		return nil, errBadInput
	}
	if channel == resetChannelSMS {
		if !s.smsResetEnabled() {
			return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server cannot send text messages. Use your recovery email or recovery phrase")
		}
	} else if !s.emailResetEnabled() {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server cannot reset a password by email. Use your recovery phrase")
	}
	name := strings.ToLower(strings.TrimSpace(req.Username))
	if name == "" {
		return nil, errBadInput
	}
	userID, _, _, err := s.lookupLogin(req.Username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if userID != "" {
		if ok, err := s.mayUseHost(c.r, userID); err != nil {
			return nil, err
		} else if !ok {
			userID = ""
		}
	}
	// Counted per account (whichever of its names is typed), or per typed
	// name, and per client address, for both channels together.
	account := name
	if userID != "" {
		account = userID
	}
	// Only the client address's limit says so: an account's limit, shared
	// by its names, would tell which names belong to an account.
	if !s.reserveAll([]failLimit{{"resetsend-ip:" + s.clientIP(c.r), resetSendsIP}}) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Too many codes were asked for. Please try again later")
	}
	if !s.reserveAll([]failLimit{{"resetsend:" + account, resetSendsAccount}}) {
		return J{}, nil
	}
	dest, err := s.resetDestOf(s.st.DB, userID, channel)
	if err != nil {
		return nil, err
	}
	if dest == "" {
		return J{}, nil
	}
	if channel == resetChannelSMS {
		if req.Phone != "" {
			if p, ok := normPhone(req.Phone); !ok || p != dest {
				return J{}, nil
			}
		}
		// The server-wide cap answers like any other request (only real
		// accounts spend it, so a different answer would tell them apart).
		if !s.takeSMS(smsBudgetReset) {
			return J{}, nil
		}
	} else if (req.Email != "" && normEmail(req.Email) != dest) || !s.mailable(c, dest) {
		return J{}, nil
	}
	salt, err := resetCodeBinding(s.st.DB, userID)
	if err != nil {
		return nil, err
	}
	code, err := newResetCode()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if _, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO password_reset_codes(user_id,code_hash,expires,attempts,created,channel) VALUES(?,?,?,0,?,?)
		ON CONFLICT(user_id) DO UPDATE SET code_hash=excluded.code_hash, expires=excluded.expires, attempts=0, created=excluded.created, channel=excluded.channel`,
		userID, s.resetCodeHash(userID, resetBinding(channel, dest), salt, code), now.Add(resetCodeTTL).Unix(), now.Unix(), channel); err != nil {
		return nil, err
	}
	brand := s.brand()
	if channel == resetChannelSMS {
		s.sendSMS(smsPasswordResetCode, dest, fmt.Sprintf(
			"Your %s password reset code is %s. It works for 15 minutes. Don't share it with anyone. If you didn't ask for it, ignore this message.",
			brand, code))
		return J{}, nil
	}
	s.queueMail(mailPasswordResetCode, dest, fmt.Sprintf("Your %s password reset code", brand), fmt.Sprintf(
		"Someone asked to reset the password of the %s account %s.\n\n"+
			"Your code is:\n\n    %s\n\nIt works for 15 minutes.\n\n"+
			"Resetting the password gets you back into the account, but not your files, calendars and contacts from before: "+
			"they are kept, locked, until you unlock them with your old password, a recovery file or a device you used before. "+
			"If you have your recovery phrase, use it instead: it keeps them.\n\n"+
			"If you did not ask for this, do not share the code with anyone. Your password has not changed.\n",
		brand, publicEmail(name), code))
	return J{}, nil
}

// checkResetCode checks a code against the account's, counting a wrong one
// against the code's tries and the sign-in limits. It returns the account
// and the channel the code was sent through.
func (s *Server) checkResetCode(c *ctx, username, code string) (string, string, error) {
	wrong := errf(http.StatusUnprocessableEntity, codeInvalidValue, "The code is wrong or no longer valid")
	if !s.emailResetEnabled() && !s.smsResetEnabled() {
		return "", "", wrong
	}
	userID, _, _, err := s.lookupLogin(username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	// Where the account may not sign in, its code is no code (org_home.go).
	if userID != "" {
		if ok, err := s.mayUseHost(c.r, userID); err != nil {
			return "", "", err
		} else if !ok {
			userID = ""
		}
	}
	account := strings.ToLower(strings.TrimSpace(username))
	if userID != "" {
		account = userID
	}
	limits := s.loginLimits(c.r, "reset:"+account)
	// As for sending: only the client address's limit says so.
	if !s.reserveAll(limits[:1]) {
		return "", "", errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many failed attempts. Please try again later")
	}
	if !s.reserveAll(limits[1:]) {
		return "", "", wrong
	}
	if userID == "" || len(code) != resetCodeDigits {
		return "", "", wrong
	}
	// The try is taken before the code is compared, so parallel guesses
	// can't get more than resetCodeAttempts.
	var hash, channel string
	err = s.st.DB.QueryRowContext(c.Context(), `UPDATE password_reset_codes SET attempts=attempts+1
		WHERE user_id=? AND attempts<? AND expires>=? RETURNING code_hash, channel`, userID, resetCodeAttempts, time.Now().Unix()).Scan(&hash, &channel)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", wrong
	} else if err != nil {
		return "", "", err
	}
	dest, err := s.resetDestOf(s.st.DB, userID, channel)
	if err != nil {
		return "", "", err
	}
	salt, err := resetCodeBinding(s.st.DB, userID)
	if err != nil {
		return "", "", err
	}
	if dest == "" || !hmac.Equal([]byte(hash), []byte(s.resetCodeHash(userID, resetBinding(channel, dest), salt, code))) {
		return "", "", wrong
	}
	// A right code gives its try back, and clears the account's counters.
	if _, err := s.st.DB.ExecContext(c.Context(), `UPDATE password_reset_codes SET attempts=attempts-1 WHERE user_id=? AND attempts>0`, userID); err != nil {
		return "", "", err
	}
	s.succeededAll(limits)
	return userID, channel, nil
}

var errNotResettable = errf(http.StatusUnprocessableEntity, codeNotAllowed, "This account cannot be reset this way. Ask your administrator")

func (s *Server) validateResetCode(c *ctx) (J, error) {
	userID, channel, err := s.checkResetCode(c, c.r.PathValue("username"), c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if dest, err := s.resetDestOf(s.st.DB, userID, channel); err != nil {
		return nil, err
	} else if dest == "" {
		return nil, errNotResettable
	}
	c, err = s.asUser(c, userID)
	if err != nil {
		return nil, err
	}
	keys, err := s.resetUserKeysJSON(c.db(), userID)
	if err != nil {
		return nil, err
	}
	addresses, err := s.addressList(c)
	if err != nil {
		return nil, err
	}
	v6, err := v6KeysEnabled(c.db(), userID)
	if err != nil {
		return nil, err
	}
	tf, err := s.twoFactorSettings(userID)
	if err != nil {
		return nil, err
	}
	sessions, err := s.resetSessionsJSON(c, userID)
	if err != nil {
		return nil, err
	}
	// The recovery contacts who can help unlock the old keys after the
	// reset (recovery_contacts.go): the page offers to ask them.
	accesses, err := resetDelegatedAccessesJSON(c.db(), userID)
	if err != nil {
		return nil, err
	}
	// The organization's password rules, which the reset page checks the new
	// password against (account_password_policies.go).
	policies, err := s.passwordPoliciesForUser(c.db(), userID, c.r.Header.Get("x-pm-locale"))
	if err != nil {
		return nil, err
	}
	return J{
		"UserID": userID, "UserKeys": keys, "Addresses": addresses, "ToMigrate": 0,
		"SupportPgpV6Keys": boolInt(v6), "PasswordPolicies": policies, "PasswordMode": 1,
		"DelegatedAccesses": accesses, "Sessions": sessions, "2FA": J{"Enabled": tf["Enabled"]},
		"Methods": []string{channel},
	}, nil
}

// resetUserKeysJSON lists every user key with what a device backup needs
// to open it: its fingerprint, whether it is active, and the recovery file
// secret.
func (s *Server) resetUserKeysJSON(q querier, userID string) ([]J, error) {
	rows, err := q.Query(`SELECT id, private_key, is_primary, active FROM user_keys WHERE user_id=? ORDER BY active DESC, is_primary DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []J{}
	for rows.Next() {
		var id, pk string
		var primary, active int
		if err := rows.Scan(&id, &pk, &primary, &active); err != nil {
			return nil, err
		}
		fp := ""
		if info, err := cryptocompat.InspectKey(pk); err == nil {
			fp = info.Fingerprint
		}
		keys = append(keys, J{"ID": id, "Version": 3, "Primary": primary, "Active": active, "PrivateKey": pk, "Fingerprint": fp,
			"RecoverySecret": nil, "RecoverySecretSignature": nil})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return keys, s.addRecoverySecrets(userID, keys)
}

// resetSessionsJSON lists the account's sessions, so the reset page can
// suggest resetting from one of them, which loses no data.
func (s *Server) resetSessionsJSON(c *ctx, userID string) ([]J, error) {
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT s.created, COALESCE(i.app_version,'') FROM sessions s
		LEFT JOIN session_info i ON i.uid=s.uid WHERE s.user_id=? AND COALESCE(i.by_admin,0)=0 ORDER BY s.created`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var created int64
		var appVersion string
		if err := rows.Scan(&created, &appVersion); err != nil {
			return nil, err
		}
		_, name := clientName(s.brand(), appVersion)
		out = append(out, J{"CreateTime": created, "LocalizedClientName": name})
	}
	return out, rows.Err()
}

// resetKeys sets a new password with a reset code: a new primary user key,
// a new key for each address, and the new key salt and SRP verifier. The
// old keys become inactive and the owner's personal volumes locked.
func (s *Server) resetKeys(c *ctx) (J, error) {
	var req struct {
		Username, Token, KeySalt string
		PrimaryKey               string
		AddressKeys              []addressKeyInput
		Auth                     *srpAuth
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !validKeySalt(req.KeySalt) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Invalid key salt")
	}
	salt, verifier, err := req.Auth.decode()
	if err != nil {
		return nil, err
	}
	pk, err := parseLockedKey(req.PrimaryKey)
	if err != nil {
		return nil, err
	}
	version := keyVersion(pk)
	userID, _, err := s.checkResetCode(c, req.Username, req.Token)
	if err != nil {
		return nil, err
	}
	if c, err = s.asUser(c, userID); err != nil {
		return nil, err
	}
	var recovery, channel string
	var mails []int64
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		mails = nil
		if err := tx.QueryRow(`SELECT channel FROM password_reset_codes WHERE user_id=?`, userID).Scan(&channel); errors.Is(err, sql.ErrNoRows) {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The code is wrong or no longer valid")
		} else if err != nil {
			return err
		}
		var err error
		if recovery, err = s.resetDestOf(tx, userID, channel); err != nil {
			return err
		} else if recovery == "" {
			return errNotResettable
		}
		oldSalt, err := resetCodeBinding(tx, userID)
		if err != nil {
			return err
		}
		// The code is used up with the reset, or not at all.
		res, err := tx.Exec(`DELETE FROM password_reset_codes WHERE user_id=? AND channel=? AND code_hash=? AND expires>=? AND attempts<=?`,
			userID, channel, s.resetCodeHash(userID, resetBinding(channel, recovery), oldSalt, req.Token), time.Now().Unix(), resetCodeAttempts)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The code is wrong or no longer valid")
		}
		if version == 6 {
			if err := s.requireV6Keys(tx, userID); err != nil {
				return err
			}
		}
		if err := s.requireProfileKey(tx, userID, req.PrimaryKey); err != nil {
			return err
		}
		// Every address gets a new key.
		rows, err := tx.Query(`SELECT id FROM addresses WHERE user_id=?`, userID)
		if err != nil {
			return err
		}
		var addrs []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			addrs = append(addrs, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		given := map[string]bool{}
		for _, ak := range req.AddressKeys {
			given[ak.AddressID] = true
		}
		for _, a := range addrs {
			if !given[a] {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Every address needs a new key")
			}
		}
		// The old keys stay, inactive, locked with the old password.
		if _, err := tx.Exec(`UPDATE user_keys SET old_key_salt=(SELECT key_salt FROM users WHERE id=?), active=0, is_primary=0
			WHERE user_id=? AND active=1`, userID, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO user_keys(id,user_id,private_key,is_primary,key_version,active) VALUES(?,?,?,1,?,1)`,
			store.NewID(), userID, req.PrimaryKey, version); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO inactive_address_keys(key_id, by_reset) SELECT k.id, 1 FROM address_keys k JOIN addresses a ON a.id=k.address_id
			WHERE a.user_id=? AND k.id NOT IN (SELECT key_id FROM inactive_address_keys)`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE address_keys SET is_primary=0 WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`, userID); err != nil {
			return err
		}
		for _, ak := range req.AddressKeys {
			ak.Primary = 1
			if _, err := s.insertAddressKey(tx, userID, ak); err != nil {
				return err
			}
		}
		if err := s.recordSetupSKLs(tx, req.AddressKeys); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE users SET key_salt=?, srp_salt=?, srp_verifier=? WHERE id=?`, req.KeySalt, salt, verifier, userID); err != nil {
			return err
		}
		if err := markMnemonicOutdated(tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM session_recovery WHERE user_id=?`, userID); err != nil {
			return err
		}
		// A request to let the organization manage the account holds copies
		// of the old keys only: it waits for the member again (as after a new
		// key, keys_pqc.go createUserKey).
		if _, err := tx.Exec(`UPDATE org_unprivatizations SET state=?, private_keys=NULL, activation_token=NULL
			WHERE state=? AND member_id IN (SELECT id FROM org_members WHERE user_id=?)`, unprivPending, unprivReady, userID); err != nil {
			return err
		}
		// Whoever was signed in, with the old password or a stolen session, is
		// signed out, with the reset or not at all.
		if err := endUserSessionsTx(tx, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE volumes SET locked=1 WHERE user_id=? AND org_id='' AND state=1`, userID); err != nil {
			return err
		}
		if err := resetDelegatedAccessesTx(tx, userID); err != nil {
			return err
		}
		if err := addUserEvent(tx, userID, userEventUser); err != nil {
			return err
		}
		tenant := ""
		if err := tx.QueryRow(`SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&tenant); err != nil {
			return err
		}
		action := "account.password_reset_email"
		if channel == resetChannelSMS {
			action = "account.password_reset_sms"
		}
		if err := appendAuditTx(tx, auditRecord{tenant: tenant, user: userID, action: action,
			ip: s.clientIP(c.r), requestID: obs.RequestID(c.Context())}); err != nil {
			return err
		}
		mails, err = s.resetDoneMails(tx, userID, channel, recovery, c.serverBaseURL())
		return err
	})
	if err != nil {
		return nil, err
	}
	s.deliverSoon(mails)
	if channel == resetChannelSMS && s.takeSMS(smsBudgetReset) {
		s.sendSMS(smsPasswordResetDone, recovery, fmt.Sprintf(
			"The password of your %s account was reset with a code sent to this phone, and every device was signed out. "+
				"If it wasn't you, reset it again from a safe device and tell your administrator.", s.brand()))
	}
	return J{}, nil
}

// resetDoneMails tells the account's recovery email and its own addresses
// that the password was reset, in tx. After a reset by text message
// (channel sms, recovery the phone), the recovery email is told if it was
// verified.
func (s *Server) resetDoneMails(tx *sql.Tx, userID, channel, recovery, base string) ([]int64, error) {
	how, ifNot := "a code sent to its recovery email", "someone can read your recovery email. Reset your password again from a "+
		"safe device, change your recovery email's password, and tell your administrator."
	if channel == resetChannelSMS {
		how, ifNot = "a code sent by text message to its recovery phone", "someone can read your recovery phone's messages. "+
			"Reset your password again from a safe device, and tell your administrator and your phone company."
		var err error
		if recovery, err = s.verifiedRecoveryEmail(tx, userID); err != nil {
			return nil, err
		}
	}
	var to []string
	if recovery != "" {
		to = append(to, recovery)
	}
	rows, err := tx.Query(`SELECT email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return nil, err
		}
		// Addresses on this server's own domain receive no mail (notify.go).
		if e = normEmail(publicEmail(e)); e != recovery && s.outsideAddress(e, base) {
			to = append(to, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	brand := s.brand()
	var ids []int64
	for _, addr := range to {
		id, err := s.enqueueMailTx(tx, mailPasswordResetDone, addr, fmt.Sprintf("Your %s password was reset", brand), fmt.Sprintf(
			"The password of your %s account was reset with %s, at %s (UTC). "+
				"Every device was signed out.\n\n"+
				"Your files, calendars and contacts from before are kept, locked. To open them again, sign in and unlock them "+
				"with your old password, a recovery file or a device you used before (Settings, under Recovery). "+
				"Your old recovery phrase no longer works: sign in and make a new one in Settings, under Recovery.\n\n"+
				"If you did not do this, %s\n",
			brand, how, time.Now().UTC().Format("2006-01-02 15:04"), ifNot))
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}
