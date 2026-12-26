package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// accountRoutes registers every account-side route outside the SRP login.
func (s *Server) accountRoutes() {
	s.accountSessionRoutes()
	s.accountForkRoutes()
	s.accountSignupRoutes()
	s.accountPasswordRoutes()
	s.passwordReminderRoutes()
	s.accountSettingsRoutes()
	s.accountKeyRoutes()
	s.postQuantumRoutes()
	s.accountMiscRoutes()
	s.account2FARoutes()
	s.accountRecoveryRoutes()
	s.registerRecoveryEmailVerify()
	s.accountLogRoutes()
}

// User settings are the defaults below, overlaid with the values the user
// changed, which are kept as one JSON object per user.

func defaultSettings() J {
	return J{
		"Email":    J{"Value": nil, "Status": 0, "Notify": 0, "Reset": 0},
		"Phone":    J{"Value": nil, "Status": 0, "Notify": 0, "Reset": 0},
		"Password": J{"Mode": 1, "ExpirationTime": nil},
		"2FA":      J{"Enabled": 0, "Allowed": 0, "ExpirationTime": nil, "RegisteredKeys": []any{}},
		"News":     0, "Locale": "en_US", "LogAuth": 0, "InvoiceText": "", "Density": 0,
		"Theme": nil, "ThemeType": 0, "DateFormat": 0,
		// The Ledger design (FINAL.md 20, 24): weeks start on Sunday and times are 24-hour in
		// both languages, as in Saudi government and business use. People can still change both.
		"WeekStart": 7, "TimeFormat": 1,
		"Welcome": 0, "WelcomeFlag": 0, "EarlyAccess": 0,
		"Flags": J{"Welcomed": 0, "SupportPgpV6Keys": 0, "EdmOptOut": 0},
		// The Apple clients decode Referral, TOTP and PasswordMode as required
		// fields (PMEventsManager UserSettings); a null or missing one fails
		// the whole settings response.
		"Referral": J{"Link": "", "Eligible": false}, "TOTP": 0, "PasswordMode": 1,
		"DeviceRecovery": 0, "Telemetry": 0, "CrashReports": 0, "HideSidePanel": 0,
		"HighSecurity":           J{"Eligible": 0, "Value": 0},
		"SessionAccountRecovery": 1, "AIAssistantFlags": 0, "Checklists": []any{}, "UsedClientFlags": 0,
		"ProductDisabled": J{"Mail": 0, "Calendar": 0, "Drive": 0, "Pass": 0, "Wallet": 0},
		// Read by the Security page; 0 means no organization policy is enforced.
		"OrganizationPolicy": J{"Enforced": 0},
		// Dark web monitoring, a Proton service this server does not run.
		"BreachAlerts": J{"Eligible": 0, "Value": 0, "EmailNotifications": 0},
	}
}

func (s *Server) loadSettings(userID string) (J, error) {
	out, saved, err := storedSettings(s.st.DB, userID)
	if err != nil {
		return nil, err
	}
	// Two-factor state lives in its own tables (account_2fa.go).
	tf, err := s.twoFactorSettings(userID)
	if err != nil {
		return nil, err
	}
	// No password reset by email or text message on a server that cannot
	// send it (account_reset_email.go, account_reset_sms.go): a stored Reset
	// of 1 is then reported as 0, so the clients don't count the recovery
	// address or phone as a way back into the account (updateResetOptIn).
	// VDResetAvailable (our own field) tells the web app whether to offer the
	// "Allow recovery by email" or "by phone" switch at all
	// (web/scripts/minimal.mjs).
	emailReset, smsReset := s.emailResetEnabled(), s.smsResetEnabled()
	if emailReset || smsReset {
		why, err := s.resetBlockedReason(s.st.DB, userID)
		if err != nil {
			return nil, err
		}
		emailReset, smsReset = emailReset && why == "", smsReset && why == ""
	}
	for _, r := range []struct {
		key, optIn string
		on         bool
	}{{"Email", emailResetOptInKey, emailReset}, {"Phone", phoneResetOptInKey, smsReset}} {
		m, ok := out[r.key].(map[string]any)
		if !ok {
			continue
		}
		// An account that opted in and can't be reset any more (it now
		// administers an organization, say) still sees the switch, to turn
		// it off; turning it on is refused.
		optedIn := saved[r.optIn] == true
		stored, _ := m["Reset"].(float64)
		m["VDResetAvailable"] = r.on || (optedIn && stored == 1)
		if !r.on || !optedIn {
			m["Reset"] = 0
		}
	}
	if err := s.addPasswordReminder(s.st.DB, userID, out, saved); err != nil {
		return nil, err
	}
	out["2FA"] = tf
	if e, ok := tf["Enabled"].(int); ok {
		out["TOTP"] = e & twoFactorTOTP
	}
	return out, nil
}

// storedSettings returns the defaults overlaid with what the account saved
// (out), and the saved row as is (saved), read through q so that a
// transaction can read them on its own connection. Unlike loadSettings it
// adds no two-factor or reset-availability fields.
func storedSettings(q querier, userID string) (out, saved J, err error) {
	out, saved = defaultSettings(), J{}
	var raw string
	err = q.QueryRow(`SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	if err == nil {
		if err := json.Unmarshal([]byte(raw), &saved); err != nil {
			return nil, nil, err
		}
	}
	for k, v := range saved {
		// Keys starting with "_" are the server's own (account_logs.go).
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	return out, saved, nil
}

// saveSetting changes one top-level setting and returns all settings.
func (s *Server) saveSetting(userID, key string, value any) (J, error) {
	var res J
	err := s.st.TxContext(store.WithLocks(context.Background(), "user:"+userID), func(tx *sql.Tx) error {
		var raw string
		saved := J{}
		err := tx.QueryRow(`SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw)
		if err == nil {
			if err := json.Unmarshal([]byte(raw), &saved); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		saved[key] = value
		b, err := json.Marshal(saved)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO user_settings(user_id,data) VALUES(?,?)
			ON CONFLICT(user_id) DO UPDATE SET data=excluded.data`, userID, string(b))
		return err
	})
	if err != nil {
		return nil, err
	}
	if res, err = s.loadSettings(userID); err != nil {
		return nil, err
	}
	return J{"UserSettings": res}, nil
}

// Simple settings: route segment, body field, and whether the value is a
// number (otherwise a string).
var simpleSettings = []struct {
	path, field string
	number      bool
}{
	{"locale", "Locale", false},
	{"invoicetext", "InvoiceText", false},
	{"telemetry", "Telemetry", true},
	{"crashreports", "CrashReports", true},
	{"density", "Density", true},
	{"weekstart", "WeekStart", true},
	{"dateformat", "DateFormat", true},
	{"timeformat", "TimeFormat", true},
	{"earlyaccess", "EarlyAccess", true},
	{"logauth", "LogAuth", true},
	{"hide-side-panel", "HideSidePanel", true},
	{"ai-assistant-flags", "AIAssistantFlags", true},
	{"devicerecovery", "DeviceRecovery", true},
}

func (s *Server) accountSettingsRoutes() {
	s.handle("GET /core/v4/settings", true, func(c *ctx) (J, error) {
		st, err := s.loadSettings(c.userID)
		return J{"UserSettings": st}, err
	})
	for _, ss := range simpleSettings {
		s.handle("PUT /core/v4/settings/"+ss.path, true, func(c *ctx) (J, error) {
			var req J
			if err := c.body(&req); err != nil {
				return nil, err
			}
			v := req[ss.field]
			switch sv := v.(type) {
			case float64:
				if !ss.number {
					return nil, errBadInput
				}
			case string:
				if ss.number || len(sv) > 1024 {
					return nil, errBadInput
				}
			default:
				return nil, errBadInput
			}
			return s.saveSetting(c.userID, ss.field, v)
		})
	}
	s.handle("PUT /core/v4/settings/theme", true, func(c *ctx) (J, error) {
		var req J
		if err := c.body(&req); err != nil {
			return nil, err
		}
		if b, _ := json.Marshal(req); len(b) > 16<<10 {
			return nil, errBadInput
		}
		return s.saveSetting(c.userID, "Theme", req)
	})
	// The web clients show their onboarding modal while UserSettings.WelcomeFlag
	// is 0 and call this route when it is finished, so it must set WelcomeFlag
	// (Welcome is the older name of the same flag).
	s.handle("PUT /core/v4/settings/welcome", true, func(c *ctx) (J, error) {
		if _, err := s.saveSetting(c.userID, "Welcome", 1); err != nil {
			return nil, err
		}
		return s.saveSetting(c.userID, "WelcomeFlag", 1)
	})
	s.handle("PUT /core/v4/settings/flags", true, func(c *ctx) (J, error) {
		var req map[string]any
		if err := c.body(&req); err != nil {
			return nil, err
		}
		cur, err := s.loadSettings(c.userID)
		if err != nil {
			return nil, err
		}
		flags, _ := cur["Flags"].(map[string]any)
		if flags == nil {
			flags = J{}
		}
		// loadSettings shows the check-in opt-out as 0 while the organization
		// enforces check-ins (addPasswordReminder); keep the member's own
		// choice for when it stops.
		delete(flags, "PasswordReminderOptOut")
		if _, saved, err := storedSettings(c.db(), c.userID); err != nil {
			return nil, err
		} else if sf, ok := saved["Flags"].(map[string]any); ok {
			if v, ok := sf["PasswordReminderOptOut"]; ok {
				flags["PasswordReminderOptOut"] = v
			}
		}
		if v, ok := req["SupportPgpV6Keys"]; ok {
			if err := s.checkV6Opt(c, v); err != nil {
				return nil, err
			}
		}
		if v, ok := req["PasswordReminderOptOut"]; ok {
			if err := s.checkReminderOptOut(c, v); err != nil {
				return nil, err
			}
		}
		for k, v := range req {
			if _, ok := v.(float64); ok && k != "PersistPasswordScope" {
				flags[k] = v
			}
		}
		return s.saveSetting(c.userID, "Flags", flags)
	})
	s.handle("PATCH /core/v4/settings/news", true, func(c *ctx) (J, error) {
		var req map[string]any
		if err := c.body(&req); err != nil {
			return nil, err
		}
		// No newsletters are sent; keep the bitmask the client expects.
		return s.saveSetting(c.userID, "News", 0)
	})
	s.handle("PUT /core/v4/settings/email", true, s.updateRecoveryEmail)
	s.handle("PUT /core/v4/settings/email/notify", true, s.updateEmailFlag("Notify"))
	s.handle("PUT /core/v4/settings/email/reset", true, s.updateResetOptIn(emailOptIn))
	s.handle("PUT /core/v4/settings/phone", true, s.updateRecoveryPhone)
	s.handle("PUT /core/v4/settings/phone/reset", true, s.updateResetOptIn(phoneOptIn))
	s.handle("PUT /core/v4/settings/username", true, s.updateUsername)
}

// The recovery email is stored unverified; the link from POST
// core/v4/verify/send verifies it (account_recovery_email_verify.go).
func (s *Server) updateRecoveryEmail(c *ctx) (J, error) {
	var req struct {
		srpProof
		Email string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Email != "" && (!strings.Contains(req.Email, "@") || len(req.Email) > 254) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid email address")
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	cur, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	email, _ := cur["Email"].(map[string]any)
	if email == nil {
		email = J{}
	}
	email["Value"], email["Status"] = nilIfEmpty(req.Email), 0
	res, err := s.saveSetting(c.userID, "Email", email)
	if res != nil && proof != "" {
		res["ServerProof"] = proof
	}
	return res, err
}

func (s *Server) updateEmailFlag(field string) handler {
	return func(c *ctx) (J, error) {
		var req J
		if err := c.body(&req); err != nil {
			return nil, err
		}
		v, ok := req[field].(float64)
		if !ok || (v != 0 && v != 1) {
			return nil, errBadInput
		}
		cur, err := s.loadSettings(c.userID)
		if err != nil {
			return nil, err
		}
		email, _ := cur["Email"].(map[string]any)
		if email == nil {
			email = J{}
		}
		email[field] = int(v)
		return s.saveSetting(c.userID, "Email", email)
	}
}

// resetOptIn describes "Allow recovery by email" or "by phone".
type resetOptIn struct {
	setting, key, channel string
	enabled               func(*Server) bool
	off                   string
	// verified, when set, needs the setting verified before it is turned on.
	verified string
}

var (
	emailOptIn = resetOptIn{setting: "Email", key: emailResetOptInKey, channel: resetChannelEmail,
		enabled: (*Server).emailResetEnabled, off: "This server cannot reset a password by email. Use your recovery phrase instead."}
	phoneOptIn = resetOptIn{setting: "Phone", key: phoneResetOptInKey, channel: resetChannelSMS,
		enabled: (*Server).smsResetEnabled, off: "This server cannot reset a password by text message. Use your recovery phrase instead.",
		verified: "Verify your recovery phone first"}
)

// updateResetOptIn is "Allow recovery by email" (account_reset_email.go) or
// "by phone" (account_reset_sms.go). Turning it on makes the recovery
// mailbox or phone a way into the account, so it needs the password and
// second factor; turning it off needs nothing.
func (s *Server) updateResetOptIn(o resetOptIn) handler {
	return func(c *ctx) (J, error) {
		var req struct {
			srpProof
			Reset *int
		}
		if err := c.body(&req); err != nil {
			return nil, err
		}
		if req.Reset == nil || (*req.Reset != 0 && *req.Reset != 1) {
			return nil, errBadInput
		}
		cur, err := s.loadSettings(c.userID)
		if err != nil {
			return nil, err
		}
		m, _ := cur[o.setting].(map[string]any)
		if m == nil {
			m = J{}
		}
		proof := ""
		if *req.Reset == 1 {
			if !o.enabled(s) {
				return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, o.off)
			}
			if why, err := s.resetBlockedReason(c.db(), c.userID); err != nil {
				return nil, err
			} else if why != "" {
				return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, why)
			}
			if status, _ := m["Status"].(float64); o.verified != "" && status != 1 {
				return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, o.verified)
			}
			if proof, err = s.requirePassword(c, req.srpProof); err != nil {
				return nil, err
			}
		}
		m["Reset"] = *req.Reset
		delete(m, "VDResetAvailable")
		// Turning it off, or on again, voids any code sent before.
		if _, err := c.db().Exec(`DELETE FROM password_reset_codes WHERE user_id=? AND channel=?`, c.userID, o.channel); err != nil {
			return nil, err
		}
		if _, err := s.saveSetting(c.userID, o.key, *req.Reset == 1); err != nil {
			return nil, err
		}
		res, err := s.saveSetting(c.userID, o.setting, m)
		if res != nil && proof != "" {
			res["ServerProof"] = proof
		}
		return res, err
	}
}

// updateUsername gives an account that signed up with an external email
// address a username. Accounts that already have one cannot change it.
func (s *Server) updateUsername(c *ctx) (J, error) {
	var req struct{ Username string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !usernameRE.MatchString(req.Username) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid username")
	}
	var name string
	if err := c.db().QueryRow(`SELECT name FROM users WHERE id=?`, c.userID).Scan(&name); err != nil {
		return nil, err
	}
	if !strings.Contains(name, "@") {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "The username cannot be changed")
	}
	if taken, err := s.nameTaken(req.Username); err != nil {
		return nil, err
	} else if taken {
		return nil, errf(http.StatusConflict, codeUsernameTaken, "Username already used")
	}
	if _, err := c.db().Exec(`UPDATE users SET name=? WHERE id=?`, req.Username, c.userID); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, errf(http.StatusConflict, codeUsernameTaken, "Username already used")
		}
		return nil, err
	}
	st, err := s.loadSettings(c.userID)
	return J{"UserSettings": st}, err
}

// Keys and addresses beyond the ones in core.go.
func (s *Server) accountKeyRoutes() {
	s.handle("GET /core/v4/keys", true, s.getPublicKeysLegacy)
	s.handle("POST /core/v4/keys/address", true, s.createAddressKey)
	s.handle("GET /core/v4/addresses/{id}", true, func(c *ctx) (J, error) {
		return s.addressByID(c, c.r.PathValue("id"))
	})
	s.handle("PUT /core/v4/addresses/order", true, s.orderAddresses)
}

// getPublicKeysLegacy is the older form of /core/v4/keys/all.
func (s *Server) getPublicKeysLegacy(c *ctx) (J, error) {
	all, err := s.getPublicKeys(c)
	if err != nil {
		return nil, err
	}
	return J{"RecipientType": 1, "MIMEType": "text/html", "Keys": all["Address"].(J)["Keys"], "SignedKeyList": all["Address"].(J)["SignedKeyList"]}, nil
}

// createAddressKey adds a key to one of the user's addresses. The first key
// of an address needs no password: clients send it right after creating the
// address or when they find an address without keys. Any further key needs
// the password scope or an inline proof, so that a stolen session cannot put
// a key of its own in front of an address that people already encrypt to
// (security review, finding 8). The web client asks for the password and
// retries when it gets 9101.
func (s *Server) createAddressKey(c *ctx) (J, error) {
	var body struct {
		addressKeyInput
		srpProof
	}
	if err := c.body(&body); err != nil {
		return nil, err
	}
	req := body.addressKeyInput
	var existing int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.address_id=? AND a.user_id=?`, req.AddressID, c.userID).Scan(&existing); err != nil {
		return nil, err
	}
	if existing > 0 {
		if err := s.passwordOrPQUpgrade(c, body.srpProof, req.PrivateKey, req.AddressID); err != nil {
			return nil, err
		}
	}
	var id string
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var err error
		if id, err = s.insertAddressKey(tx, c.userID, req); err != nil {
			return err
		}
		return s.recordSKL(tx, req.AddressID, req.SignedKeyList)
	})
	if err != nil {
		return nil, err
	}
	addr, err := s.addressByID(c, req.AddressID)
	if err != nil {
		return nil, err
	}
	for _, k := range addr["Address"].(J)["Keys"].([]J) {
		if k["ID"] == id {
			return J{"Key": k}, nil
		}
	}
	return nil, errNotFound
}

func (s *Server) orderAddresses(c *ctx) (J, error) {
	var req struct{ AddressIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM addresses WHERE user_id=?`, c.userID).Scan(&n); err != nil {
			return err
		}
		if n != len(req.AddressIDs) {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Every address must be listed once")
		}
		for i, id := range req.AddressIDs {
			res, err := tx.Exec(`UPDATE addresses SET ord=? WHERE id=? AND user_id=? AND ord<>-1`, -1-i, id, c.userID)
			if err != nil {
				return err
			}
			if m, _ := res.RowsAffected(); m == 0 {
				return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Every address must be listed once")
			}
		}
		_, err := tx.Exec(`UPDATE addresses SET ord=-ord WHERE user_id=?`, c.userID)
		return err
	})
	return J{}, err
}

// Feature flags, and routes that apps call but that have nothing behind them
// on this server.
func (s *Server) accountMiscRoutes() {
	s.handle("GET /core/v4/features", true, func(c *ctx) (J, error) {
		return J{"Features": []any{}, "Total": 0}, nil
	})
	s.handle("GET /core/v4/features/{code}", true, func(c *ctx) (J, error) {
		return J{"Feature": featureJSON(c.r.PathValue("code"))}, nil
	})
	s.handle("PUT /core/v4/features/{code}/value", true, func(c *ctx) (J, error) {
		return J{"Feature": featureJSON(c.r.PathValue("code"))}, nil
	})
	// Unleash-style frontend toggles: every toggle is off except the ones in
	// frontendToggles. (With SyncOwnerRoleClientKillSwitch off, the Account app
	// keeps the Owner role of permissions/v1 in step with member roles, as
	// org_roles.go serves.)
	s.handle("GET /feature/v2/frontend", false, func(c *ctx) (J, error) {
		toggles := make([]J, 0, len(frontendToggles)+2)
		for _, name := range append(append([]string{}, frontendToggles...), s.ktToggles()...) {
			toggles = append(toggles, J{"name": name, "enabled": true, "impressionData": false,
				"variant": J{"name": "disabled", "enabled": false}})
		}
		return J{"toggles": toggles}, nil
	})
	s.handle("GET /core/v4/pushes/active", true, func(c *ctx) (J, error) {
		return J{"Pushes": []any{}}, nil
	})
	// Bug reports and metrics are accepted and dropped: nothing leaves the server.
	for _, p := range []string{"POST /core/v4/reports/bug", "POST /reports/bug", "POST /data/v1/metrics", "POST /data/v1/stats/multiple", "POST /data/v1/telemetry"} {
		s.handle(p, false, func(c *ctx) (J, error) { return J{}, nil })
	}
}

// frontendToggles are the Unleash toggles the server turns on.
//
// CryptoPostQuantumOptIn shows the post-quantum keys opt-in in the Account
// app's Encryption and keys settings (keys_pqc.go).
//
// DocsSheetsDisabled is Proton's kill switch for Sheets: with it on, Drive
// offers no "New spreadsheet" and does not open spreadsheets in Docs, and Docs
// does not create them. Proton Sheets cannot run on this server: its editor is
// only in @proton-docs/sheets-editor, a package on Proton's private registry,
// and the in-tree editor it replaced (WebClients before cdbdcb49) needs
// Proton's private fork of the commercial @rowsncolumns spreadsheet packages.
// The web build stubs that package (e2e/scripts/stub-docs-deps.mjs), so a
// sheet would fail to open. See docs/inventory/docs.md.
//
// DriveWebRecentlyAccessed has the Drive web app report the files a person
// opens (POST /drive/recently-accessed-items), which the Recent view of the
// Files page lists (GET /drive/v2/recent, favorites.go).
//
// CalendarBookingsDisabled is Proton's kill switch for Calendar booking
// pages, which this server does not offer (calendar_core.go): with it on,
// Calendar and Mail offer no booking pages and do not ask for them.
//
// AccountSettingsUserDisableFE shows "Disable user" and "Enable user" in the
// actions of a member on the Account app's Users page (PUT
// core/v4/members/{id}/disable and /enable, org_members.go), together with
// web/scripts/member-disable.mjs. Without it an administrator could only
// remove someone who leaves, not suspend them first.
var frontendToggles = []string{"DocsSheetsDisabled", "DriveWebRecentlyAccessed", "CryptoPostQuantumOptIn", "CalendarBookingsDisabled",
	"AccountSettingsUserDisableFE"}

func featureJSON(code string) J {
	return J{"Code": code, "Type": "boolean", "Global": false, "DefaultValue": false, "Value": false,
		"Minimum": nil, "Maximum": nil, "Writable": false, "ExpirationTime": nil, "UpdateTime": store.Now()}
}
