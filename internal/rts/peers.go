package rts

import (
	"github.com/coder/websocket"
)

// Several servers can share one database, each with its own hub. People
// editing the same document can then be connected to different servers,
// each with a room for it. The rooms relay to each other through Peers, the
// way Hocuspocus's Redis extension does:
//
//   - Updates: the server that stores them also tells the other servers,
//     in the same transaction (the Backend does this when Shared says so).
//     A message is delivered only once its updates are committed, and in
//     commit order. Updates too large for one message are read back from
//     the database by sequence number.
//   - Events (presence, comments), new commits and disconnects go through
//     Peers.
//
// A room only sends to peers once it knows another server has a room for
// the same document, so that one server alone sends nothing. A room that
// opens says hello. A server with a room for that document marks it shared
// and answers here. The new room marks itself shared and answers ready.
// Each side, when it marks a room shared or hears ready, sends its
// connections the pending updates again. That catches updates stored before
// the other side knew to tell it. The resend may repeat updates a client
// already has, which is harmless: Yjs ignores an update it has already
// applied. Nothing is lost.
//
// A server that missed messages (PeerLost: its listener reconnected) closes
// its shared rooms' connections as an internal error. The editors reconnect
// and catch up from the database, or reload if a commit made their state
// stale.

// Peers carries a room's traffic to the same document's rooms on other
// servers. Its methods must not block: the hub calls them while holding a
// room's lock.
type Peers interface {
	Hello(d Doc)
	Here(d Doc)
	Ready(d Doc)
	Events(d Doc, msg []byte)
	Commit(d Doc, commitID string)
	Disconnect(d Doc, code websocket.StatusCode, reason string)
}

// PeerBackend is what a Backend offers for rooms on several servers: the
// same reads and writes, with each update's sequence number, so that a
// connection is not sent an update twice.
type PeerBackend interface {
	AddUpdatesSeq(d Doc, updates [][]byte) (seqs []int64, err error)
	PendingSeq(d Doc) (seqs []int64, updates [][]byte, err error)
	// UpdatesBetween returns the document's updates with sequence numbers
	// from from to to, in order. Fewer than were stored means a commit has
	// folded some of them.
	UpdatesBetween(d Doc, from, to int64) (seqs []int64, updates [][]byte, err error)
}

// existing returns the document's room, nil when this server has none.
func (h *Hub) existing(d Doc) *room {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rooms[d]
}

// Shared reports whether another server has a room for the document. The
// Backend asks it, inside the transaction that stores updates and with the
// room's lock held, to decide whether to tell the other servers.
func (h *Hub) Shared(d Doc) bool {
	rm := h.existing(d)
	if rm == nil {
		return false
	}
	return rm.shared.Load()
}

// markShared marks the room shared. If it was not, the connections are sent
// the pending updates again. Every message from another server marks it,
// through here: an update may arrive before the answer to hello does, and
// the resend must not be skipped. The caller holds rm.mu, so no local write is in
// flight.
func (rm *room) markShared() {
	if rm.shared.Swap(true) {
		return
	}
	rm.resend()
}

// resend sends each connection the pending updates it has not been sent.
// The caller holds rm.mu.
func (rm *room) resend() {
	pb, ok := rm.hub.backend.(PeerBackend)
	if !ok || len(rm.conns) == 0 {
		return
	}
	seqs, updates, err := pb.PendingSeq(rm.doc)
	if err != nil {
		rm.hub.log.Error("rts: reading pending updates for another server's room", "err", err)
		rm.closeAll(CloseInternalError, "Lost sync with another server")
		return
	}
	rm.deliver(seqs, updates, nil)
}

// deliver sends updates to the room's connections, except skip and except
// the ones each connection was sent already. seqs nil: the backend does not
// number them; all are sent. The caller holds rm.mu.
func (rm *room) deliver(seqs []int64, updates [][]byte, skip *conn) {
	if len(updates) == 0 {
		return
	}
	var all []byte
	for o := range rm.conns {
		if o == skip {
			continue
		}
		if seqs == nil {
			if all == nil {
				all = MarshalServerUpdates(updates)
			}
			o.enqueue(all)
			continue
		}
		var sub [][]byte
		for i, q := range seqs {
			if !o.sent[q] {
				o.sent[q] = true
				sub = append(sub, updates[i])
			}
		}
		switch {
		case len(sub) == 0:
		case len(sub) == len(updates):
			if all == nil {
				all = MarshalServerUpdates(updates)
			}
			o.enqueue(all)
		default:
			o.enqueue(MarshalServerUpdates(sub))
		}
	}
}

func (rm *room) closeAll(code websocket.StatusCode, reason string) {
	for c := range rm.conns {
		c.close(code, reason)
	}
}

// PeerHello: another server opened a room for the document.
func (h *Hub) PeerHello(d Doc) {
	rm := h.existing(d)
	if rm == nil || h.Peers == nil {
		return
	}
	rm.mu.Lock()
	rm.markShared()
	rm.mu.Unlock()
	h.Peers.Here(d)
}

// PeerHere: another server has a room for the document too.
func (h *Hub) PeerHere(d Doc) {
	rm := h.existing(d)
	if rm == nil || h.Peers == nil {
		return
	}
	rm.mu.Lock()
	rm.markShared()
	rm.mu.Unlock()
	h.Peers.Ready(d)
}

// PeerReady: another server has marked its room shared, so it tells us
// everything stored from now on. What it stored before is sent again.
func (h *Hub) PeerReady(d Doc) {
	rm := h.existing(d)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	rm.shared.Store(true)
	rm.resend()
	rm.mu.Unlock()
}

// PeerUpdates relays updates another server stored. updates nil means they
// were too large for the message and are read back: first..last, count of
// them.
func (h *Hub) PeerUpdates(d Doc, seqs []int64, updates [][]byte, first, last int64, count int) {
	rm := h.existing(d)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.markShared()
	if updates == nil {
		pb, ok := h.backend.(PeerBackend)
		if !ok {
			return
		}
		var err error
		seqs, updates, err = pb.UpdatesBetween(d, first, last)
		if err != nil || len(updates) != count {
			// Folded into a commit already, or unreadable: the editors
			// reconnect and catch up (or reload).
			if err != nil {
				h.log.Error("rts: reading another server's updates", "err", err)
			}
			rm.closeAll(CloseInternalError, "Lost sync with another server")
			return
		}
	}
	if len(seqs) != len(updates) {
		return
	}
	rm.deliver(seqs, updates, nil)
}

// PeerEvents relays events (presence, comments) from another server's room.
func (h *Hub) PeerEvents(d Doc, msg []byte) {
	rm := h.existing(d)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.markShared()
	for o := range rm.conns {
		o.enqueue(msg)
	}
}

// PeerCommit tells the room's editors about a commit another server made.
// That commit folded the pending updates this room counts too.
func (h *Hub) PeerCommit(d Doc, commitID string) {
	rm := h.existing(d)
	if rm == nil {
		return
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.markShared()
	rm.pending = 0
	rm.announceLocal(commitID)
}

// PeerDisconnect closes the document's connections on this server, when
// another server was told to (the document was deleted, its sharing changed).
func (h *Hub) PeerDisconnect(d Doc, code websocket.StatusCode, reason string) {
	h.disconnectLocal(d, code, reason)
}

// PeerLost is called when messages from other servers may have been missed:
// shared rooms' connections are closed so that the editors reconnect and
// catch up, and every room says hello again.
func (h *Hub) PeerLost() {
	h.mu.Lock()
	rooms := make([]*room, 0, len(h.rooms))
	for _, rm := range h.rooms {
		rooms = append(rooms, rm)
	}
	h.mu.Unlock()
	for _, rm := range rooms {
		rm.mu.Lock()
		if rm.shared.Swap(false) {
			rm.closeAll(CloseInternalError, "Lost sync with another server")
		}
		rm.mu.Unlock()
		if h.Peers != nil {
			h.Peers.Hello(rm.doc)
		}
	}
}
