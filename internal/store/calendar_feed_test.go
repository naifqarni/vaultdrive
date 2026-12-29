package store

import (
	"context"
	"errors"
	"testing"
)

func TestCalendarFeed(t *testing.T) {
	st := openTest(t)
	ctx := System(context.Background(), "test")
	q := st.With(ctx)
	for _, s := range []string{
		`INSERT INTO users(id, name, srp_salt, srp_verifier, key_salt, max_space, created, tenant_id) VALUES('u1','u1','','','',0,0,'t1'), ('u2','u2','','','',0,0,'t2'), ('u3','u3','','','',0,0,'o1')`,
		`INSERT INTO organizations(id, name, created) VALUES('o1','one',0)`,
		`INSERT INTO org_members(id, org_id, user_id, role, private, created, state) VALUES('m3','o1','u3',1,0,0,0)`,
		`UPDATE users SET suspended=1 WHERE id='u2'`,
		`INSERT INTO calendars(id, owner_user_id, created) VALUES('c1','u1',0), ('c2','u2',0), ('c3','u3',0)`,
		`INSERT INTO calendar_events(id, calendar_id, shared_event_id, uid, start_time, end_time, create_time, modify_time, is_personal_single_edit) VALUES
			('e3','c1','s','u',30,31,0,0,0), ('e1','c1','s','u',10,11,0,0,0), ('e2','c1','s','u',10,12,0,0,0), ('ep','c1','s','u',5,6,0,0,1), ('eo','c2','s','u',1,2,0,0,0)`,
	} {
		if _, err := q.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if off, tenant, err := CalendarLinkHolder(ctx, q, "c1", 0); err != nil || off || tenant != "t1" {
		t.Fatalf("open owner: %v %s %v", off, tenant, err)
	}
	if off, _, err := CalendarLinkHolder(ctx, q, "c2", 0); err != nil || !off {
		t.Fatalf("suspended owner: %v %v", off, err)
	}
	if off, _, err := CalendarLinkHolder(ctx, q, "c3", 0); err != nil || !off {
		t.Fatalf("member disabled in their organization: %v %v", off, err)
	}
	if off, _, err := CalendarLinkHolder(ctx, q, "c3", 9); err != nil || off {
		t.Fatalf("another state counts as disabled: %v %v", off, err)
	}
	for _, id := range []string{"nope"} {
		if _, _, err := CalendarLinkHolder(ctx, q, id, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	evs, err := CalendarFeedEvents(ctx, q, "c1", 2)
	if err != nil || len(evs) != 2 || evs[0].ID != "e1" || evs[1].ID != "e2" {
		t.Fatalf("feed: %+v %v", evs, err)
	}
	if evs, err := CalendarFeedEvents(ctx, q, "none", 2); err != nil || evs == nil || len(evs) != 0 {
		t.Fatalf("empty feed: %+v %v", evs, err)
	}
}
