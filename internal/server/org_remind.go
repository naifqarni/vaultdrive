package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Reminder emails an organization admin sends from the Account app: to the
// members who have not set up two-factor authentication, and to those with
// no way to recover their account (no recovery phrase and no recovery
// file). Losing the password then means losing the files, which is why the
// app lets an admin nudge them.
//
// The emails go through the outbox (mail_outbox.go). Each kind can be sent
// once an hour per organization, so the button cannot be used to flood the
// members. Without a mailer the routes are refused, as before.

// remindEvery is the least time between two reminders of one kind in one
// organization.
const remindEvery = time.Hour

const (
	mail2FAReminder      = "reminder_2fa"
	mailRecoveryReminder = "reminder_recovery"
)

// remindMembers answers both reminder routes. needs picks, among the
// organization's members, the user IDs to remind.
func (s *Server) remindMembers(kind, stampKey string, needs func(q querier, userID string) (bool, error), subject, text string) handler {
	return func(c *ctx) (J, error) {
		org, err := c.requireOrgAdminFor("account.security_policy.update")
		if err != nil {
			return nil, err
		}
		if s.cfg.Mailer == nil {
			return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "This server has no email set up, so it cannot send reminders")
		}
		now := s.now().Unix()
		// Claim the hour first, so two clicks send one round.
		err = s.st.TxContext(store.WithLocks(c.Context(), "org:"+org.id), func(tx *sql.Tx) error {
			var raw string
			if err := tx.QueryRow(`SELECT settings FROM organizations WHERE id=?`, org.id).Scan(&raw); err != nil {
				return err
			}
			stored := J{}
			json.Unmarshal([]byte(raw), &stored)
			if last, _ := stored[stampKey].(float64); int64(last)+int64(remindEvery/time.Second) > now {
				return errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "A reminder was sent less than an hour ago. Try again later")
			}
			stored[stampKey] = now
			out, _ := json.Marshal(stored)
			_, err := tx.Exec(`UPDATE organizations SET settings=? WHERE id=?`, string(out), org.id)
			return err
		})
		if err != nil {
			return nil, err
		}
		rows, err := c.db().QueryContext(c.Context(), `SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL AND state=?`, org.id, memberStateEnabled)
		if err != nil {
			return nil, err
		}
		var users []string
		for rows.Next() {
			var u string
			if err := rows.Scan(&u); err != nil {
				rows.Close()
				return nil, err
			}
			users = append(users, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		var orgName string
		c.db().QueryRowContext(c.Context(), `SELECT name FROM organizations WHERE id=?`, org.id).Scan(&orgName)
		if orgName == "" {
			orgName = "your organization"
		}
		sent := 0
		for _, u := range users {
			need, err := needs(c.db(), u)
			if err != nil {
				return nil, err
			}
			addr := primaryEmail(c.db(), u)
			if !need || !s.mailable(c, addr) {
				continue
			}
			s.queueMail(kind, addr, fmt.Sprintf(subject, s.brand()), fmt.Sprintf(text, orgName, appURLFrom(s.orgSiteURLOrServerFor(c, org.id), "account")))
			sent++
		}
		return J{"Sent": sent}, nil
	}
}

func (s *Server) needs2FA(_ querier, userID string) (bool, error) {
	enabled, err := s.twoFactorEnabled(userID)
	return enabled == 0, err
}

// needsRecovery reports whether a user has neither a recovery phrase that
// is set nor a recovery file.
func (s *Server) needsRecovery(q querier, userID string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT (SELECT COUNT(*) FROM mnemonics WHERE user_id=?1 AND status=3) + (SELECT COUNT(*) FROM recovery_secrets WHERE user_id=?1)`, userID).Scan(&n)
	return n == 0, err
}

func (s *Server) remindRoutes() {
	s.handle("POST /core/v4/organizations/2fa/remind", true, s.remindMembers(mail2FAReminder, "_Reminded2FA", s.needs2FA,
		"Set up two-factor authentication for your %s account",
		`An administrator of %s asks you to set up two-factor authentication.

With it, signing in needs a code from your phone or a security key as well as your password, so a stolen password alone does not open your account.

Set it up in your account settings, under "Account and password":

%s
`))
	s.handle("POST /core/v4/organizations/members/without-recovery/remind", true, s.remindMembers(mailRecoveryReminder, "_RemindedRecovery", s.needsRecovery,
		"Set up a way to recover your %s account",
		`An administrator of %s asks you to set up a way to recover your account.

Your files are encrypted on your own devices before they reach the server. If you forget your password and have no recovery phrase or recovery file, they may be lost for good, unless your organization manages your keys.

Set one up in your account settings, under "Recovery":

%s
`))
}
