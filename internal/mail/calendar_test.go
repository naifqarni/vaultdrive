package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

const testICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nMETH\r\n OD:Request\r\nBEGIN:VEVENT\r\nUID:1\r\nSUMMARY:Lunch\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestICSMethod(t *testing.T) {
	for ics, want := range map[string]string{
		testICS: "REQUEST",
		"BEGIN:VCALENDAR\nMETHOD:CANCEL\nEND:VCALENDAR\n":                "CANCEL",
		"BEGIN:VCALENDAR\r\nmethod: reply\r\nEND:VCALENDAR\r\n":          "REPLY",
		"BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n":                           "",
		"BEGIN:VCALENDAR\r\nMETHOD:REQUEST; x=y\r\nEND:VCALENDAR\r\n":    "",
		"BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBcc: x@y\r\nEND:VCALENDAR": "REQUEST",
	} {
		if got := ICSMethod([]byte(ics)); got != want {
			t.Errorf("ICSMethod(%q) = %q, want %q", ics, got, want)
		}
	}
}

func TestComposeInvitation(t *testing.T) {
	from := &mail.Address{Name: "Alice", Address: "alice@example.test"}
	to := []*mail.Address{{Name: "Bob", Address: "bob@elsewhere.test"}, {Address: "carol@elsewhere.test"}}
	msg, err := ComposeInvitation(Invitation{Envelope: Envelope{From: from, To: to, Subject: "Invitation: Lunch"},
		Text: "Join us.\nüñí", ICS: []byte(testICS)}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("From") != `"Alice" <alice@example.test>` || !strings.Contains(m.Header.Get("To"), "carol@elsewhere.test") ||
		m.Header.Get("Subject") != "Invitation: Lunch" || m.Header.Get("Bcc") != "" {
		t.Fatalf("headers: %v", m.Header)
	}
	parts := map[string]string{}
	var walk func(ct string, r io.Reader)
	walk = func(ct string, r io.Reader) {
		mt, params, err := mime.ParseMediaType(ct)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(mt, "multipart/") {
			b, _ := io.ReadAll(r)
			parts[ct] = string(b)
			return
		}
		mr := multipart.NewReader(r, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			walk(p.Header.Get("Content-Type"), p) // multipart decodes quoted-printable
			if p.Header.Get("Content-Transfer-Encoding") == "base64" {
				ct := p.Header.Get("Content-Type")
				parts[ct] = decodeB64(t, parts[ct])
			}
		}
	}
	walk(m.Header.Get("Content-Type"), m.Body)
	if parts["text/calendar; method=REQUEST; charset=UTF-8"] != testICS {
		t.Fatalf("calendar part: %q", parts)
	}
	if parts[`application/ics; method=REQUEST; name="invite.ics"`] != testICS {
		t.Fatalf("attachment: %q", parts)
	}
	if parts["text/plain; charset=UTF-8"] != "Join us.\r\nüñí" {
		t.Fatalf("text: %q", parts["text/plain; charset=UTF-8"])
	}
}

func decodeB64(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	dec := io.Reader(strings.NewReader(strings.ReplaceAll(s, "\r\n", "")))
	if _, err := io.Copy(&b, base64.NewDecoder(base64.StdEncoding, dec)); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A client's MIME entity keeps only its Content-* headers.
func TestComposeMIMEKeepsOnlyContentHeaders(t *testing.T) {
	from := &mail.Address{Address: "alice@example.test"}
	entity := "Content-Type: text/plain\r\nBcc: evil@example.test\r\nFrom: ceo@example.test\r\n\r\nhello\r\n"
	msg, err := ComposeMIME(Envelope{From: from, To: []*mail.Address{{Address: "bob@elsewhere.test"}}, Subject: "s"}, []byte(entity), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Bcc") != "" || m.Header.Get("From") != "<alice@example.test>" || len(m.Header["From"]) != 1 {
		t.Fatalf("headers: %v", m.Header)
	}
	for _, env := range []Envelope{
		{From: from, Subject: "a\r\nBcc: x@example.test"},
		{From: &mail.Address{Name: "A\r\nBcc: x@example.test", Address: "alice@example.test"}},
		{From: from, To: []*mail.Address{{Address: "bob@elsewhere.test\r\nBcc: x@example.test"}}},
	} {
		if _, err := ComposeMIME(env, []byte(entity), time.Now()); err == nil {
			t.Errorf("header injection accepted: %+v", env)
		}
	}
}

func TestPGPMIME(t *testing.T) {
	armored := "-----BEGIN PGP MESSAGE-----\n\nwcBMA...\n-----END PGP MESSAGE-----\n"
	msg, err := ComposeMIME(Envelope{From: &mail.Address{Address: "alice@example.test"}, Subject: "s"}, PGPMIME(armored), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		t.Fatal(err)
	}
	mt, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if mt != "multipart/encrypted" || params["protocol"] != "application/pgp-encrypted" {
		t.Fatalf("content type %q", m.Header.Get("Content-Type"))
	}
	mr := multipart.NewReader(m.Body, params["boundary"])
	p1, _ := mr.NextPart()
	b1, _ := io.ReadAll(p1)
	p2, _ := mr.NextPart()
	b2, _ := io.ReadAll(p2)
	if strings.TrimSpace(string(b1)) != "Version: 1" || !strings.Contains(string(b2), "BEGIN PGP MESSAGE") {
		t.Fatalf("parts: %q %q", b1, b2)
	}
}

// SendRaw hands the message over as it is, from the configured sender.
func TestSendRaw(t *testing.T) {
	port, got := fakeSMTP(t)
	m := &SMTP{Host: "127.0.0.1", Port: port, From: "Vault <noreply@example.test>", Security: None}
	msg := "From: <alice@example.test>\r\nSubject: s\r\n\r\nbody\r\n"
	if err := m.SendRaw(context.Background(), "bob@elsewhere.test", []byte(msg)); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		for _, want := range []string{"MAIL FROM:<noreply@example.test>", "RCPT TO:<bob@elsewhere.test>", "From: <alice@example.test>"} {
			if !strings.Contains(s, want) {
				t.Errorf("missing %q in:\n%s", want, s)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
}
