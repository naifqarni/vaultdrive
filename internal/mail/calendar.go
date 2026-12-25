package mail

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Calendar mail: the invitations, replies and cancellations (iTIP, RFC 5546
// and its email binding iMIP, RFC 6047) that Proton Calendar sends through
// POST /mail/v4/messages/send/direct (internal/server/mail_send.go). Unlike
// the server's own notices these are written by a user and sent from the
// user's address.

// Envelope is the header part of a message a user sends: who it is from and
// to, and its subject. Bcc recipients are never named in it.
type Envelope struct {
	From *mail.Address
	// ReplyTo, when set, is where replies go: the user, when From is the
	// server's own address because the user's domain does not let the
	// server's relay send for it (DMARC).
	ReplyTo *mail.Address
	To      []*mail.Address
	Cc      []*mail.Address
	Subject string
}

// Invitation is a calendar message: a plain-text note and one iCalendar
// object.
type Invitation struct {
	Envelope
	Text     string
	ICS      []byte
	Filename string // the attachment's name; invite.ics when empty
}

var reMethod = regexp.MustCompile(`^[A-Z][A-Z-]{0,31}$`)

// ICSMethod returns the iTIP method of an iCalendar object (its METHOD
// property: REQUEST, REPLY, CANCEL...), or "" when it has none or the value
// is not a plain token.
func ICSMethod(ics []byte) string {
	// Unfold (RFC 5545, 3.1) before looking at lines.
	text := strings.ReplaceAll(string(ics), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n ", "")
	text = strings.ReplaceAll(text, "\n\t", "")
	for _, line := range strings.Split(text, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "METHOD") {
			continue
		}
		v := strings.ToUpper(strings.TrimSpace(value))
		if reMethod.MatchString(v) {
			return v
		}
		return ""
	}
	return ""
}

// ComposeInvitation builds an iMIP message:
//
//	multipart/mixed
//	  multipart/alternative
//	    text/plain; charset=UTF-8
//	    text/calendar; method=METHOD; charset=UTF-8
//	  application/ics attachment (the same object, as a file)
//
// so that mail programs that understand invitations show them as such, and
// the others still offer the file.
func ComposeInvitation(inv Invitation, now time.Time) ([]byte, error) {
	method := ICSMethod(inv.ICS)
	filename := inv.Filename
	if !plainFilename(filename) {
		filename = "invite.ics"
	}
	mixed, alt := boundary(), boundary()
	var b bytes.Buffer
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mixed)
	fmt.Fprintf(&b, "--%s\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n", mixed, alt)

	fmt.Fprintf(&b, "--%s\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", alt)
	qp := quotedprintable.NewWriter(&b)
	text := strings.ReplaceAll(inv.Text, "\r\n", "\n")
	if _, err := io.WriteString(qp, strings.ReplaceAll(text, "\n", "\r\n")); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	b.WriteString("\r\n")

	calType := "text/calendar; charset=UTF-8"
	if method != "" {
		calType = "text/calendar; method=" + method + "; charset=UTF-8"
	}
	fmt.Fprintf(&b, "--%s\r\nContent-Type: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n", alt, calType)
	writeBase64(&b, inv.ICS)
	fmt.Fprintf(&b, "--%s--\r\n\r\n", alt)

	attType := "application/ics"
	if method != "" {
		attType += "; method=" + method
	}
	fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; name=%q\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		mixed, attType, filename, filename)
	writeBase64(&b, inv.ICS)
	fmt.Fprintf(&b, "--%s--\r\n", mixed)
	return ComposeMIME(inv.Envelope, b.Bytes(), now)
}

// PGPMIME wraps an armored OpenPGP message as a multipart/encrypted entity
// (RFC 3156).
func PGPMIME(armored string) []byte {
	bd := boundary()
	var b bytes.Buffer
	fmt.Fprintf(&b, "Content-Type: multipart/encrypted; protocol=\"application/pgp-encrypted\"; boundary=%q\r\n\r\n", bd)
	fmt.Fprintf(&b, "--%s\r\nContent-Type: application/pgp-encrypted\r\nContent-Description: PGP/MIME version identification\r\n\r\nVersion: 1\r\n\r\n", bd)
	fmt.Fprintf(&b, "--%s\r\nContent-Type: application/octet-stream; name=\"encrypted.asc\"\r\nContent-Description: OpenPGP encrypted message\r\nContent-Disposition: inline; filename=\"encrypted.asc\"\r\n\r\n", bd)
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(armored, "\r\n", "\n"), "\n", "\r\n"))
	if !strings.HasSuffix(armored, "\n") {
		b.WriteString("\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", bd)
	return b.Bytes()
}

// ComposeMIME puts the envelope's headers on a MIME entity (its Content-*
// headers, a blank line and its body). Only the entity's Content-* headers
// are kept, so an entity from a client cannot set From, To, Bcc or any
// other header.
func ComposeMIME(env Envelope, entity []byte, now time.Time) ([]byte, error) {
	if env.From == nil {
		return nil, errors.New("mail: no sender")
	}
	if strings.ContainsAny(env.Subject, "\r\n") {
		return nil, errors.New("mail: line break in subject")
	}
	all := append(append([]*mail.Address{env.From}, env.To...), env.Cc...)
	if env.ReplyTo != nil {
		all = append(all, env.ReplyTo)
	}
	for _, a := range all {
		if a == nil || strings.ContainsAny(a.Name+a.Address, "\r\n") {
			return nil, errors.New("mail: line break in an address")
		}
		if _, err := mail.ParseAddress(a.Address); err != nil {
			return nil, fmt.Errorf("mail: bad address %q", a.Address)
		}
	}
	r := bufio.NewReader(bytes.NewReader(entity))
	h, err := textproto.NewReader(r).ReadMIMEHeader()
	if err != nil {
		return nil, fmt.Errorf("mail: bad MIME entity: %w", err)
	}
	if h.Get("Content-Type") == "" {
		return nil, errors.New("mail: MIME entity without a content type")
	}
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domain := env.From.Address[strings.LastIndexByte(env.From.Address, '@')+1:]
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", env.From.String())
	if env.ReplyTo != nil {
		header("Reply-To", env.ReplyTo.String())
	}
	if len(env.To) > 0 {
		header("To", addressList(env.To))
	}
	if len(env.Cc) > 0 {
		header("Cc", addressList(env.Cc))
	}
	header("Subject", mime.QEncoding.Encode("utf-8", env.Subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	header("MIME-Version", "1.0")
	keys := make([]string, 0, len(h))
	for k := range h {
		if strings.HasPrefix(k, "Content-") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range h[k] {
			if strings.ContainsAny(v, "\r\n") {
				return nil, errors.New("mail: line break in a MIME header")
			}
			header(k, v)
		}
	}
	b.WriteString("\r\n")
	b.Write(body)
	return b.Bytes(), nil
}

// addressList formats addresses for a header, one per folded line, so a
// long list stays within the line length limit.
func addressList(as []*mail.Address) string {
	parts := make([]string, len(as))
	for i, a := range as {
		parts[i] = a.String()
	}
	return strings.Join(parts, ",\r\n ")
}

// plainFilename reports whether name can go in a quoted header parameter
// as it is: printable ASCII without quotes or backslashes.
func plainFilename(name string) bool {
	if name == "" || len(name) > 200 {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

func boundary() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "vd-" + hex.EncodeToString(b)
}

func writeBase64(b *bytes.Buffer, data []byte) {
	enc := base64.StdEncoding.EncodeToString(data)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
}
