package mail

import (
	"bufio"
	"context"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// fakeSMTP accepts one message and returns what it received.
func fakeSMTP(t *testing.T) (port int, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		say := func(s string) { conn.Write([]byte(s + "\r\n")) }
		say("220 fake ESMTP")
		var log strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "AUTH PLAIN"):
				log.WriteString("AUTH\n")
				say("235 ok")
			case strings.HasPrefix(cmd, "MAIL FROM"), strings.HasPrefix(cmd, "RCPT TO"):
				log.WriteString(strings.TrimSpace(line) + "\n")
				say("250 ok")
			case cmd == "DATA":
				say("354 go")
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if l == ".\r\n" {
						break
					}
					log.WriteString(l)
				}
				say("250 queued")
			case cmd == "QUIT":
				say("221 bye")
				ch <- log.String()
				return
			default:
				say("502 no")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ch
}

func TestSend(t *testing.T) {
	port, got := fakeSMTP(t)
	m := &SMTP{Host: "127.0.0.1", Port: port, Username: "u", Password: "p", From: "Vault <noreply@example.test>", Security: None}
	if err := m.Send(context.Background(), "bob@example.test", "Shared with you: ünïcode", "Hello\n.\nBye"); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		for _, want := range []string{"AUTH", "MAIL FROM:<noreply@example.test>", "RCPT TO:<bob@example.test>",
			"From: \"Vault\" <noreply@example.test>", "Subject: =?utf-8?q?", "Hello\r\n..\r\nBye"} {
			if !strings.Contains(s, want) {
				t.Errorf("missing %q in:\n%s", want, s)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
}

func TestComposeRefusesHeaderInjection(t *testing.T) {
	from, _ := mail.ParseAddress("a@example.test")
	to, _ := mail.ParseAddress("b@example.test")
	if _, err := compose(from, to, nil, "hi\r\nBcc: x@example.test", "body", Options{}, time.Now()); err == nil {
		t.Fatal("line break in subject accepted")
	}
}

func TestCheck(t *testing.T) {
	for _, m := range []SMTP{
		{Port: 587, From: "a@example.test", Security: StartTLS},
		{Host: "h", Port: 0, From: "a@example.test", Security: StartTLS},
		{Host: "h", Port: 587, From: "not an address", Security: StartTLS},
		{Host: "h", Port: 587, From: "a@example.test", Security: "ssl"},
	} {
		if m.Check() == nil {
			t.Errorf("%+v accepted", m)
		}
	}
	if DefaultSecurity(465) != TLS || DefaultSecurity(587) != StartTLS {
		t.Fatal("default security")
	}
}
