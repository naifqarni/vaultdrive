package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// A user's own security log (Account app, "Security and privacy", "Session
// and security logs"), read from the audit log (audit.go): the sign-ins,
// sign-outs and security changes the user made themselves. It is shown only
// while the user has it turned on (the LogAuth setting: 1 basic, 2 with the
// IP address), and "Wipe" hides what came before, without touching the audit
// log the operator keeps.
//
// The Security and privacy page also asks for dark web breach reports, a
// Proton service this server does not run: it gets an empty, not-eligible
// answer instead of an "Unknown endpoint" error.

const (
	logAuthOff      = 0
	logAuthAdvanced = 2
	// The key in the user's saved settings (never sent to clients) that
	// holds the last audit event of the user's log when they wiped it.
	authLogsClearedKey = "_AuthLogsClearedAfter"
)

// Proton's AUTH_LOG_EVENTS for the audit actions a user's own log shows.
var authLogEvents = map[string]int{
	"auth.login_failed":               0,
	"auth.login":                      1,
	"auth.logout":                     2,
	"auth.second_factor_failed":       3,
	"auth.second_factor":              1,
	"account.password_change":         20,
	"account.keys_change":             20,
	"account.recovery_phrase_set":     23,
	"account.recovery_reset":          24,
	"account.2fa_totp_enable":         32,
	"account.2fa_totp_disable":        33,
	"account.2fa_disable":             33,
	"account.2fa_key_add":             34,
	"account.2fa_key_remove":          35,
	"account.recovery_phrase_disable": 36,
	"session.revoke_others":           70,
	"session.revoke":                  71,
}

// What the Account app shows for each event: it prints the log's
// Description as it comes, so the server writes it (in English, as Proton's
// own API does for clients that send no locale).
var authLogDescriptions = map[int]string{
	0:  "Sign in failure (wrong password)",
	1:  "Sign in success",
	2:  "Sign out",
	3:  "Sign in failure (second factor failed)",
	4:  "Sign in success (awaiting second factor)",
	20: "Account password change",
	23: "Recovery phrase change",
	24: "Password reset with recovery phrase",
	32: "Second factor enabled (authenticator app)",
	33: "Second factor disabled (authenticator app)",
	34: "Second factor enabled (security key)",
	35: "Second factor disabled (security key)",
	36: "Recovery phrase disabled",
	70: "All other sessions revoked",
	71: "Session revoked",
}

const (
	authLogLoginAwait2FA = 4
	authLogStatusOK      = "success"
	authLogStatusFailure = "failure"
)

func (s *Server) accountLogRoutes() {
	s.handle("GET /core/v4/logs/auth", true, s.listAuthLogs)
	s.handle("DELETE /core/v4/logs/auth", true, s.clearAuthLogs)
	s.handle("GET /account/v4/breaches", true, func(c *ctx) (J, error) {
		return J{"Breaches": []any{}, "Samples": []any{}, "IsEligible": false, "Count": 0}, nil
	})
	s.handle("GET /account/v4/breaches/unread/count", true, func(c *ctx) (J, error) {
		return J{"Count": 0}, nil
	})
}

func (s *Server) listAuthLogs(c *ctx) (J, error) {
	settings, err := s.loadSettings(c.userID)
	if err != nil {
		return nil, err
	}
	level, _ := settings["LogAuth"].(float64)
	if int(level) == logAuthOff {
		return J{"Logs": []any{}, "Total": 0}, nil
	}
	since, err := s.savedNumber(c.userID, authLogsClearedKey)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > 150 {
		size = 150
	}
	page = max(page, 0)

	actions := make([]string, 0, len(authLogEvents))
	for a := range authLogEvents {
		actions = append(actions, a)
	}
	total, entries, err := store.AuthLogs(c.Context(), c.db(), c.userID, since, actions, size, page*size)
	if err != nil {
		return nil, err
	}
	logs := []J{}
	for _, e := range entries {
		t, action, ip, twoFactor := e.Time, e.Action, e.IP, e.TwoFactor
		event := authLogEvents[action]
		if action == "auth.login" && twoFactor {
			event = authLogLoginAwait2FA
		}
		status := authLogStatusOK
		if action == "auth.login_failed" || action == "auth.second_factor_failed" {
			status = authLogStatusFailure
		}
		var shownIP any
		if int(level) == logAuthAdvanced && ip != "" {
			shownIP = ip
		}
		logs = append(logs, J{
			"Time": t, "Event": event, "Status": status, "IP": shownIP, "Device": "", "AppVersion": nil,
			"Description": authLogDescriptions[event], "InternetProvider": nil, "Location": nil, "Protection": nil, "ProtectionDesc": nil,
		})
	}
	return J{"Logs": logs, "Total": total}, nil
}

func (s *Server) clearAuthLogs(c *ctx) (J, error) {
	last, err := store.LastAuditEventOf(c.Context(), c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.saveSetting(c.userID, authLogsClearedKey, last); err != nil {
		return nil, err
	}
	return J{}, nil
}

// auditFailure records a failed sign-in step of a known user, which the
// route table in audit.go cannot (it records successes only).
func (s *Server) auditFailure(c *ctx, userID, action string) {
	ctx := context.WithoutCancel(c.Context())
	tenant, err := store.TenantOf(ctx, c.db(), userID)
	if err != nil {
		return
	}
	s.appendAudit(ctx, auditRecord{tenant: tenant, user: userID, session: c.uid, action: action, ip: s.clientIP(c.r)})
}

// savedNumber reads one numeric value of the user's saved settings, 0 when
// there is none.
func (s *Server) savedNumber(userID, key string) (int64, error) {
	raw, err := store.UserSettingsData(context.TODO(), s.st.DB, userID)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	saved := J{}
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return 0, err
	}
	v, _ := saved[key].(float64)
	return int64(v), nil
}
