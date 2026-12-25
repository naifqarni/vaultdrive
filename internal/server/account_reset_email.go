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
// They are kept (inactive), so that a later release can open them again
// with a recovery file, a device backup or the old password. Nothing does
// yet, and the reset marks the recovery phrase outdated (it held the old
// keys), so the Recovery page and the reset page say before anyone resets
// that the old files stay locked, and the done mail asks for a new phrase.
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
//     without the opt-in made with the password (emailResetOptedIn).
//   - Using the code ends every session of the account and any pending
//     session recovery, in the same transaction, and emails the recovery
//     address and the account's addresses that receive mail. Two-factor
//     authentication stays on: the new password
//     alone does not sign in (Proton turns it off; this server does not, so
//     that a mailbox is never enough to take over an account).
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
	// on "Allow recovery by email" with their password (emailResetOptedIn).
	emailResetOptInKey = "_emailResetOptIn"
)

func (s *Server) passwordResetRoutes() {
	s.handle("POST /core/v4/reset", false, s.requestResetCode)
	s.handle("GET /core/v4/reset/{username}/{token}", false, s.validateResetCode)
	s.handle("POST /core/v4/keys/reset", false, s.resetKeys)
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
	var suspended, scimSuspended int
	var name, closedOrg string
	if err := q.QueryRow(`SELECT suspended, scim_suspended, name, closed_org FROM users WHERE id=?`, userID).Scan(&suspended, &scimSuspended, &name, &closedOrg); err != nil {
		return "", ignoreNoRows(err)
	}
	// A closed account (an organization removed it, org_members.go
	// deleteMember) must not open again, nor a disabled member's.
	if suspended != 0 || scimSuspended != 0 || closedOrg != "" || name == "deleted-"+userID {
		return "", nil
	}
	var disabled int
	if err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND state=0`, userID).Scan(&disabled); err != nil || disabled > 0 {
		return "", err
	}
	if ok, err := emailResetOptedIn(q, userID); err != nil || !ok {
		return "", err
	}
	if reason, err := s.resetBlockedReason(q, userID); err != nil || reason != "" {
		return "", err
	}
	st, err := s.loadSettings(userID)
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
		return "Organization administrators can't reset their password by email. Use your recovery phrase, or ask another administrator", nil
	}
	return "", nil
}

// emailResetOptedIn says whether the owner turned on "Allow recovery by
// email" on a server that offers it (updateEmailReset), with their password
// and second factor. A stored Email.Reset alone may come from a version
// that had no reset by email, and does not count.
func emailResetOptedIn(q querier, userID string) (bool, error) {
	var raw string
	if err := q.QueryRow(`SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw); err != nil {
		return false, ignoreNoRows(err)
	}
	var saved map[string]any
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return false, err
	}
	return saved[emailResetOptInKey] == true, nil
}

// recoveryMethodsWithEmail answers GET core/v4/users/reset on a server
// with email reset: the same for every username, without looking it up, so
// the answer does not tell who has an account, a recovery email or a
// recovery phrase. A method the account lacks fails when used, like a wrong
// code or phrase. Not even a masked address is shown: a made-up one can be
// told apart from real ones (by spelling the name another way, or by its
// shape), so the page says "its recovery email" (web/scripts/ledger-auth.mjs).
func (s *Server) recoveryMethodsWithEmail(name string) (J, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errBadInput
	}
	return J{"Type": "internal", "Methods": []string{"email", "mnemonic"}, "Email": "", "Phone": "", "HasEmergencyContacts": false}, nil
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

// requestResetCode mails a reset code to the recovery email. The answer is
// the same whether or not the account exists or can be reset by email.
func (s *Server) requestResetCode(c *ctx) (J, error) {
	var req struct{ Username, Method, Email, Phone string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Method == "phone" || req.Phone != "" {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server cannot send text messages. Use your recovery email or recovery phrase")
	}
	if req.Method != "" && req.Method != "email" {
		return nil, errBadInput
	}
	if !s.emailResetEnabled() {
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
	// name, and per client address.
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
	addr, err := s.resetEmailOf(s.st.DB, userID)
	if err != nil {
		return nil, err
	}
	if addr == "" || (req.Email != "" && normEmail(req.Email) != addr) || !s.mailable(c, addr) {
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
	if _, err := s.st.DB.ExecContext(c.Context(), `INSERT INTO password_reset_codes(user_id,code_hash,expires,attempts,created) VALUES(?,?,?,0,?)
		ON CONFLICT(user_id) DO UPDATE SET code_hash=excluded.code_hash, expires=excluded.expires, attempts=0, created=excluded.created`,
		userID, s.resetCodeHash(userID, addr, salt, code), now.Add(resetCodeTTL).Unix(), now.Unix()); err != nil {
		return nil, err
	}
	brand := s.brand()
	s.queueMail(mailPasswordResetCode, addr, fmt.Sprintf("Your %s password reset code", brand), fmt.Sprintf(
		"Someone asked to reset the password of the %s account %s.\n\n"+
			"Your code is:\n\n    %s\n\nIt works for 15 minutes.\n\n"+
			"Resetting the password gets you back into the account, but not your files, calendars and contacts from before: "+
			"they are kept, locked, and can't be opened for now. If you have your recovery phrase, use it instead: it keeps them.\n\n"+
			"If you did not ask for this, do not share the code with anyone. Your password has not changed.\n",
		brand, publicEmail(name), code))
	return J{}, nil
}

// checkResetCode checks a code against the account's, counting a wrong one
// against the code's tries and the sign-in limits. It returns the account.
func (s *Server) checkResetCode(c *ctx, username, code string) (string, error) {
	wrong := errf(http.StatusUnprocessableEntity, codeInvalidValue, "The code is wrong or no longer valid")
	if !s.emailResetEnabled() {
		return "", wrong
	}
	userID, _, _, err := s.lookupLogin(username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	account := strings.ToLower(strings.TrimSpace(username))
	if userID != "" {
		account = userID
	}
	limits := s.loginLimits(c.r, "reset:"+account)
	// As for sending: only the client address's limit says so.
	if !s.reserveAll(limits[:1]) {
		return "", errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many failed attempts. Please try again later")
	}
	if !s.reserveAll(limits[1:]) {
		return "", wrong
	}
	if userID == "" || len(code) != resetCodeDigits {
		return "", wrong
	}
	// The try is taken before the code is compared, so parallel guesses
	// can't get more than resetCodeAttempts.
	var hash string
	err = s.st.DB.QueryRowContext(c.Context(), `UPDATE password_reset_codes SET attempts=attempts+1
		WHERE user_id=? AND attempts<? AND expires>=? RETURNING code_hash`, userID, resetCodeAttempts, time.Now().Unix()).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", wrong
	} else if err != nil {
		return "", err
	}
	addr, err := s.resetEmailOf(s.st.DB, userID)
	if err != nil {
		return "", err
	}
	salt, err := resetCodeBinding(s.st.DB, userID)
	if err != nil {
		return "", err
	}
	if addr == "" || !hmac.Equal([]byte(hash), []byte(s.resetCodeHash(userID, addr, salt, code))) {
		return "", wrong
	}
	// A right code gives its try back, and clears the account's counters.
	if _, err := s.st.DB.ExecContext(c.Context(), `UPDATE password_reset_codes SET attempts=attempts-1 WHERE user_id=? AND attempts>0`, userID); err != nil {
		return "", err
	}
	s.succeededAll(limits)
	return userID, nil
}

func (s *Server) validateResetCode(c *ctx) (J, error) {
	userID, err := s.checkResetCode(c, c.r.PathValue("username"), c.r.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if addr, err := s.resetEmailOf(s.st.DB, userID); err != nil {
		return nil, err
	} else if addr == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This account cannot be reset by email. Ask your administrator")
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
	return J{
		"UserID": userID, "UserKeys": keys, "Addresses": addresses, "ToMigrate": 0,
		"SupportPgpV6Keys": boolInt(v6), "PasswordPolicies": []any{}, "PasswordMode": 1,
		"DelegatedAccesses": []any{}, "Sessions": sessions, "2FA": J{"Enabled": tf["Enabled"]},
		"Methods": []string{"email"},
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
	userID, err := s.checkResetCode(c, req.Username, req.Token)
	if err != nil {
		return nil, err
	}
	if c, err = s.asUser(c, userID); err != nil {
		return nil, err
	}
	var recovery string
	var mails []int64
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		mails = nil
		var err error
		if recovery, err = s.resetEmailOf(tx, userID); err != nil {
			return err
		} else if recovery == "" {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This account cannot be reset by email. Ask your administrator")
		}
		oldSalt, err := resetCodeBinding(tx, userID)
		if err != nil {
			return err
		}
		// The code is used up with the reset, or not at all.
		res, err := tx.Exec(`DELETE FROM password_reset_codes WHERE user_id=? AND code_hash=? AND expires>=? AND attempts<=?`,
			userID, s.resetCodeHash(userID, recovery, oldSalt, req.Token), time.Now().Unix(), resetCodeAttempts)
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
		if err := addUserEvent(tx, userID, userEventUser); err != nil {
			return err
		}
		tenant := ""
		if err := tx.QueryRow(`SELECT tenant_id FROM users WHERE id=?`, userID).Scan(&tenant); err != nil {
			return err
		}
		if err := appendAuditTx(tx, auditRecord{tenant: tenant, user: userID, action: "account.password_reset_email",
			ip: s.clientIP(c.r), requestID: obs.RequestID(c.Context())}); err != nil {
			return err
		}
		mails, err = s.resetDoneMails(tx, userID, recovery, c.serverBaseURL())
		return err
	})
	if err != nil {
		return nil, err
	}
	s.deliverSoon(mails)
	return J{}, nil
}

// resetDoneMails tells the account's recovery email and its own addresses
// that the password was reset, in tx.
func (s *Server) resetDoneMails(tx *sql.Tx, userID, recovery, base string) ([]int64, error) {
	to := []string{recovery}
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
			"The password of your %s account was reset with a code sent to its recovery email, at %s (UTC). "+
				"Every device was signed out.\n\n"+
				"Your files, calendars and contacts from before are kept, locked, and can't be opened for now. "+
				"Your old recovery phrase no longer works: sign in and make a new one in Settings, under Recovery.\n\n"+
				"If you did not do this, someone can read your recovery email. Reset your password again from a "+
				"safe device, change your recovery email's password, and tell your administrator.\n",
			brand, time.Now().UTC().Format("2006-01-02 15:04")))
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}
