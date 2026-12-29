package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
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
	var list strings.Builder
	for _, n := range names {
		fmt.Fprintf(&list, "    %s\n", n)
	}
	subject, body := forgotUsernameMail(s.mailLang(s.st.DB, email, ""), s.brand(), len(names), list.String(), c.serverBaseURL())
	s.queueMail(mailForgotUsername, email, subject, body)
	return J{}, nil
}

// usernamesForEmail lists the sign-in names of the active accounts whose
// recovery email, or own sign-in address, is email.
func (s *Server) usernamesForEmail(c *ctx, email string) ([]string, error) {
	ids := map[string]bool{}
	// Recovery emails live in the settings document (account_settings.go).
	// The LIKE only narrows the rows; each one is checked exactly below.
	settings, err := store.SettingsContaining(c.Context(), s.st.DB, "%"+likeEscape(email)+"%")
	if err != nil {
		return nil, err
	}
	for _, r := range settings {
		var doc struct{ Email struct{ Value *string } }
		if json.Unmarshal([]byte(r.Data), &doc) == nil && doc.Email.Value != nil && normEmail(*doc.Email.Value) == email {
			ids[r.UserID] = true
		}
	}
	// Accounts that sign in with an outside address (or an organization's
	// work address) whose name is not that address.
	owners, err := store.AddressOwners(c.Context(), s.st.DB, email)
	if err != nil {
		return nil, err
	}
	for _, id := range owners {
		ids[id] = true
	}
	var names []string
	for id := range ids {
		u, err := store.GetResetStanding(c.Context(), s.st.DB, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if u.Suspended != 0 || u.SCIMSuspended != 0 {
			continue
		}
		names = append(names, u.Name)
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
