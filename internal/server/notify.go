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
	return "FSS"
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
	subject, body := shareInviteMail(s.mailLang(c.db(), invitee, c.userID), s.brand(), inviter, d.ItemName, d.Message, invitee,
		c.mailAppURL("drive", invitee)+"/shared-with-me")
	s.queueMail(mailShareInvite, invitee, subject, body)
}

// mailExternalInvitation asks someone without an account to create one.
func (s *Server) mailExternalInvitation(c *ctx, inviter, invitee string, d emailDetails) {
	if !s.mailable(c, invitee) {
		return
	}
	subject, body := externalInviteMail(s.mailLang(c.db(), invitee, c.userID), s.brand(), inviter, d.ItemName, d.Message, invitee,
		c.mailAppURL("account", invitee)+"/drive/signup?email="+url.QueryEscape(invitee))
	s.queueMail(mailExternalInvite, invitee, subject, body)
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
