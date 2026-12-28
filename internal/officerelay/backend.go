package officerelay

import (
	"errors"
	"slices"
	"sync"
	"time"
)

// A room's state (its members, its sequence counter, its checkpoint and its
// log) is kept by a Backend, so that the connections to one file can be
// spread over several servers. Each server's Hub keeps only its own
// connections. The Backend puts everything that happens in a room in one
// order and gives it to every server's Hub (Hub.Deliver), the hub that
// caused it included. Memory keeps it in this process (one server, tests);
// the server keeps it in Postgres (internal/server/office_rooms.go).

// Errors a Backend returns.
var (
	// ErrFull: the room has as many members as it may.
	ErrFull = errors.New("officerelay: room full")
	// ErrLogLimit: the edit would take the log over its limits.
	ErrLogLimit = errors.New("officerelay: log full")
	// ErrCheckpointRefused: the checkpoint is not after the current one, or past
	// the last edit.
	ErrCheckpointRefused = errors.New("officerelay: bad checkpoint")
)

// Limits are the Hub's limits a Backend enforces.
type Limits struct {
	MaxRoomConns     int
	MaxLogEntries    int
	MaxLogBytes      int
	MaxTotalLogBytes int64
}

// Entry is one edit in a room's log.
type Entry struct {
	Seq  int64  `json:"seq"`
	From int    `json:"from"`
	D    string `json:"d"`
}

// Checkpoint names the saved revision that holds every edit up to Seq.
type Checkpoint struct {
	Rev string `json:"rev"`
	Seq int64  `json:"seq"`
}

// State is a room as a joining connection finds it.
type State struct {
	Room    string
	You     int
	Members []Member
	CP      Checkpoint
	Log     []Entry
	Seq     int64
}

// Event kinds.
const (
	EventJoin     = "join"
	EventLeave    = "leave"
	EventEdit     = "m"
	EventCP       = "cp"
	EventPresence = "p"
)

// Event is something that happened in a room, for every connection to it.
type Event struct {
	Kind   string
	Member Member     // join
	Nonce  string     // join: the joining connection's, so its hub knows it
	ID     int        // leave
	Entry  Entry      // edit
	CP     Checkpoint // checkpoint
	From   int        // presence
	D      string     // presence
}

// Backend keeps rooms' state and orders what happens in them. Each call
// that changes a room gives its Event to every hub, in the room's order;
// a call returns once its event is in that order (it may be delivered
// before or after the call returns).
type Backend interface {
	// Join adds a member to the file's room, opening the room if there is
	// none, and returns the room with the member in it. ErrFull: the room
	// has lim.MaxRoomConns members.
	Join(key Key, m Member, nonce string, lim Limits) (State, error)
	Leave(key Key, id int) error
	// Edit appends an edit. ErrLogLimit: over lim.
	Edit(key Key, from int, d string, lim Limits) error
	// Checkpoint records a saved revision. ErrCheckpointRefused: seq is not after
	// the current checkpoint or past the last edit.
	Checkpoint(key Key, from int, rev string, seq int64) error
	// Presence relays presence, best effort.
	Presence(key Key, from int, d string)
	// Touch says that a member is still connected; a backend shared by
	// several servers drops members not touched for a while (their server
	// stopped) as if they had left. It reports false when the member was
	// dropped: the connection is closed, and the editor reconnects.
	Touch(key Key, id int) bool
}

// Memory is a Backend for one server: rooms in memory, events delivered
// at once. An empty room is kept for Retention, so that a late joiner
// still gets the unsaved changes; Sweep drops older ones.
type Memory struct {
	Now       func() time.Time
	Retention time.Duration
	deliver   func(Key, Event)

	mu       sync.Mutex
	rooms    map[Key]*memRoom
	totalLog int64
}

type memRoom struct {
	id         string
	members    []Member
	lastID     int
	seq        int64
	cp         Checkpoint
	log        []Entry
	logBytes   int
	emptySince time.Time
}

// NewMemory returns an empty Memory backend.
func NewMemory() *Memory {
	return &Memory{Now: time.Now, Retention: DefaultRetention, rooms: map[Key]*memRoom{}}
}

func (b *Memory) Join(key Key, m Member, nonce string, lim Limits) (State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rm := b.rooms[key]
	if rm == nil {
		rm = &memRoom{id: newRoomID()}
		b.rooms[key] = rm
	}
	if len(rm.members) >= lim.MaxRoomConns {
		return State{}, ErrFull
	}
	rm.lastID++
	m.ID = rm.lastID
	rm.members = append(rm.members, m)
	st := State{Room: rm.id, You: m.ID, Members: slices.Clone(rm.members), CP: rm.cp, Log: slices.Clone(rm.log), Seq: rm.seq}
	b.deliver(key, Event{Kind: EventJoin, Member: m, Nonce: nonce})
	return st, nil
}

func (b *Memory) Leave(key Key, id int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rm := b.rooms[key]
	if rm == nil {
		return nil
	}
	i := slices.IndexFunc(rm.members, func(m Member) bool { return m.ID == id })
	if i < 0 {
		return nil
	}
	rm.members = slices.Delete(rm.members, i, i+1)
	if len(rm.members) == 0 {
		rm.emptySince = b.Now()
		time.AfterFunc(b.Retention, b.Sweep)
	}
	b.deliver(key, Event{Kind: EventLeave, ID: id})
	return nil
}

func (b *Memory) Edit(key Key, from int, d string, lim Limits) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rm := b.rooms[key]
	if rm == nil {
		return ErrFull
	}
	if len(rm.log) >= lim.MaxLogEntries || rm.logBytes+len(d) > lim.MaxLogBytes || b.totalLog+int64(len(d)) > lim.MaxTotalLogBytes {
		return ErrLogLimit
	}
	rm.seq++
	e := Entry{Seq: rm.seq, From: from, D: d}
	rm.log = append(rm.log, e)
	rm.logBytes += len(d)
	b.totalLog += int64(len(d))
	b.deliver(key, Event{Kind: EventEdit, Entry: e})
	return nil
}

func (b *Memory) Checkpoint(key Key, _ int, rev string, seq int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rm := b.rooms[key]
	if rm == nil || seq <= rm.cp.Seq || seq > rm.seq {
		return ErrCheckpointRefused
	}
	rm.cp = Checkpoint{Rev: rev, Seq: seq}
	i := 0
	for i < len(rm.log) && rm.log[i].Seq <= seq {
		rm.logBytes -= len(rm.log[i].D)
		b.totalLog -= int64(len(rm.log[i].D))
		i++
	}
	rm.log = slices.Clone(rm.log[i:]) // let the dropped entries be freed
	b.deliver(key, Event{Kind: EventCP, CP: rm.cp})
	return nil
}

func (b *Memory) Presence(key Key, from int, d string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deliver(key, Event{Kind: EventPresence, From: from, D: d})
}

func (b *Memory) Touch(Key, int) bool { return true }

// Sweep drops the rooms that have been empty for Retention. It runs on its
// own after each room empties; tests call it with a fake clock.
func (b *Memory) Sweep() {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.Now()
	for k, rm := range b.rooms {
		if len(rm.members) == 0 && now.Sub(rm.emptySince) >= b.Retention {
			b.totalLog -= int64(rm.logBytes)
			delete(b.rooms, k)
		}
	}
}
