package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	netmail "net/mail"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/mail"
)

// smtpFromEnv builds the SMTP sender from the VAULTDRIVE_SMTP_* settings.
// Without VAULTDRIVE_SMTP_HOST it returns nil and the server sends no mail.
// The password is read only from the environment or the config file, never
// from a flag, so it does not show in the process list.
func smtpFromEnv() (*mail.SMTP, error) {
	host := envString("VAULTDRIVE_SMTP_HOST", "")
	if host == "" {
		return nil, nil
	}
	port := int(envInt("VAULTDRIVE_SMTP_PORT", 587))
	m := &mail.SMTP{
		Host:     host,
		Port:     port,
		Username: envString("VAULTDRIVE_SMTP_USERNAME", ""),
		Password: envString("VAULTDRIVE_SMTP_PASSWORD", ""),
		From:     envString("VAULTDRIVE_SMTP_FROM", ""),
		ReplyTo:  envString("VAULTDRIVE_SMTP_REPLY_TO", ""),
		Security: mail.Security(strings.ToLower(envString("VAULTDRIVE_SMTP_SECURITY", string(mail.DefaultSecurity(port))))),
	}
	if m.From == "" {
		return nil, errors.New("VAULTDRIVE_SMTP_FROM is required with VAULTDRIVE_SMTP_HOST")
	}
	if err := m.Check(); err != nil {
		return nil, err
	}
	return m, nil
}

// mailTest sends one message with the configured settings, to check them.
func mailTest(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("mail-test", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	to := fs.String("to", "", "recipient address")
	fs.Parse(args)
	if *to == "" {
		return errors.New("mail-test: -to is required")
	}
	m, err := smtpFromEnv()
	if err != nil {
		return err
	}
	if m == nil {
		return errors.New("mail-test: VAULTDRIVE_SMTP_HOST is not set")
	}
	brand := envString("VAULTDRIVE_BRAND_NAME", "FSS")
	if err := m.Send(context.Background(), *to, brand+" test email",
		"This is a test email from "+brand+". Mail delivery works.\n"); err != nil {
		return err
	}
	fmt.Printf("sent a test email to %s through %s:%d\n", *to, m.Host, m.Port)
	return nil
}

// keycloakSMTP is the server's mail settings in the form a Keycloak realm
// takes them, so the realms of our single sign-on send their emails (such
// as "choose your password") through the same server. nil without mail.
func keycloakSMTP(m *mail.SMTP, brand string) map[string]string {
	if m == nil {
		return nil
	}
	from, name := m.From, brand
	if a, err := netmail.ParseAddress(m.From); err == nil {
		from = a.Address
		if a.Name != "" {
			name = a.Name
		}
	}
	out := map[string]string{
		"host": m.Host, "port": strconv.Itoa(m.Port), "from": from, "fromDisplayName": name,
		"ssl": strconv.FormatBool(m.Security == mail.TLS), "starttls": strconv.FormatBool(m.Security == mail.StartTLS),
		"auth": strconv.FormatBool(m.Username != ""),
	}
	if m.Username != "" {
		out["user"], out["password"] = m.Username, m.Password
	}
	return out
}
