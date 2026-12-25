package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"html"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Options are the optional parts of a notice.
type Options struct {
	// ListUnsubscribe is the https address of the page where the recipient
	// turns these emails off, for the List-Unsubscribe header (RFC 2369)
	// that mail apps show as an "unsubscribe" button. Only for emails a
	// user asked for, such as activity digests.
	ListUnsubscribe string
}

// OptionsSender is a Sender that can also send a notice with Options.
type OptionsSender interface {
	SendWith(ctx context.Context, to, subject, body string, o Options) error
}

// compose builds the RFC 5322 message of a notice. Header values are
// checked for line breaks, so a subject or name taken from a request cannot
// add headers.
//
// The body is quoted-printable, so lines of any length and any script pass
// relays that only take 7-bit mail. A body in a right-to-left script
// (Arabic) also gets an HTML part, which is the only way to tell every mail
// app to lay it out right to left: plain text has no direction of its own,
// and many apps show it left-aligned with the punctuation in the wrong
// place.
func compose(from, to, replyTo *mail.Address, subject, body string, o Options, now time.Time) ([]byte, error) {
	if strings.ContainsAny(subject, "\r\n") {
		return nil, errors.New("mail: line break in subject")
	}
	if strings.ContainsAny(o.ListUnsubscribe, "\r\n<>") || (o.ListUnsubscribe != "" && !strings.HasPrefix(o.ListUnsubscribe, "https://") && !strings.HasPrefix(o.ListUnsubscribe, "http://")) {
		return nil, errors.New("mail: bad List-Unsubscribe address")
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	subject = stripBidiControls(subject)
	body = stripBidiControls(strings.ReplaceAll(body, "\r\n", "\n"))
	rtl := rightToLeft(body)
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from.String())
	header("To", to.String())
	if replyTo != nil {
		header("Reply-To", replyTo.String())
	}
	header("Subject", mime.QEncoding.Encode("utf-8", subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+hex.EncodeToString(id)+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Auto-Submitted", "auto-generated")
	if o.ListUnsubscribe != "" {
		header("List-Unsubscribe", "<"+o.ListUnsubscribe+">")
	}
	if rtl {
		header("Content-Language", "ar")
		bnd := boundary()
		header("Content-Type", `multipart/alternative; boundary="`+bnd+`"`)
		b.WriteString("\r\n")
		b.WriteString("--" + bnd + "\r\n")
		writeQP(&b, "text/plain; charset=utf-8", body)
		b.WriteString("--" + bnd + "\r\n")
		writeQP(&b, "text/html; charset=utf-8", rtlHTML(body))
		b.WriteString("--" + bnd + "--\r\n")
		return b.Bytes(), nil
	}
	writeQP(&b, "text/plain; charset=utf-8", body)
	return b.Bytes(), nil
}

// writeQP writes the Content-Type and Content-Transfer-Encoding headers,
// a blank line and text as quoted-printable. Lines end in CRLF; SMTP ends
// the data at a line holding a single dot, and net/smtp's writer
// dot-stuffs, so a dot line needs nothing here.
func writeQP(b *bytes.Buffer, contentType, text string) {
	b.WriteString("Content-Type: " + contentType + "\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	w := quotedprintable.NewWriter(b)
	w.Write([]byte(text))
	w.Close()
	if !bytes.HasSuffix(b.Bytes(), []byte("\r\n")) {
		b.WriteString("\r\n")
	}
}

// rightToLeft reports whether the first letter of text is in a
// right-to-left script.
func rightToLeft(text string) bool {
	for _, r := range text {
		if unicode.IsLetter(r) {
			return unicode.In(r, unicode.Arabic, unicode.Hebrew, unicode.Syriac, unicode.Thaana, unicode.Nko)
		}
	}
	return false
}

// stripBidiControls takes out the explicit direction controls (embeddings,
// overrides and isolates, U+202A-U+202E and U+2066-U+2069, the "Trojan
// Source" characters). Notices hold names and notes that other people chose
// (display names, organization names, a sharer's message); with an override
// in one, an address such as "moc.knab@" could show as a trusted one, or the
// rest of a sentence could be reversed. The templates use none, and the
// marks U+200E and U+200F, which reorder nothing, are kept.
func stripBidiControls(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			return -1
		}
		return r
	}, s)
}

// linkLine is a line that is nothing but a link: the templates put every
// link of the server's own on a line of its own.
var linkLine = regexp.MustCompile(`^https?://[^\s<>"]+$`)

// rtlHTML is the HTML part of a right-to-left notice: the text itself, each
// paragraph laid out by its own first letter (dir="auto", so a line that is
// only a link or a code stays left to right) inside a right-to-left page,
// with the server's links made clickable. Only a line that is a link and
// nothing else becomes one: an address inside a sentence may come from a
// name or a note someone else wrote, and the server does not make that look
// like one of its own. It adds no images, styles from outside or tracking.
func rtlHTML(text string) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html lang="ar" dir="rtl"><head><meta charset="utf-8"></head>` + "\n")
	b.WriteString(`<body dir="rtl" style="direction:rtl;text-align:right;font-family:Tahoma,Arial,sans-serif;font-size:15px;line-height:1.7">` + "\n")
	for _, para := range strings.Split(strings.TrimSpace(text), "\n\n") {
		para = strings.Trim(para, "\n")
		if para == "" {
			continue
		}
		lines := strings.Split(para, "\n")
		for i, l := range lines {
			lines[i] = linkify(strings.TrimSpace(l))
		}
		b.WriteString(`<p dir="auto">` + strings.Join(lines, "<br>\n") + "</p>\n")
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

func linkify(line string) string {
	if !linkLine.MatchString(line) {
		return html.EscapeString(line)
	}
	u := html.EscapeString(line)
	return `<a href="` + u + `" dir="ltr">` + u + `</a>`
}
