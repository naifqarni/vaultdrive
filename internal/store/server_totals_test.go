package store

import (
	"context"
	"testing"
)

func TestServerTotals(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created) VALUES('u1','u1','','','',100,0), ('u2','u2','','','',50,0)`,
		`INSERT INTO sessions(uid,user_id,access_hash,refresh_hash,access_expires,created) VALUES('a','u1','','',10,1), ('b','u1','','',99,1)`,
		`INSERT INTO mail_outbox(kind, recipient, subject, body, next_try, created, state) VALUES('k','r','s','b',0,40,0), ('k','r','s','b',0,30,0), ('k','r','s','b',0,10,2)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	got, err := ServerTotals(ctx, q, 50, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Users != 2 || got.Sessions != 2 || got.ActiveSessions != 1 || got.StorageQuotaBytes != 150 || got.MailWaiting != 2 ||
		got.MailOldestWaiting != 30 || got.MailGaveUp != 1 || got.DatabaseBytes <= 0 || got.Files != 0 {
		t.Fatalf("totals: %+v", got)
	}
}
