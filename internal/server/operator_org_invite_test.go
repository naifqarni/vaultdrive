package server_test

import (
	"context"
	"strings"
	"testing"
)

// The first administrator's invitation is sent by the operator, not when
// the organization is made: its web address needs its certificate first.
// A link that was never emailed signs nobody in, and SendInvite lets a
// script send it at once.
func TestAdminInviteSentByOperator(t *testing.T) {
	s := newOrgDomainSetup(t)
	a := s.admin
	for _, h := range []string{"drive", "account", "calendar", "docs", "docs-editor", "docs-rts", "office", "drive-api", "account-api", "calendar-api", "docs-api"} {
		s.dns.set(h+".beta.vault.test", "203.0.113.5", "2001:db8::5")
	}
	s.certs.mu.Lock()
	s.certs.noCert["account.beta.vault.test"] = true
	s.certs.mu.Unlock()
	org := a.ok("POST", "/api/organizations", J{"Name": "Beta", "AdminEmail": "boss@beta.example", "Domain": "beta.vault.test"})
	id := org["ID"].(string)
	if org["Invited"] != true || org["InviteSent"] != false {
		t.Fatalf("created: %v", org)
	}
	s.mails.none(t)
	// The panel sees what the warning before sending needs.
	d := a.ok("GET", "/api/organizations/"+id+"/domain", nil)["Domain"].(J)
	if d["Ours"] != true || d["Verified"] != true || d["Certificate"].(J)["State"] != "missing" {
		t.Fatalf("domain: %v", d)
	}
	// The row made at creation carries no usable token.
	var hash string
	s.st.DB.QueryRow(`SELECT t.token_hash FROM org_join_tokens t JOIN org_members m ON m.id=t.member_id WHERE m.org_id=?`, id).Scan(&hash)
	if hash == "" {
		t.Fatal("no waiting invitation stored")
	}

	// Without the anti-forgery header nothing is sent.
	a.noHeader = true
	a.want(403, "POST", "/api/organizations/"+id+"/invite", nil)
	a.noHeader = false
	s.mails.none(t)

	// The operator sends it anyway; then again, which replaces the link.
	a.ok("POST", "/api/organizations/"+id+"/invite", nil)
	first := s.mails.next(t)
	if first.to != "boss@beta.example" || !strings.Contains(first.body, "https://account.beta.vault.test/join#token=") {
		t.Fatalf("invitation: %+v", first)
	}
	a.ok("POST", "/api/organizations/"+id+"/invite", nil)
	second := s.mails.next(t)
	anon := s.c.as("", "")
	anon.refused("POST", "/core/v4/auth/jwt", J{"Token": joinToken(t, first)}, 422, 2001)
	if status, r := joinWith(t, anon, joinToken(t, second), "boss's own password", nil); status != 200 {
		t.Fatalf("join: %d %v", status, r)
	}
	a.want(409, "POST", "/api/organizations/"+id+"/invite", nil)

	// An invitation the operator has not sent waits however long it takes:
	// the clean-up of expired links leaves it.
	late := a.ok("POST", "/api/organizations", J{"Name": "Epsilon", "AdminEmail": "e@eps.example"})["ID"].(string)
	if _, err := s.st.DB.Exec(`UPDATE org_join_tokens SET expires=1 WHERE member_id IN (SELECT id FROM org_members WHERE org_id=?)`, late); err != nil {
		t.Fatal(err)
	}
	if _, err := s.srv.Retain(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.ok("POST", "/api/organizations/"+late+"/invite", nil)
	if m := s.mails.next(t); m.to != "e@eps.example" {
		t.Fatalf("late send: %+v", m)
	}

	// A script that has set everything up can send it with the request.
	now := a.ok("POST", "/api/organizations", J{"Name": "Delta", "AdminEmail": "d@delta.example", "SendInvite": true})
	if now["InviteSent"] != true {
		t.Fatalf("SendInvite: %v", now)
	}
	if m := s.mails.next(t); m.to != "d@delta.example" || !strings.Contains(m.body, "/join#token=") {
		t.Fatalf("SendInvite email: %+v", m)
	}
}
