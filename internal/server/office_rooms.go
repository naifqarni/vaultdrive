package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/naifqarni/vaultdrive/internal/officerelay"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Office co-editing rooms in Postgres (officerelay.Backend), so that the
// editors of one file can be connected to different servers and a room
// outlives a restart. Every change to a room is one transaction that locks
// the room's row, and announces the change over NOTIFY (officeChannel) in
// the same transaction: every server hears it once it is committed, in
// commit order, which is the room's order. Each server's listener
// (RunOfficeSync) gives what it hears to its hub, its own changes included.

const (
	officeChannel = "vaultdrive_office"
	// A member whose server has not touched it for this long is dropped
	// as if it had left (its server stopped): see officerelay.Hub.TouchInterval.
	officeMemberTTL = 45
	// Log rows up to the checkpoint are kept this long after it, so that
	// a server can still read back an edit too large for its message.
	officeLogGrace = 120
	// An empty room (with its log) is kept this long after its last
	// member left, so that a late joiner still gets the unsaved changes.
	officeRoomRetention = int64(officerelay.DefaultRetention / time.Second)
	officeSweepEvery    = 10 * time.Second
)

type officeRooms struct {
	s         *Server
	server    string // this server's name in office_members.server
	listening atomic.Bool

	// Events wait in a queue per room, handled in order by a goroutine of
	// its own, so that reading back one room's large edit holds up no
	// other room.
	qmu    sync.Mutex
	queues map[officerelay.Key]chan officeMsg
}

const officeRoomQueue = 256

func newOfficeRooms(s *Server) *officeRooms {
	b := make([]byte, 12)
	rand.Read(b)
	return &officeRooms{s: s, server: hex.EncodeToString(b), queues: map[officerelay.Key]chan officeMsg{}}
}

// officeMsg is one event, as NOTIFY carries it.
type officeMsg struct {
	Volume string              `json:"v"`
	Link   string              `json:"l"`
	Kind   string              `json:"k"`
	Member *officerelay.Member `json:"m,omitempty"`
	Nonce  string              `json:"n,omitempty"`
	ID     int                 `json:"i,omitempty"`
	Seq    int64               `json:"q,omitempty"`
	From   int                 `json:"f,omitempty"`
	D      *string             `json:"d,omitempty"` // absent for an edit too large: read back
	Rev    string              `json:"r,omitempty"`
}

// tx runs fn in a transaction that first takes the room's lock, so that
// the changes to one room run one after the other instead of failing to
// serialize, and changes to different rooms do not wait for each other.
func (o *officeRooms) tx(key officerelay.Key, fn func(ctx context.Context, tx *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: rooms"), 10*time.Second)
	defer cancel()
	ctx = store.WithLocks(ctx, "office:"+key.VolumeID+":"+key.LinkID)
	return o.s.st.TxContext(ctx, func(tx *sql.Tx) error { return fn(ctx, tx) })
}

// dbNow is the database's clock, in unix seconds: every server's member
// times and the sweep's cutoff come from one clock.
const dbNow = `CAST(EXTRACT(EPOCH FROM now()) AS bigint)`

// maxMemberName bounds a member's name as the others see it, so that a join
// always fits in one notification.
const maxMemberName = 200

func (o *officeRooms) notify(ctx context.Context, tx *sql.Tx, m officeMsg) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(payload) > maxDocsPayload && m.Kind == officerelay.EventEdit {
		m.D = nil
		if payload, err = json.Marshal(m); err != nil {
			return err
		}
	}
	if len(payload) > maxDocsPayload {
		return errors.New("office editor: message too large")
	}
	return store.Notify(ctx, tx, officeChannel, string(payload))
}

func (o *officeRooms) Join(key officerelay.Key, m officerelay.Member, nonce string, lim officerelay.Limits) (officerelay.State, error) {
	var st officerelay.State
	err := o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
		st = officerelay.State{}
		if _, err := tx.Exec(`INSERT INTO office_rooms(volume_id, link_id, room_id) VALUES(?,?,?) ON CONFLICT (volume_id, link_id) DO NOTHING`,
			key.VolumeID, key.LinkID, store.NewID()); err != nil {
			return err
		}
		var last int64
		if err := tx.QueryRow(`SELECT room_id, seq, cp_rev, cp_seq, last_member FROM office_rooms WHERE volume_id=? AND link_id=? FOR UPDATE`,
			key.VolumeID, key.LinkID).Scan(&st.Room, &st.Seq, &st.CP.Rev, &st.CP.Seq, &last); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM office_members WHERE volume_id=? AND link_id=?`, key.VolumeID, key.LinkID).Scan(&n); err != nil {
			return err
		}
		if n >= lim.MaxRoomConns {
			return officerelay.ErrFull
		}
		m.ID = int(last + 1)
		if r := []rune(m.Name); len(r) > maxMemberName {
			m.Name = string(r[:maxMemberName])
		}
		write := 0
		if m.Write {
			write = 1
		}
		if _, err := tx.Exec(`INSERT INTO office_members(volume_id, link_id, id, user_id, name, write, server, seen) VALUES(?,?,?,?,?,?,?,`+dbNow+`)`,
			key.VolumeID, key.LinkID, m.ID, m.User, m.Name, write, o.server); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE office_rooms SET last_member=?, empty_since=0 WHERE volume_id=? AND link_id=?`, m.ID, key.VolumeID, key.LinkID); err != nil {
			return err
		}
		st.You = m.ID
		rows, err := tx.Query(`SELECT id, user_id, name, write FROM office_members WHERE volume_id=? AND link_id=? ORDER BY id`, key.VolumeID, key.LinkID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var mm officerelay.Member
			var w int
			if err := rows.Scan(&mm.ID, &mm.User, &mm.Name, &w); err != nil {
				rows.Close()
				return err
			}
			mm.Write = w != 0
			st.Members = append(st.Members, mm)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(`SELECT seq, member, d FROM office_log WHERE volume_id=? AND link_id=? AND seq>? ORDER BY seq`, key.VolumeID, key.LinkID, st.CP.Seq)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e officerelay.Entry
			if err := rows.Scan(&e.Seq, &e.From, &e.D); err != nil {
				rows.Close()
				return err
			}
			st.Log = append(st.Log, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		return o.notify(ctx, tx, officeMsg{Volume: key.VolumeID, Link: key.LinkID, Kind: officerelay.EventJoin, Member: &m, Nonce: nonce})
	})
	return st, err
}

func (o *officeRooms) Leave(key officerelay.Key, id int) error {
	return o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
		return o.leaveTx(ctx, tx, key, id)
	})
}

// leaveTx removes a member, if it is still there, and tells everyone.
func (o *officeRooms) leaveTx(ctx context.Context, tx *sql.Tx, key officerelay.Key, id int) error {
	// The room's row first, as every other change takes it.
	var one int
	if err := tx.QueryRow(`SELECT 1 FROM office_rooms WHERE volume_id=? AND link_id=? FOR UPDATE`, key.VolumeID, key.LinkID).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM office_members WHERE volume_id=? AND link_id=? AND id=?`, key.VolumeID, key.LinkID, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err := tx.Exec(`UPDATE office_rooms SET empty_since=`+dbNow+` WHERE volume_id=? AND link_id=?
		AND NOT EXISTS (SELECT 1 FROM office_members WHERE volume_id=? AND link_id=?)`,
		key.VolumeID, key.LinkID, key.VolumeID, key.LinkID); err != nil {
		return err
	}
	return o.notify(ctx, tx, officeMsg{Volume: key.VolumeID, Link: key.LinkID, Kind: officerelay.EventLeave, ID: id})
}

func (o *officeRooms) Edit(key officerelay.Key, from int, d string, lim officerelay.Limits) error {
	size := int64(len(d))
	// All the rooms of one volume together hold at most MaxTotalLogBytes,
	// so that one person cannot fill the database, nor block anyone
	// else's editing. Read outside the room's transaction: an estimate is
	// enough for a limit, and reading every room inside it would make
	// edits in different rooms fail to serialize.
	{
		ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: rooms"), 5*time.Second)
		var total int64
		err := o.s.st.With(ctx).QueryRowContext(ctx, `SELECT COALESCE(SUM(log_bytes),0) FROM office_rooms WHERE volume_id=?`, key.VolumeID).Scan(&total)
		cancel()
		if err != nil {
			return err
		}
		if total+size > lim.MaxTotalLogBytes {
			return officerelay.ErrLogLimit
		}
	}
	return o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
		var seq, entries, bytes int64
		if err := tx.QueryRow(`SELECT seq, log_entries, log_bytes FROM office_rooms WHERE volume_id=? AND link_id=? FOR UPDATE`,
			key.VolumeID, key.LinkID).Scan(&seq, &entries, &bytes); err != nil {
			return err
		}
		// Only from a member still in the room (one dropped as gone, whose
		// server came back, reconnects first).
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM office_members WHERE volume_id=? AND link_id=? AND id=?`, key.VolumeID, key.LinkID, from).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return officerelay.ErrLogLimit
		}
		if entries >= int64(lim.MaxLogEntries) || bytes+size > int64(lim.MaxLogBytes) {
			return officerelay.ErrLogLimit
		}
		seq++
		if _, err := tx.Exec(`INSERT INTO office_log(volume_id, link_id, seq, member, d, created) VALUES(?,?,?,?,?,`+dbNow+`)`,
			key.VolumeID, key.LinkID, seq, from, d); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE office_rooms SET seq=?, log_entries=log_entries+1, log_bytes=log_bytes+? WHERE volume_id=? AND link_id=?`,
			seq, size, key.VolumeID, key.LinkID); err != nil {
			return err
		}
		return o.notify(ctx, tx, officeMsg{Volume: key.VolumeID, Link: key.LinkID, Kind: officerelay.EventEdit, Seq: seq, From: from, D: &d})
	})
}

func (o *officeRooms) Checkpoint(key officerelay.Key, from int, rev string, seq int64) error {
	return o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
		var last, cp int64
		if err := tx.QueryRow(`SELECT seq, cp_seq FROM office_rooms WHERE volume_id=? AND link_id=? FOR UPDATE`,
			key.VolumeID, key.LinkID).Scan(&last, &cp); errors.Is(err, sql.ErrNoRows) {
			return officerelay.ErrCheckpointRefused
		} else if err != nil {
			return err
		}
		if seq <= cp || seq > last {
			return officerelay.ErrCheckpointRefused
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM office_members WHERE volume_id=? AND link_id=? AND id=?`, key.VolumeID, key.LinkID, from).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return officerelay.ErrCheckpointRefused // dropped as gone: it reconnects first
		}
		var entries, bytes int64
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(d)),0) FROM office_log WHERE volume_id=? AND link_id=? AND seq>? AND seq<=?`,
			key.VolumeID, key.LinkID, cp, seq).Scan(&entries, &bytes); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE office_rooms SET cp_rev=?, cp_seq=?, log_entries=log_entries-?, log_bytes=log_bytes-? WHERE volume_id=? AND link_id=?`,
			rev, seq, entries, bytes, key.VolumeID, key.LinkID); err != nil {
			return err
		}
		return o.notify(ctx, tx, officeMsg{Volume: key.VolumeID, Link: key.LinkID, Kind: officerelay.EventCP, Rev: rev, Seq: seq})
	})
}

// Presence is not stored: it goes out at once, and when too large for a
// message, reaches this server's connections only.
func (o *officeRooms) Presence(key officerelay.Key, from int, d string) {
	m := officeMsg{Volume: key.VolumeID, Link: key.LinkID, Kind: officerelay.EventPresence, From: from, D: &d}
	payload, err := json.Marshal(m)
	if err == nil && len(payload) <= maxDocsPayload {
		ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: presence"), 5*time.Second)
		defer cancel()
		if err = store.Notify(ctx, o.s.st.With(ctx), officeChannel, string(payload)); err == nil {
			return
		}
	}
	o.s.office.Deliver(key, officerelay.Event{Kind: officerelay.EventPresence, From: from, D: d})
}

func (o *officeRooms) Touch(key officerelay.Key, id int) bool {
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: rooms"), 5*time.Second)
	defer cancel()
	res, err := o.s.st.With(ctx).ExecContext(ctx, `UPDATE office_members SET seen=`+dbNow+` WHERE volume_id=? AND link_id=? AND id=? AND server=?`,
		key.VolumeID, key.LinkID, id, o.server)
	if err != nil {
		o.s.log.Error("office editor: touching a member", "err", err)
		return true // asked again next time; the sweep decides
	}
	n, err := res.RowsAffected()
	return err != nil || n > 0
}

// sweep drops members whose server stopped touching them, log rows well
// past their checkpoint, and rooms empty for longer than the retention.
// Every server runs it; each row goes once.
func (o *officeRooms) sweep() error {
	type gone struct {
		key officerelay.Key
		id  int
	}
	var stale []gone
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: rooms"), time.Minute)
	defer cancel()
	q := o.s.st.With(ctx)
	var now int64
	if err := q.QueryRowContext(ctx, `SELECT `+dbNow).Scan(&now); err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, `SELECT volume_id, link_id, id FROM office_members WHERE seen<?`, now-officeMemberTTL)
	if err != nil {
		return err
	}
	for rows.Next() {
		var g gone
		if err := rows.Scan(&g.key.VolumeID, &g.key.LinkID, &g.id); err != nil {
			rows.Close()
			return err
		}
		stale = append(stale, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, g := range stale {
		if err := o.tx(g.key, func(ctx context.Context, tx *sql.Tx) error {
			// Touched since it was read: still there.
			var seen int64
			if err := tx.QueryRow(`SELECT seen FROM office_members WHERE volume_id=? AND link_id=? AND id=?`, g.key.VolumeID, g.key.LinkID, g.id).Scan(&seen); errors.Is(err, sql.ErrNoRows) {
				return nil
			} else if err != nil || seen >= now-officeMemberTTL {
				return err
			}
			return o.leaveTx(ctx, tx, g.key, g.id)
		}); err != nil {
			return err
		}
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM office_log l USING office_rooms r
		WHERE l.volume_id=r.volume_id AND l.link_id=r.link_id AND l.seq<=r.cp_seq AND l.created<?`, now-officeLogGrace); err != nil {
		return err
	}
	// Rooms empty for longer than the retention, one at a time under the
	// room's lock: a join may be reopening one meanwhile.
	var old []officerelay.Key
	rows, err = q.QueryContext(ctx, `SELECT volume_id, link_id FROM office_rooms WHERE empty_since>0 AND empty_since<?`, now-officeRoomRetention)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k officerelay.Key
		if err := rows.Scan(&k.VolumeID, &k.LinkID); err != nil {
			rows.Close()
			return err
		}
		old = append(old, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, k := range old {
		if err := o.tx(k, func(ctx context.Context, tx *sql.Tx) error {
			var empty int64
			if err := tx.QueryRow(`SELECT empty_since FROM office_rooms WHERE volume_id=? AND link_id=? FOR UPDATE`, k.VolumeID, k.LinkID).Scan(&empty); errors.Is(err, sql.ErrNoRows) {
				return nil
			} else if err != nil {
				return err
			}
			var members int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM office_members WHERE volume_id=? AND link_id=?`, k.VolumeID, k.LinkID).Scan(&members); err != nil {
				return err
			}
			if empty == 0 || empty >= now-officeRoomRetention || members > 0 {
				return nil // reopened
			}
			if _, err := tx.Exec(`DELETE FROM office_log WHERE volume_id=? AND link_id=?`, k.VolumeID, k.LinkID); err != nil {
				return err
			}
			_, err := tx.Exec(`DELETE FROM office_rooms WHERE volume_id=? AND link_id=?`, k.VolumeID, k.LinkID)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// RunOfficeSync listens for the office rooms' events, its own included,
// and sweeps the rooms, until ctx ends.
func (s *Server) RunOfficeSync(ctx context.Context) {
	go func() {
		t := time.NewTicker(officeSweepEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.officeRooms.sweep(); err != nil && ctx.Err() == nil {
					s.log.Error("office editor: sweeping rooms", "err", err)
				}
			}
		}
	}()
	s.st.Listen(ctx, officeChannel, func() {
		s.office.Resync() // events may have been missed
		s.officeRooms.listening.Store(true)
	}, s.officeEvent)
}

func (s *Server) officeEvent(payload string) {
	var m officeMsg
	if json.Unmarshal([]byte(payload), &m) != nil || m.Volume == "" || m.Link == "" {
		return
	}
	key := officerelay.Key{VolumeID: m.Volume, LinkID: m.Link}
	if !s.office.Has(key) {
		return // no connection here; a joining one is counted before it joins
	}
	o := s.officeRooms
	o.qmu.Lock()
	defer o.qmu.Unlock()
	q := o.queues[key]
	if q == nil {
		q = make(chan officeMsg, officeRoomQueue)
		o.queues[key] = q
		go o.drain(key, q)
	}
	select {
	case q <- m:
	default:
		// The room's connections cannot keep up: they reconnect and
		// catch up from the welcome.
		s.office.ResyncRoom(key)
	}
}

// drain handles a room's events in order, and ends once the room has been
// quiet for a while.
func (o *officeRooms) drain(key officerelay.Key, q chan officeMsg) {
	idle := time.NewTimer(30 * time.Second)
	defer idle.Stop()
	for {
		select {
		case m := <-q:
			o.s.officeDeliver(key, m)
			idle.Reset(30 * time.Second)
		case <-idle.C:
			o.qmu.Lock()
			if len(q) == 0 {
				delete(o.queues, key)
				o.qmu.Unlock()
				return
			}
			o.qmu.Unlock()
			idle.Reset(time.Millisecond)
		}
	}
}

func (s *Server) officeDeliver(key officerelay.Key, m officeMsg) {
	ev := officerelay.Event{Kind: m.Kind, Nonce: m.Nonce, ID: m.ID, From: m.From}
	switch m.Kind {
	case officerelay.EventJoin:
		if m.Member == nil {
			return
		}
		ev.Member = *m.Member
	case officerelay.EventLeave:
	case officerelay.EventEdit:
		ev.Entry = officerelay.Entry{Seq: m.Seq, From: m.From}
		if m.D != nil {
			ev.Entry.D = *m.D
		} else if !s.office.Has(key) {
			return // nobody here to read it back for
		} else if err := s.officeReadBack(m, &ev.Entry.D); err != nil {
			s.log.Error("office editor: reading an edit back", "err", err)
			s.office.ResyncRoom(key)
			return
		}
	case officerelay.EventCP:
		ev.CP = officerelay.Checkpoint{Rev: m.Rev, Seq: m.Seq}
	case officerelay.EventPresence:
		if m.D == nil {
			return
		}
		ev.D = *m.D
	default:
		return
	}
	s.office.Deliver(key, ev)
}

// officeReadBack reads an edit too large for its notification from the log.
func (s *Server) officeReadBack(m officeMsg, d *string) error {
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: rooms"), 10*time.Second)
	defer cancel()
	return s.st.With(ctx).QueryRowContext(ctx, `SELECT d FROM office_log WHERE volume_id=? AND link_id=? AND seq=?`, m.Volume, m.Link, m.Seq).Scan(d)
}
