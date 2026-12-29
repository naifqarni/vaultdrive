package store

import (
	"context"
	"errors"
	"testing"
)

func TestSmallLookups(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',0,0), ('u2','u2','','','',0,0)`,
		`INSERT INTO volumes(id, user_id, share_id, state, created, modified) VALUES('v1','u1','s1',1,0,0), ('v2','u1','s2',1,0,0), ('v9','u2','s9',1,0,0)`,
		`INSERT INTO links(id, volume_id, parent_id, type, state, name, node_key, node_passphrase, node_passphrase_sig, created, modified) VALUES
			('a','v1',NULL,1,1,'r','k','p','s',1,1), ('b','v1','a',2,2,'r','k','p','s',1,1), ('c','v2',NULL,1,1,'r','k','p','s',1,1), ('z','v9',NULL,1,1,'r','k','p','s',1,1)`,
		`INSERT INTO shares(id, volume_id, link_id, type, creator, address_id, address_key_id, key, passphrase, passphrase_sig, created) VALUES
			('s1','v1','a','1','c','a','k','k','p','s',0), ('s2','v2','c','1','c','a','k','k','p','s',0)`,
		`INSERT INTO invitations(id, share_id, inviter_email, invitee_email, invitee_user_id, invitee_address_id, permissions, key_packet, key_packet_sig, created)
			VALUES('i1','s1','in@x','ee@x','u2','a',4,'k','k',0)`,
		`INSERT INTO external_invitations(id, share_id, inviter_email, invitee_email, permissions, signature, created) VALUES('e1','s1','in@x','out@y',4,'sig',0)`,
		`INSERT INTO session_info(uid, app_version) VALUES('ses','web@1')`,
		`INSERT INTO org_domains(org_id, domain, created) VALUES('o2','corp.x',0)`,
		`INSERT INTO sso_providers(org_id, domain, issuer, client_id, client_secret, created) VALUES('o3','sso.y','i','c','s',0)`,
		`INSERT INTO mail_outbox(kind, recipient, subject, body, next_try, created) VALUES('held','A@X','s','b',0,50), ('held','a@x','s','b',0,5), ('other','a@x','s','b',0,60)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if a, b, err := InvitationEmails(ctx, q, false, "i1", "s1"); err != nil || a != "in@x" || b != "ee@x" {
		t.Fatalf("invitation: %s %s %v", a, b, err)
	}
	if _, _, err := InvitationEmails(ctx, q, false, "i1", "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other share: %v", err)
	}
	if _, b, err := InvitationEmails(ctx, q, true, "e1", "s1"); err != nil || b != "out@y" {
		t.Fatalf("external: %s %v", b, err)
	}
	if _, _, err := InvitationEmails(ctx, q, true, "i1", "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("external table only: %v", err)
	}

	if _, err := GetNextcloudMove(ctx, q, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no move: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	m := NextcloudMove{State: "running", Folders: 1, Files: 2, Bytes: 3, DoneFiles: 4, DoneBytes: 5, FailedFiles: 6, SharesDone: 7, SharesSkipped: 8, Started: 9, Updated: 10}
	if err := PutNextcloudMove(gone, q, "u1", m); err != nil {
		t.Fatalf("put after cancel: %v", err)
	}
	m.State, m.Finished = "done", 11
	if err := PutNextcloudMove(ctx, q, "u1", m); err != nil {
		t.Fatal(err)
	}
	if got, err := GetNextcloudMove(ctx, q, "u1"); err != nil || got != m {
		t.Fatalf("move: %+v %v", got, err)
	}

	if err := SetSessionAppVersion(gone, q, "ses", "web@2"); err != nil {
		t.Fatal(err)
	}
	var ver string
	if err := q.QueryRowContext(ctx, `SELECT app_version FROM session_info WHERE uid='ses'`).Scan(&ver); err != nil || ver != "web@2" {
		t.Fatalf("version: %s %v", ver, err)
	}

	for _, c := range []struct {
		domains []string
		org     string
		want    bool
	}{
		{nil, "o1", false},
		{[]string{"a.corp.x", "corp.x"}, "o1", true},
		{[]string{"a.corp.x", "corp.x"}, "o2", false},
		{[]string{"sso.y"}, "o2", true},
		{[]string{"sso.y"}, "o3", false},
		{[]string{"corp_x"}, "o1", false},
	} {
		if got, err := DomainClaimedElsewhere(ctx, q, c.domains, c.org); err != nil || got != c.want {
			t.Fatalf("claimed %v by other than %s: %v %v", c.domains, c.org, got, err)
		}
	}

	for vol, want := range map[string]int{"v1": 3, "v2": 3, "v9": 1, "nope": 0} {
		if n, err := OwnerLinkCount(ctx, q, vol); err != nil || n != want {
			t.Fatalf("links of %s's owner: %d %v", vol, n, err)
		}
	}
	if n, err := MailsSentTo(ctx, q, "held", "a@X", 10); err != nil || n != 1 {
		t.Fatalf("mails: %d %v", n, err)
	}
}
