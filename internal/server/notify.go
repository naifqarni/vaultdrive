package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Invitation emails. With Config.Mailer set, the server tells people about
// shares: an invitation to someone with an account (rule 11.4) and an
// external invitation to someone without one (rule 11.5), on creation and on
// "send again". Mail goes through the outbox (mail_outbox.go): it is sent
// after the request is answered and tried again if the mail provider
// fails; a failure never fails the request, the invitation itself stands.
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
	return s.outsideAddress(addr, c.serverBaseURL())
}

// outsideAddress reports whether addr is an address mail can go to: not one
// on this server's own domain (Config.Domain, or else the host of base),
// whose addresses receive no mail. It is the one rule for every email the
// server sends.
func (s *Server) outsideAddress(addr, base string) bool {
	at := strings.LastIndexByte(addr, '@')
	if at < 0 {
		return false
	}
	own := strings.ToLower(s.cfg.Domain)
	if own == "" {
		own = strings.ToLower(hostOnly(base))
	}
	return own == "" || strings.ToLower(addr[at+1:]) != own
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
func (c *ctx) appURL(app string) string { return appURLFrom(c.baseURL(), app) }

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

// Invitation emails each account may set off, and each address may be sent,
// per limiter window. They carry the inviter's own message to any address,
// so without a limit the server's domain could be used to send spam.
const (
	inviteMailsPerUser      = 100
	inviteMailsPerRecipient = 10
)

// chargeInviteMail counts one invitation email from the caller to invitee,
// and refuses it when either has had its share.
func (s *Server) chargeInviteMail(c *ctx, invitee string) error {
	limits := []failLimit{{"invitemail-user:" + c.userID, inviteMailsPerUser}, {"invitemail-to:" + normEmail(invitee), inviteMailsPerRecipient}}
	if s.limited(limits) {
		return errf(422, codeTooManyAttempts, "Too many invitations sent. Please try again later")
	}
	s.failedAll(limits)
	return nil
}

// mailInvitation tells someone with an account that an item was shared with them.
func (s *Server) mailInvitation(c *ctx, inviter, invitee string, d emailDetails) {
	if !s.mailable(c, invitee) {
		return
	}
	brand := s.brand()
	s.queueMail(mailShareInvite, invitee, fmt.Sprintf("%s shared %s with you", inviter, itemPhrase(d.ItemName)), fmt.Sprintf(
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
	s.queueMail(mailExternalInvite, invitee, fmt.Sprintf("%s wants to share %s with you", inviter, itemPhrase(d.ItemName)), fmt.Sprintf(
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
