package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Password check-ins (Proton's "password reminders"; docs/org-password-rules.md).
//
// Now and then the apps ask a member to type their password again, so that
// they don't forget it: with end-to-end encryption a forgotten password can
// mean files no one can open. It is a check, not a change. NIST SP 800-63B
// advises against making people change passwords on a schedule; it says
// nothing against checking that they still remember one.
//
// The apps show the prompt once UserSettings.NextPasswordReminderTime has
// passed, unless Flags.PasswordReminderOptOut is 1 (the member turned it
// off). A correct password (POST /auth/v4/reminder, an SRP proof) puts the
// next one further away each time; "Not now" (DELETE) asks again in a week.
// An organization can require check-ins (PasswordReminderEnforced): its
// members' opt-out is then ignored and can't be set.
//
// The schedule is kept with the user's settings under the server's own keys
// (those starting with "_", which the apps never see).
const (
	reminderNextKey = "_PasswordReminderNext"
	reminderStepKey = "_PasswordReminderStep"
	// PASSWORD_REMINDERS_VALUE in Proton's code.
	reminderEnabled  = 0
	reminderDisabled = 1
)

// reminderIntervals are the gaps between check-ins: the first after the
// account was made, then one more after each correct password, the last
// repeating. "You'll be asked less frequently over time."
var reminderIntervals = []time.Duration{
	14 * 24 * time.Hour, 30 * 24 * time.Hour, 60 * 24 * time.Hour, 90 * 24 * time.Hour, 180 * 24 * time.Hour,
}

const reminderSnooze = 7 * 24 * time.Hour

func reminderInterval(step int) time.Duration {
	if step < 0 {
		step = 0
	}
	if step >= len(reminderIntervals) {
		step = len(reminderIntervals) - 1
	}
	return reminderIntervals[step]
}

// orgRequiresCheckIns says whether userID's organization requires check-ins.
func orgRequiresCheckIns(q querier, userID string) (bool, error) {
	var raw string
	err := q.QueryRow(`SELECT o.settings FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // no organization
	}
	if err != nil {
		return false, err
	}
	stored := J{}
	json.Unmarshal([]byte(raw), &stored)
	on, _ := stored["PasswordReminderEnforced"].(bool)
	return on, nil
}

// addPasswordReminder fills in the check-in fields of a user's settings: out
// are the settings the apps get, saved what the account stored.
func (s *Server) addPasswordReminder(q querier, userID string, out, saved J) error {
	flags, _ := out["Flags"].(map[string]any)
	if flags == nil {
		flags = J{}
		out["Flags"] = flags
	}
	if _, ok := flags["PasswordReminderOptOut"]; !ok {
		flags["PasswordReminderOptOut"] = reminderEnabled
	}
	enforced, err := orgRequiresCheckIns(q, userID)
	if err != nil {
		return err
	}
	if enforced {
		flags["PasswordReminderOptOut"] = reminderEnabled
	}
	next, ok := saved[reminderNextKey].(float64)
	if !ok {
		var created int64
		if err := q.QueryRow(`SELECT created FROM users WHERE id=?`, userID).Scan(&created); err != nil {
			return err
		}
		next = float64(created + int64(reminderInterval(0)/time.Second))
	}
	out["NextPasswordReminderTime"] = int64(next)
	return nil
}

// setPasswordReminder stores when to ask next, and how many check-ins
// passed.
func (s *Server) setPasswordReminder(userID string, next time.Time, step int) error {
	if _, err := s.saveSetting(userID, reminderNextKey, next.Unix()); err != nil {
		return err
	}
	_, err := s.saveSetting(userID, reminderStepKey, step)
	return err
}

func (s *Server) passwordReminderRoutes() {
	// A check-in: the member proved they know their password. Nothing else
	// changes; no scope is granted.
	s.handle("POST /auth/v4/reminder", true, func(c *ctx) (J, error) {
		var p srpProof
		if err := c.body(&p); err != nil {
			return nil, err
		}
		proof, err := s.verifyReauth(c, p)
		if err != nil {
			return nil, err
		}
		// Given or not, a second factor is checked when one is sent.
		if _, err := s.verifySecondFactor(c, c.userID, p.TwoFactorCode, p.FIDO2, false); err != nil {
			return nil, err
		}
		_, saved, err := storedSettings(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		step, _ := saved[reminderStepKey].(float64)
		next := int(step) + 1
		if err := s.setPasswordReminder(c.userID, time.Now().Add(reminderInterval(next)), next); err != nil {
			return nil, err
		}
		return J{"ServerProof": proof}, nil
	})
	// "Not now": ask again in a week.
	s.handle("DELETE /auth/v4/reminder", true, func(c *ctx) (J, error) {
		_, saved, err := storedSettings(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		step, _ := saved[reminderStepKey].(float64)
		return J{}, s.setPasswordReminder(c.userID, time.Now().Add(reminderSnooze), int(step))
	})
}

// checkReminderOptOut refuses turning check-ins off when the member's
// organization requires them.
func (s *Server) checkReminderOptOut(c *ctx, v any) error {
	f, ok := v.(float64)
	if !ok || (f != reminderEnabled && f != reminderDisabled) {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid value for PasswordReminderOptOut")
	}
	if f == reminderEnabled {
		return nil
	}
	enforced, err := orgRequiresCheckIns(c.db(), c.userID)
	if err != nil {
		return err
	}
	if enforced {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Your organization requires password check-ins")
	}
	return nil
}
