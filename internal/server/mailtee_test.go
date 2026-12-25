package server_test

import (
	"context"
	"net"
	"os"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/mail"
)

// With VAULTDRIVE_TEST_SMTP=host:port, every email a test's server sends
// also goes, through the real SMTP sender, to that server (a local catcher
// such as Mailpit), so each kind of email can be read the way a mail client
// shows it: go test ./internal/server/ -run 'Mail|Invitation|Email'.
func teeMailer(m mail.Sender) mail.Sender {
	addr := os.Getenv("VAULTDRIVE_TEST_SMTP")
	if addr == "" || m == nil {
		return m
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return m
	}
	p, _ := strconv.Atoi(port)
	return mailTee{inner: m, smtp: &mail.SMTP{Host: host, Port: p, From: "FSS <noreply@example.test>", Security: mail.None}}
}

type mailTee struct {
	inner mail.Sender
	smtp  *mail.SMTP
}

func (t mailTee) Send(ctx context.Context, to, subject, body string) error {
	_ = t.smtp.Send(ctx, to, subject, body)
	return t.inner.Send(ctx, to, subject, body)
}

func (t mailTee) SendRaw(ctx context.Context, to string, msg []byte) error {
	_ = t.smtp.SendRaw(ctx, to, msg)
	if rs, ok := t.inner.(mail.RawSender); ok {
		return rs.SendRaw(ctx, to, msg)
	}
	return nil
}

func (t mailTee) SendWith(ctx context.Context, to, subject, body string, o mail.Options) error {
	_ = t.smtp.SendWith(ctx, to, subject, body, o)
	if ws, ok := t.inner.(mail.OptionsSender); ok {
		return ws.SendWith(ctx, to, subject, body, o)
	}
	return t.inner.Send(ctx, to, subject, body)
}
