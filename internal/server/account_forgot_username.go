package server

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// "Forgot username?" on the sign-in page (POST core/v4/reset/username).
//
// The Account app's page asks for a recovery email address and the server
// mails the usernames of the accounts that use it, as their recovery email
// or as their own sign-in address. The answer is the same whether or not an
// account matched, so the page cannot be used to find out who has an account.
//
// Two cases get a plain error instead, because the page would otherwise say
// a message is on its way when none ever comes: a server with no mail set up,
// and the Phone tab (the server sends no text messages).
const (
	forgotUsernameSendsEmail = 3
	forgotUsernameSendsIP    = 10
	// forgotUsernameMaxAccounts is the most usernames one email lists.
	forgotUsernameMaxAccounts = 20
)

func (s *Server) registerForgotUsername() {
	s.handle("POST /core/v4/reset/username", false, s.forgotUsername)
}

func (s *Server) forgotUsername(c *ctx) (J, error) {
	var req struct{ Email, Phone string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Email) == "" {
		if strings.TrimSpace(req.Phone) != "" {
			return nil, errf(422, codeNotAllowed, "This server cannot send text messages. Use your recovery email address instead")
		}
		return nil, errf(422, codeInvalidValue, "Enter your recovery email address")
	}
	if s.cfg.Mailer == nil {
		return nil, errf(422, codeNotAllowed, "This server cannot send email. Ask your administrator for your username")
	}
	email := normEmail(req.Email)
	if !validEmail(email) {
		return nil, errf(422, codeInvalidValue, "Enter a valid email address")
	}
	keys := []failLimit{
		{"forgotuser:" + email, forgotUsernameSendsEmail},
		{"forgotuser-ip:" + s.clientIP(c.r), forgotUsernameSendsIP},
	}
	if s.limited(keys) {
		return nil, errf(422, codeTooManyAttempts, "Too many requests. Please try again later")
	}
	s.failedAll(keys)
	names, err := s.usernamesForEmail(c, email)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 || !s.mailable(c, email) {
		return J{}, nil
	}
	brand := s.brand()
	var list strings.Builder
	for _, n := range names {
		fmt.Fprintf(&list, "    %s\n", n)
	}
	subject := fmt.Sprintf("Your %s username", brand)
	intro := "The username of your " + brand + " account is:"
	if len(names) > 1 {
		subject = fmt.Sprintf("Your %s usernames", brand)
		intro = "These " + brand + " accounts use this email address:"
	}
	s.queueMail(mailForgotUsername, email, subject, fmt.Sprintf(
		"Someone asked for the username that goes with this email address on %s.\n\n%s\n\n%s\n"+
			"Sign in with it at %s.\n\nIf you did not ask for this, you can ignore this email.\n",
		brand, intro, list.String(), c.serverBaseURL()))
	return J{}, nil
}

// usernamesForEmail lists the sign-in names of the active accounts whose
// recovery email, or own sign-in address, is email.
func (s *Server) usernamesForEmail(c *ctx, email string) ([]string, error) {
	ids := map[string]bool{}
	// Recovery emails live in the settings document (account_settings.go).
	// The LIKE only narrows the rows; each one is checked exactly below.
	rows, err := s.st.DB.QueryContext(c.Context(), `SELECT user_id, data FROM user_settings WHERE LOWER(data) LIKE ? ESCAPE '\'`,
		"%"+likeEscape(email)+"%")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		var doc struct{ Email struct{ Value *string } }
		if json.Unmarshal([]byte(raw), &doc) == nil && doc.Email.Value != nil && normEmail(*doc.Email.Value) == email {
			ids[id] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Accounts that sign in with an outside address (or an organization's
	// work address) whose name is not that address.
	rows, err = s.st.DB.QueryContext(c.Context(), `SELECT user_id FROM addresses WHERE LOWER(email)=?`, email)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var names []string
	for id := range ids {
		var name string
		var suspended, scimSuspended int
		err := s.st.DB.QueryRowContext(c.Context(), `SELECT name, suspended, scim_suspended FROM users WHERE id=?`, id).
			Scan(&name, &suspended, &scimSuspended)
		if err != nil {
			if ignoreNoRows(err) == nil {
				continue
			}
			return nil, err
		}
		if suspended != 0 || scimSuspended != 0 {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > forgotUsernameMaxAccounts {
		names = names[:forgotUsernameMaxAccounts]
	}
	return names, nil
}

// likeEscape makes s match only itself inside a LIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
