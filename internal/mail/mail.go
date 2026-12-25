// Package mail sends email over SMTP.
//
// Most of the server's mail is notices: invitations to a share or an
// organization, sign-up verification codes, activity digests and operator
// alerts (the first four through the outbox, internal/server/mail_outbox.go).
// Their bodies never carry file contents or keys. The one exception is
// calendar mail (calendar.go): invitations, replies and cancellations a
// user sends to people outside the server, which carry the event as the
// user's client chose to reveal it to them.
package mail

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Sender sends one message.
type Sender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// RawSender sends a message that is already a complete RFC 5322 message
// (headers and MIME body), such as a calendar invitation built by
// ComposeCalendar. The envelope sender is the sender's own configured
// address; the message's From header is left as it is.
type RawSender interface {
	SendRaw(ctx context.Context, to string, msg []byte) error
}

// Security is how the SMTP connection is protected.
type Security string

const (
	// StartTLS connects in plain text and upgrades with STARTTLS (port 587).
	StartTLS Security = "starttls"
	// TLS connects over TLS from the start (port 465).
	TLS Security = "tls"
	// None sends in plain text; only for a relay on the same machine.
	None Security = "none"
)

// SMTP is a Sender that delivers through one SMTP server.
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	// From is the sender, as "Name <address>" or a bare address.
	From     string
	Security Security
	// Timeout bounds one delivery; zero means 30 seconds.
	Timeout time.Duration
}

// Check reports a configuration that cannot work.
func (m *SMTP) Check() error {
	if m.Host == "" {
		return errors.New("mail: no SMTP host")
	}
	if m.Port <= 0 || m.Port > 65535 {
		return fmt.Errorf("mail: bad SMTP port %d", m.Port)
	}
	if _, err := mail.ParseAddress(m.From); err != nil {
		return fmt.Errorf("mail: bad sender %q: %w", m.From, err)
	}
	switch m.Security {
	case StartTLS, TLS, None:
	default:
		return fmt.Errorf("mail: unknown security %q (starttls, tls or none)", m.Security)
	}
	return nil
}

// DefaultSecurity is TLS for port 465 and STARTTLS otherwise.
func DefaultSecurity(port int) Security {
	if port == 465 {
		return TLS
	}
	return StartTLS
}

// FromAddress is the configured sender's address, or nil when it does not
// parse.
func (m *SMTP) FromAddress() *mail.Address {
	a, err := mail.ParseAddress(m.From)
	if err != nil {
		return nil
	}
	return a
}

// Send delivers one plain-text message.
func (m *SMTP) Send(ctx context.Context, to, subject, body string) error {
	if err := m.Check(); err != nil {
		return err
	}
	from, _ := mail.ParseAddress(m.From)
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("mail: bad recipient %q: %w", to, err)
	}
	msg, err := compose(from, rcpt, subject, body, time.Now())
	if err != nil {
		return err
	}
	return m.deliver(ctx, from.Address, rcpt.Address, msg)
}

// SendRaw delivers a complete message to one recipient.
func (m *SMTP) SendRaw(ctx context.Context, to string, msg []byte) error {
	if err := m.Check(); err != nil {
		return err
	}
	from, _ := mail.ParseAddress(m.From)
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("mail: bad recipient %q: %w", to, err)
	}
	return m.deliver(ctx, from.Address, rcpt.Address, msg)
}

// deliver runs one SMTP transaction: envelope from, one recipient, msg.
func (m *SMTP) deliver(ctx context.Context, from, rcpt string, msg []byte) error {
	var err error
	timeout := m.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	tlsConfig := &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	if m.Security == TLS {
		conn, err = (&tls.Dialer{Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mail: connect %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("mail: %w", err)
	}
	defer c.Close()
	if m.Security == StartTLS {
		if err := c.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("mail: starttls: %w", err)
		}
	}
	if m.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return fmt.Errorf("mail: sign-in: %w", err)
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("mail: sender refused: %w", err)
	}
	if err := c.Rcpt(rcpt); err != nil {
		return fmt.Errorf("mail: recipient refused: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: message refused: %w", err)
	}
	return c.Quit()
}

// compose builds the RFC 5322 message. Header values are checked for line
// breaks, so a subject or name taken from a request cannot add headers.
func compose(from, to *mail.Address, subject, body string, now time.Time) ([]byte, error) {
	if strings.ContainsAny(subject, "\r\n") {
		return nil, errors.New("mail: line break in subject")
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	var b strings.Builder
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from.String())
	header("To", to.String())
	header("Subject", mime.QEncoding.Encode("utf-8", subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=utf-8")
	header("Content-Transfer-Encoding", "8bit")
	header("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	body = strings.ReplaceAll(body, "\r\n", "\n")
	for _, line := range strings.Split(body, "\n") {
		// SMTP ends the data at a line holding a single dot; net/smtp's
		// writer dot-stuffs, so only line endings are normalised here.
		b.WriteString(line + "\r\n")
	}
	return []byte(b.String()), nil
}
