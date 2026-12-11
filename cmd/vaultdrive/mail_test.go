package main

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/mail"
)

func TestKeycloakSMTP(t *testing.T) {
	if keycloakSMTP(nil, "Vault") != nil {
		t.Fatal("settings without a mail server")
	}
	got := keycloakSMTP(&mail.SMTP{Host: "smtp.example.com", Port: 465, Username: "u", Password: "p", From: "Acme Drive <drive@example.com>", Security: mail.TLS}, "Vault")
	want := map[string]string{"host": "smtp.example.com", "port": "465", "from": "drive@example.com", "fromDisplayName": "Acme Drive",
		"ssl": "true", "starttls": "false", "auth": "true", "user": "u", "password": "p"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s: got %q, want %q", k, got[k], v)
		}
	}
	got = keycloakSMTP(&mail.SMTP{Host: "relay", Port: 587, From: "drive@example.com", Security: mail.StartTLS}, "Vault")
	if got["fromDisplayName"] != "Vault" || got["starttls"] != "true" || got["auth"] != "false" || got["user"] != "" {
		t.Fatalf("got %v", got)
	}
}
