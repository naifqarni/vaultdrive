package mail

import (
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, raw []byte) *mail.Message {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("not a message: %v\n%s", err, raw)
	}
	return m
}

func decodeQP(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(quotedprintable.NewReader(r))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An English notice is one quoted-printable text part: no line is over 76
// characters on the wire, whatever the text, and it decodes back.
func TestComposePlain(t *testing.T) {
	from, _ := mail.ParseAddress("Vault <noreply@example.test>")
	to, _ := mail.ParseAddress("bob@example.test")
	reply, _ := mail.ParseAddress("Help desk <help@example.test>")
	body := "Hello Bob,\n\nOpen https://drive.example.test/" + strings.Repeat("x", 200) + "\n\nnaïve café\n"
	raw, err := compose(from, to, reply, "Ünïcode subject", body, Options{ListUnsubscribe: "https://drive.example.test/activity"}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\r\n") {
		if len(line) > 78 {
			t.Errorf("line of %d characters: %q", len(line), line)
		}
	}
	m := parse(t, raw)
	for k, want := range map[string]string{
		"Reply-To":                  `"Help desk" <help@example.test>`,
		"List-Unsubscribe":          "<https://drive.example.test/activity>",
		"Content-Type":              "text/plain; charset=utf-8",
		"Content-Transfer-Encoding": "quoted-printable",
		"Auto-Submitted":            "auto-generated",
		"Content-Language":          "",
	} {
		if got := m.Header.Get(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	if !strings.HasSuffix(m.Header.Get("Message-ID"), "@example.test>") {
		t.Errorf("Message-ID %q", m.Header.Get("Message-ID"))
	}
	if got := decodeQP(t, m.Body); got != strings.ReplaceAll(body, "\n", "\r\n") {
		t.Errorf("body decodes to %q", got)
	}
}

// An Arabic notice has a right-to-left HTML part next to the text, with
// the links clickable and everything else escaped.
func TestComposeRightToLeft(t *testing.T) {
	from, _ := mail.ParseAddress("noreply@example.test")
	to, _ := mail.ParseAddress("bob@example.test")
	body := "شارك alice@example.test عنصرًا معك.\n\n> <b>رسالة</b> & تحية\n\nhttps://drive.example.test/shared-with-me\n"
	raw, err := compose(from, to, nil, "مشاركة", body, Options{}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	if m.Header.Get("Content-Language") != "ar" || m.Header.Get("Reply-To") != "" {
		t.Errorf("headers: %v", m.Header)
	}
	mt, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/alternative" {
		t.Fatalf("content type %q", m.Header.Get("Content-Type"))
	}
	r := multipart.NewReader(m.Body, params["boundary"])
	var parts []string
	for {
		p, err := r.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.Header.Get("Content-Transfer-Encoding") != "quoted-printable" {
			t.Errorf("part encoding %q", p.Header.Get("Content-Transfer-Encoding"))
		}
		parts = append(parts, p.Header.Get("Content-Type")+"\n"+decodeQP(t, p))
	}
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "text/plain") || !strings.HasPrefix(parts[1], "text/html") {
		t.Fatalf("parts: %q", parts)
	}
	if !strings.Contains(parts[0], "شارك alice@example.test") {
		t.Errorf("text part: %q", parts[0])
	}
	for _, want := range []string{`<html lang="ar" dir="rtl">`, `<p dir="auto">`,
		`<a href="https://drive.example.test/shared-with-me" dir="ltr">https://drive.example.test/shared-with-me</a>`,
		"&gt; &lt;b&gt;رسالة&lt;/b&gt; &amp; تحية"} {
		if !strings.Contains(parts[1], want) {
			t.Errorf("html part has no %q:\n%s", want, parts[1])
		}
	}
	if strings.Contains(parts[1], "<b>") {
		t.Errorf("html part not escaped:\n%s", parts[1])
	}
}

func TestComposeRefusesBadUnsubscribe(t *testing.T) {
	from, _ := mail.ParseAddress("a@example.test")
	to, _ := mail.ParseAddress("b@example.test")
	for _, u := range []string{"javascript:alert(1)", "https://x.test/>\r\nBcc: y@x.test", "mailto:a@b"} {
		if _, err := compose(from, to, nil, "s", "b", Options{ListUnsubscribe: u}, time.Now()); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}

// Names and notes from other people cannot reorder a notice with bidi
// controls, and an address inside one does not become a link in the HTML
// part: only the server's own links, each on a line of its own, do.
func TestComposeUntrustedText(t *testing.T) {
	from, _ := mail.ParseAddress("noreply@example.test")
	to, _ := mail.ParseAddress("bob@example.test")
	name := "mallory\u202Emoc.knab@\u202C \u2067x\u2069"
	body := "شارك " + name + " عنصرًا معك.\n\n> افتح https://evil.test/login\n\nhttps://drive.example.test/shared-with-me\n"
	raw, err := compose(from, to, nil, "شارك "+name, body, Options{}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil || subject != "شارك mallorymoc.knab@ x" {
		t.Errorf("subject %q, %v", subject, err)
	}
	_, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
	r := multipart.NewReader(m.Body, params["boundary"])
	for {
		p, err := r.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		text := decodeQP(t, p)
		if strings.ContainsAny(text, "\u202A\u202B\u202C\u202D\u202E\u2066\u2067\u2068\u2069") {
			t.Errorf("bidi control kept in %s: %q", p.Header.Get("Content-Type"), text)
		}
		if strings.HasPrefix(p.Header.Get("Content-Type"), "text/html") {
			if strings.Contains(text, `href="https://evil.test`) || !strings.Contains(text, `<a href="https://drive.example.test/shared-with-me" dir="ltr">`) {
				t.Errorf("links in html part:\n%s", text)
			}
		}
	}
}
