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
		// context.TODO() inside the transaction: it keeps the
		// transaction's scope.
		room, err := store.OpenOfficeRoom(context.TODO(), tx, key.VolumeID, key.LinkID, store.NewID())
		if err != nil {
			return err
		}
		st.Room, st.Seq, st.CP.Rev, st.CP.Seq = room.Room, room.Seq, room.CPRev, room.CPSeq
		n, err := store.OfficeMemberCount(context.TODO(), tx, key.VolumeID, key.LinkID)
		if err != nil {
			return err
		}
		if n >= lim.MaxRoomConns {
			return officerelay.ErrFull
		}
		m.ID = int(room.LastMember + 1)
		if r := []rune(m.Name); len(r) > maxMemberName {
			m.Name = string(r[:maxMemberName])
		}
		if err := store.AddOfficeMember(context.TODO(), tx, key.VolumeID, key.LinkID,
			store.OfficeMember{ID: m.ID, User: m.User, Name: m.Name, Write: m.Write}, o.server); err != nil {
			return err
		}
		st.You = m.ID
		members, err := store.OfficeMembers(context.TODO(), tx, key.VolumeID, key.LinkID)
		if err != nil {
			return err
		}
		for _, mm := range members {
			st.Members = append(st.Members, officerelay.Member{ID: mm.ID, User: mm.User, Name: mm.Name, Write: mm.Write})
		}
		log, err := store.OfficeLogAfter(context.TODO(), tx, key.VolumeID, key.LinkID, st.CP.Seq)
		if err != nil {
			return err
		}
		for _, e := range log {
			st.Log = append(st.Log, officerelay.Entry{Seq: e.Seq, From: e.From, D: e.D})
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
	if _, err := store.LockOfficeRoom(context.TODO(), tx, key.VolumeID, key.LinkID); errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if ok, err := store.RemoveOfficeMember(context.TODO(), tx, key.VolumeID, key.LinkID, id); err != nil || !ok {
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
		total, err := store.OfficeVolumeLogBytes(ctx, o.s.st.With(ctx), key.VolumeID)
		cancel()
		if err != nil {
			return err
		}
		if total+size > lim.MaxTotalLogBytes {
			return officerelay.ErrLogLimit
		}
	}
	return o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
		room, err := store.LockOfficeRoom(context.TODO(), tx, key.VolumeID, key.LinkID)
		if err != nil {
			return err
		}
		// Only from a member still in the room (one dropped as gone, whose
		// server came back, reconnects first).
		if ok, err := store.IsOfficeMember(context.TODO(), tx, key.VolumeID, key.LinkID, from); err != nil {
			return err
		} else if !ok {
			return officerelay.ErrLogLimit
		}
		if room.LogEntries >= int64(lim.MaxLogEntries) || room.LogBytes+size > int64(lim.MaxLogBytes) {
			return officerelay.ErrLogLimit
		}
		seq := room.Seq + 1
		if err := store.AppendOfficeLog(context.TODO(), tx, key.VolumeID, key.LinkID, seq, from, d); err != nil {
			return err
		}
		return o.notify(ctx, tx, officeMsg{Volume: key.VolumeID, Link: key.LinkID, Kind: officerelay.EventEdit, Seq: seq, From: from, D: &d})
	})
}

func (o *officeRooms) Checkpoint(key officerelay.Key, from int, rev string, seq int64) error {
	return o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
		room, err := store.LockOfficeRoom(context.TODO(), tx, key.VolumeID, key.LinkID)
		if errors.Is(err, store.ErrNotFound) {
			return officerelay.ErrCheckpointRefused
		} else if err != nil {
			return err
		}
		if seq <= room.CPSeq || seq > room.Seq {
			return officerelay.ErrCheckpointRefused
		}
		if ok, err := store.IsOfficeMember(context.TODO(), tx, key.VolumeID, key.LinkID, from); err != nil {
			return err
		} else if !ok {
			return officerelay.ErrCheckpointRefused // dropped as gone: it reconnects first
		}
		if err := store.SetOfficeCheckpoint(context.TODO(), tx, key.VolumeID, key.LinkID, rev, room.CPSeq, seq); err != nil {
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
	ok, err := store.TouchOfficeMember(ctx, o.s.st.With(ctx), key.VolumeID, key.LinkID, id, o.server)
	if err != nil {
		o.s.log.Error("office editor: touching a member", "err", err)
		return true // asked again next time; the sweep decides
	}
	return ok
}

// sweep drops members whose server stopped touching them, log rows well
// past their checkpoint, and rooms empty for longer than the retention.
// Every server runs it; each row goes once.
func (o *officeRooms) sweep() error {
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "office editor: rooms"), time.Minute)
	defer cancel()
	q := o.s.st.With(ctx)
	now, err := store.DBNow(ctx, q)
	if err != nil {
		return err
	}
	stale, err := store.StaleOfficeMembers(ctx, q, now-officeMemberTTL)
	if err != nil {
		return err
	}
	for _, g := range stale {
		key := officerelay.Key{VolumeID: g.VolumeID, LinkID: g.LinkID}
		if err := o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
			// Touched since it was read: still there.
			seen, err := store.OfficeMemberSeen(context.TODO(), tx, g)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			} else if err != nil || seen >= now-officeMemberTTL {
				return err
			}
			return o.leaveTx(ctx, tx, key, g.ID)
		}); err != nil {
			return err
		}
	}
	if err := store.DropSavedOfficeLog(ctx, q, now-officeLogGrace); err != nil {
		return err
	}
	// Rooms empty for longer than the retention, one at a time under the
	// room's lock: a join may be reopening one meanwhile.
	old, err := store.EmptyOfficeRooms(ctx, q, now-officeRoomRetention)
	if err != nil {
		return err
	}
	for _, k := range old {
		key := officerelay.Key{VolumeID: k.VolumeID, LinkID: k.LinkID}
		if err := o.tx(key, func(ctx context.Context, tx *sql.Tx) error {
			room, err := store.LockOfficeRoom(context.TODO(), tx, k.VolumeID, k.LinkID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			} else if err != nil {
				return err
			}
			members, err := store.OfficeMemberCount(context.TODO(), tx, k.VolumeID, k.LinkID)
			if err != nil {
				return err
			}
			if room.EmptySince == 0 || room.EmptySince >= now-officeRoomRetention || members > 0 {
				return nil // reopened
			}
			return store.DeleteOfficeRoom(context.TODO(), tx, k.VolumeID, k.LinkID)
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
	var err error
	*d, err = store.OfficeLogEntryAt(ctx, s.st.With(ctx), m.Volume, m.Link, m.Seq)
	return err
}
