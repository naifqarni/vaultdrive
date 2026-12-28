package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/coder/websocket"

	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Live editing across servers: each server's relay (rts.Hub) talks to the
// rooms for the same document on the other servers over Postgres NOTIFY
// (see internal/rts/peers.go). Updates go out in the transaction that
// stores them (docsBackend.AddUpdates), the rest through docsPeers, one
// message at a time in order.

const (
	docsChannel = "vaultdrive_docs"
	// Postgres refuses a NOTIFY payload of 8000 bytes or more.
	maxDocsPayload = 7900
	docsPeerQueue  = 1024
)

// Kinds of message.
const (
	peerHello      = "h"
	peerHere       = "i"
	peerReady      = "r"
	peerUpdates    = "u"
	peerEvents     = "e"
	peerCommit     = "c"
	peerDisconnect = "x"
)

type docsPeerMsg struct {
	Server string   `json:"s"`
	Kind   string   `json:"k"`
	Volume string   `json:"v"`
	Link   string   `json:"l"`
	Data   [][]byte `json:"u,omitempty"` // updates; absent when too large: read back
	Seqs   []int64  `json:"q,omitempty"`
	First  int64    `json:"a,omitempty"`
	Last   int64    `json:"b,omitempty"`
	Count  int      `json:"n,omitempty"`
	Events []byte   `json:"e,omitempty"`
	Commit string   `json:"c,omitempty"`
	Code   int      `json:"x,omitempty"`
	Reason string   `json:"r,omitempty"`
}

// docsPeers sends this server's messages, in order, on one goroutine
// (run). The hub calls it holding a room's lock, so it never blocks: when
// the queue is full, events are dropped and the rest wait for a moment.
type docsPeers struct {
	s     *Server
	id    string
	queue chan docsPeerMsg
}

func newDocsPeers(s *Server) *docsPeers {
	b := make([]byte, 12)
	rand.Read(b)
	return &docsPeers{s: s, id: hex.EncodeToString(b), queue: make(chan docsPeerMsg, docsPeerQueue)}
}

func (p *docsPeers) send(m docsPeerMsg) {
	m.Server = p.id
	select {
	case p.queue <- m:
	default:
		if m.Kind == peerEvents {
			return // presence is sent again soon
		}
		// A full queue means the database is not answering: the other
		// servers' editors are already stalled. Their rights checks and
		// reconnects catch up.
		p.s.log.Warn("live editing: queue to the other servers full, message dropped", "kind", m.Kind)
	}
}

func (p *docsPeers) Hello(d rts.Doc) {
	p.send(docsPeerMsg{Kind: peerHello, Volume: d.VolumeID, Link: d.LinkID})
}
func (p *docsPeers) Here(d rts.Doc) {
	p.send(docsPeerMsg{Kind: peerHere, Volume: d.VolumeID, Link: d.LinkID})
}
func (p *docsPeers) Ready(d rts.Doc) {
	p.send(docsPeerMsg{Kind: peerReady, Volume: d.VolumeID, Link: d.LinkID})
}
func (p *docsPeers) Events(d rts.Doc, msg []byte) {
	p.send(docsPeerMsg{Kind: peerEvents, Volume: d.VolumeID, Link: d.LinkID, Events: msg})
}
func (p *docsPeers) Commit(d rts.Doc, id string) {
	p.send(docsPeerMsg{Kind: peerCommit, Volume: d.VolumeID, Link: d.LinkID, Commit: id})
}
func (p *docsPeers) Disconnect(d rts.Doc, code websocket.StatusCode, reason string) {
	p.send(docsPeerMsg{Kind: peerDisconnect, Volume: d.VolumeID, Link: d.LinkID, Code: int(code), Reason: reason})
}

func (p *docsPeers) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-p.queue:
			payload, err := json.Marshal(m)
			if err != nil || len(payload) > maxDocsPayload {
				continue // events too large for one message: this server's editors still get them
			}
			nctx, cancel := context.WithTimeout(store.System(ctx, "live editing: other servers"), 5*time.Second)
			if err := store.Notify(nctx, p.s.st.With(nctx), docsChannel, string(payload)); err != nil && ctx.Err() == nil {
				p.s.log.Error("live editing: telling the other servers", "kind", m.Kind, "err", err)
			}
			cancel()
		}
	}
}

// notifyUpdates tells the other servers about updates stored in tx, from
// inside it, so that they hear only once it commits, and in commit order.
func (p *docsPeers) notifyUpdates(ctx context.Context, tx *sql.Tx, d rts.Doc, seqs []int64, updates [][]byte) error {
	m := docsPeerMsg{Server: p.id, Kind: peerUpdates, Volume: d.VolumeID, Link: d.LinkID,
		Data: updates, Seqs: seqs, First: seqs[0], Last: seqs[len(seqs)-1], Count: len(updates)}
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(payload) > maxDocsPayload {
		m.Data, m.Seqs = nil, nil // read back by sequence number
		if payload, err = json.Marshal(m); err != nil {
			return err
		}
	}
	return store.Notify(ctx, tx, docsChannel, string(payload))
}

// RunDocsSync relays live editing to and from the other servers sharing the
// database until ctx ends.
func (s *Server) RunDocsSync(ctx context.Context) {
	if s.docsPeers == nil {
		return
	}
	go s.docsPeers.run(ctx)
	s.st.Listen(ctx, docsChannel, s.rts.PeerLost, s.docsPeerMessage)
}

func (s *Server) docsPeerMessage(payload string) {
	var m docsPeerMsg
	if json.Unmarshal([]byte(payload), &m) != nil || m.Server == s.docsPeers.id || m.Volume == "" || m.Link == "" {
		return
	}
	d := rts.Doc{VolumeID: m.Volume, LinkID: m.Link}
	switch m.Kind {
	case peerHello:
		s.rts.PeerHello(d)
	case peerHere:
		s.rts.PeerHere(d)
	case peerReady:
		s.rts.PeerReady(d)
	case peerUpdates:
		if m.Count <= 0 || m.First > m.Last || (m.Data != nil && (len(m.Data) != m.Count || len(m.Seqs) != m.Count)) {
			return
		}
		s.rts.PeerUpdates(d, m.Seqs, m.Data, m.First, m.Last, m.Count)
	case peerEvents:
		if len(m.Events) > 0 {
			s.rts.PeerEvents(d, m.Events)
		}
	case peerCommit:
		if m.Commit != "" {
			s.rts.PeerCommit(d, m.Commit)
		}
	case peerDisconnect:
		if m.Code >= 1000 && m.Code < 5000 {
			s.rts.PeerDisconnect(d, websocket.StatusCode(m.Code), m.Reason)
		}
	}
}
