package server_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Two editors of one office file, each connected to a different server
// sharing the database, are in one room: one order of edits, checkpoints,
// presence and members. An editor whose server stops is dropped from the
// room once nobody touches it.
func TestOfficeRoomAcrossServers(t *testing.T) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	start := func() (*server.Server, string) {
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir}), st)
		if err != nil {
			t.Fatal(err)
		}
		hs := httptest.NewServer(srv)
		t.Cleanup(hs.Close)
		startOfficeSync(t, srv)
		return srv, hs.URL
	}
	srvA, baseA := start()
	srvB, baseB := start()
	srvB.SetOfficeTouchInterval(100 * time.Millisecond)

	alice := &client{t: t, base: baseA}
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	v, root := alice.bootstrap()
	file, fileRev, _ := alice.smallFile(v, root, "sheet.xlsx")

	tok1, _ := officeToken(t, alice, v, file)
	a := dialOffice(t, baseA, "/drive/v2/office/ws", tok1)
	wel := a.expect(J{"t": "welcome", "you": 1.0, "seq": 0.0})
	room := wel["room"]
	tok2, _ := officeToken(t, alice, v, file)
	b := dialOffice(t, baseB, "/drive/v2/office/ws", tok2)
	if wel := b.expect(J{"t": "welcome", "you": 2.0, "room": room}); len(wel["members"].([]any)) != 2 {
		t.Fatalf("welcome on the other server: %v", wel)
	}
	a.expect(J{"t": "join"})

	// Edits from both servers get one order, and both editors see it.
	a.send(J{"t": "m", "d": "QUFB"})
	b.send(J{"t": "m", "d": "QkJC"})
	var order []any
	for _, o := range []*officeConn{a, b} {
		var got []any
		for range 2 {
			f := o.expect(J{"t": "m"})
			got = append(got, f["d"], f["seq"])
		}
		if order == nil {
			order = got
		} else if len(got) != len(order) || got[0] != order[0] || got[2] != order[2] {
			t.Fatalf("the servers disagree on the order: %v and %v", order, got)
		}
	}
	// An edit too large for one notification is read back.
	large := strings.Repeat("QUJD", 4000)
	b.send(J{"t": "m", "d": large})
	for _, o := range []*officeConn{a, b} {
		if f := o.expect(J{"t": "m", "seq": 3.0}); f["d"] != large {
			t.Fatal("the large edit arrived changed")
		}
	}
	// A checkpoint, and presence.
	a.send(J{"t": "cp", "rev": v + "~" + file + "~" + fileRev, "seq": 2})
	a.expect(J{"t": "cp", "seq": 2.0})
	b.expect(J{"t": "cp", "seq": 2.0})
	b.send(J{"t": "p", "d": "cA"})
	a.expect(J{"t": "p", "from": 2.0, "d": "cA"})

	// A third editor joining later, on server A, gets the log after the
	// checkpoint, from the database.
	tok3, _ := officeToken(t, alice, v, file)
	c := dialOffice(t, baseA, "/drive/v2/office/ws", tok3)
	if wel := c.expect(J{"t": "welcome", "you": 3.0, "seq": 3.0}); len(wel["log"].([]any)) != 1 {
		t.Fatalf("late welcome: %v", wel)
	}
	a.expect(J{"t": "join"})
	b.expect(J{"t": "join"})

	// Server B stops without telling anyone (here: its rows say another
	// server, which stopped touching them): its editor stays in the room
	// until nobody has touched it for a while, then leaves for everyone.
	if _, err := st.SystemQ("test").Exec(`UPDATE office_members SET seen=0, server='stopped' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	if err := srvA.SweepOfficeRooms(); err != nil {
		t.Fatal(err)
	}
	a.expect(J{"t": "leave", "id": 2.0})
	c.expect(J{"t": "leave", "id": 2.0})
	// A connection whose member was dropped is closed, so that its editor
	// reconnects and joins again.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := b.ws.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the dropped member's connection stayed open")
			}
			break
		}
	}
}

// A room empty for longer than the retention is swept with its log; one
// that someone joined meanwhile keeps both.
func TestOfficeRoomSweep(t *testing.T) {
	alice, st, srv := newServerWith(t, server.Config{})
	if _, err := account.Create(st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	alice.login("alice", "correct horse")
	v, root := alice.bootstrap()
	file, _, _ := alice.smallFile(v, root, "sheet.xlsx")
	tok, _ := officeToken(t, alice, v, file)
	a := dialOffice(t, alice.base, "/drive/v2/office/ws", tok)
	a.expect(J{"t": "welcome"})
	a.send(J{"t": "m", "d": "QUFB"})
	a.expect(J{"t": "m"})
	a.ws.CloseNow()
	q := st.SystemQ("test")
	count := func(table string) int {
		var n int
		if err := q.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for start := time.Now(); count("office_members") != 0; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the member stayed after its connection closed")
		}
	}
	if err := srv.SweepOfficeRooms(); err != nil || count("office_rooms") != 1 || count("office_log") != 1 {
		t.Fatalf("a recently emptied room was swept: %v", err)
	}
	if _, err := q.Exec(`UPDATE office_rooms SET empty_since=1`); err != nil {
		t.Fatal(err)
	}
	if err := srv.SweepOfficeRooms(); err != nil || count("office_rooms") != 0 || count("office_log") != 0 {
		t.Fatalf("an expired room was kept: %v", err)
	}
}
