package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Invitation emails. With Config.Mailer set, the server tells people about
// shares: an invitation to someone with an account (rule 11.4) and an
// external invitation to someone without one (rule 11.5), on creation and on
// "send again". Mail goes out after the request is answered; a failure is
// logged and never fails the request, the invitation itself stands.
//
// No mail goes to addresses on the server's own domain, which receive no
// mail. Item names appear only when the client sends one in EmailDetails, as
// Proton's clients do for this purpose; the server never sees them otherwise.

// emailDetails is what the clients send with an invitation for its email.
type emailDetails struct {
	Message  string
	ItemName string
}

func (s *Server) brand() string {
	if s.cfg.BrandName != "" {
		return s.cfg.BrandName
	}
	return "vaultdrive"
}

// mailable reports whether mail to addr can be delivered: a mailer is set
// and the address is not one of this server's own.
func (s *Server) mailable(c *ctx, addr string) bool {
	if s.cfg.Mailer == nil {
		return false
	}
	at := strings.LastIndexByte(addr, '@')
	if at < 0 {
		return false
	}
	domain := strings.ToLower(addr[at+1:])
	own := strings.ToLower(s.cfg.Domain)
	if own == "" {
		own = strings.ToLower(hostOnly(c.baseURL()))
	}
	return domain != own
}

func hostOnly(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// appURL is the address of a sibling web app: the server's public host with
// its first label replaced, the way the apps find each other
// (drive.example.com -> account.example.com). A host with fewer than three
// labels is kept as it is.
func (c *ctx) appURL(app string) string {
	base := c.baseURL()
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	labels := strings.Split(u.Hostname(), ".")
	if len(labels) >= 3 {
		labels[0] = app
		host := strings.Join(labels, ".")
		if p := u.Port(); p != "" {
			host += ":" + p
		}
		u.Host = host
	}
	u.Path = ""
	return strings.TrimRight(u.String(), "/")
}

// send delivers one message in the background.
func (s *Server) send(to, subject, body string) {
	m := s.cfg.Mailer
	go func() {
		if err := m.Send(context.Background(), to, subject, body); err != nil {
			s.log.Warn("invitation email not sent", "err", err)
		}
	}()
}

func quoteMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	return "\nTheir message:\n\n> " + strings.ReplaceAll(msg, "\n", "\n> ") + "\n"
}

func itemPhrase(name string) string {
	name = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(name))
	if name == "" {
		return "an item"
	}
	return fmt.Sprintf("%q", name)
}

// mailInvitation tells someone with an account that an item was shared with them.
func (s *Server) mailInvitation(c *ctx, inviter, invitee string, d emailDetails) {
	if !s.mailable(c, invitee) {
		return
	}
	brand := s.brand()
	s.send(invitee, fmt.Sprintf("%s shared %s with you", inviter, itemPhrase(d.ItemName)), fmt.Sprintf(
		`%s shared %s with you on %s.
%s
Open it here, signed in as %s:

%s/shared-with-me

You received this because someone shared an item with your %s account.
`, inviter, itemPhrase(d.ItemName), brand, quoteMessage(d.Message), invitee, c.appURL("drive"), brand))
}

// mailExternalInvitation asks someone without an account to create one.
func (s *Server) mailExternalInvitation(c *ctx, inviter, invitee string, d emailDetails) {
	if !s.mailable(c, invitee) {
		return
	}
	brand := s.brand()
	s.send(invitee, fmt.Sprintf("%s wants to share %s with you", inviter, itemPhrase(d.ItemName)), fmt.Sprintf(
		`%s wants to share %s with you on %s, an end-to-end encrypted drive.
%s
To open it, create an account with this email address (%s):

%s/drive/signup?email=%s

Once you have an account, %s's app gives you access the next time it is open.

If you did not expect this, you can ignore this email.
`, inviter, itemPhrase(d.ItemName), brand, quoteMessage(d.Message), invitee, c.appURL("account"), url.QueryEscape(invitee), inviter))
}

// invitationEmails loads the inviter and invitee of an invitation of shareID.
// table is "invitations" or "external_invitations".
func (s *Server) invitationEmails(q querier, table, id, shareID string) (inviter, invitee string, err error) {
	query := `SELECT inviter_email, invitee_email FROM invitations WHERE id=? AND share_id=?`
	if table == "external_invitations" {
		query = `SELECT inviter_email, invitee_email FROM external_invitations WHERE id=? AND share_id=?`
	}
	err = q.QueryRow(query, id, shareID).Scan(&inviter, &invitee)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return inviter, invitee, err
}
