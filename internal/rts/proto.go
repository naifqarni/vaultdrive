// Package rts is the real-time service (RTS) of Proton Docs: a relay that
// passes encrypted document updates and events between the people editing the
// same document, and folds the updates into commits.
//
// The messages are Protocol Buffers, defined in Proton's docs-proto package
// (WebClients packages/docs-proto/lib/Generated). Only the envelope is read
// here. The content of every document update and every client event is
// ciphertext the server copies byte for byte.
package rts

import (
	"encoding/binary"
	"errors"
)

// Field numbers and enum values from docs-proto.
const (
	// ServerMessage.type
	ServerRelayDocumentUpdates = 0
	ServerRelayClientEvents    = 1
	ServerMessageAck           = 2

	// Event.type
	EventPresence             = 2  // ClientIsBroadcastingItsPresenceState
	EventComment              = 7  // ClientHasSentACommentMessage
	EventDebugCommit          = 8  // ClientIsDebugRequestingServerToPerformCommit
	EventCommitUpdated        = 9  // ServerIsInformingClientThatTheDocumentCommitHasBeenUpdated
	EventRequestState         = 10 // ClientIsRequestingOtherClientsToBroadcastTheirState
	EventServerRequestsState  = 11 // ServerIsRequestingClientToBroadcastItsState
	EventActivityIndicator    = 12 // ServerIsPlacingEmptyActivityIndicatorInStreamToIndicateTheStreamIsStillActive
	EventServerSentEverything = 13 // ServerHasMoreOrLessGivenTheClientEverythingItHas
	EventServerReady          = 15 // ServerIsReadyToAcceptClientMessages

	// Versions (docs-proto Version.ts)
	ServerEventVersion = 1
	CommitVersion      = 1
)

var errMalformed = errors.New("rts: malformed message")

// field is one decoded field: a varint value or a length-delimited payload.
type field struct {
	num   int
	wire  int
	value uint64
	data  []byte
}

// fields splits a message into its fields. Groups and fixed32/64 values are
// skipped, since none of the Docs messages use them.
func fields(b []byte) ([]field, error) {
	var out []field
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return nil, errMalformed
		}
		b = b[n:]
		f := field{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case 0:
			f.value, n = binary.Uvarint(b)
			if n <= 0 {
				return nil, errMalformed
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return nil, errMalformed
			}
			b = b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return nil, errMalformed
			}
			f.data = b[n : n+int(l)]
			b = b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return nil, errMalformed
			}
			b = b[4:]
		default:
			return nil, errMalformed
		}
		out = append(out, f)
	}
	return out, nil
}

func appendVarint(b []byte, num int, v uint64) []byte {
	b = binary.AppendUvarint(b, uint64(num)<<3)
	return binary.AppendUvarint(b, v)
}

func appendBytes(b []byte, num int, v []byte) []byte {
	b = binary.AppendUvarint(b, uint64(num)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// Event is a docs-proto Event. Content is ciphertext for client events and
// a JSON object for the server's own events.
type Event struct {
	Type          int
	Content       []byte
	Version       int
	Timestamp     uint64
	AuthorAddress *string
}

func (e *Event) Marshal() []byte {
	var b []byte
	if e.Type != 0 {
		b = appendVarint(b, 1, uint64(int64(e.Type)))
	}
	if len(e.Content) > 0 {
		b = appendBytes(b, 2, e.Content)
	}
	if e.Version != 0 {
		b = appendVarint(b, 3, uint64(int64(e.Version)))
	}
	if e.Timestamp != 0 {
		b = appendVarint(b, 4, e.Timestamp)
	}
	if e.AuthorAddress != nil {
		b = appendBytes(b, 5, []byte(*e.AuthorAddress))
	}
	return b
}

// UnmarshalEvent decodes an Event.
func UnmarshalEvent(b []byte) (*Event, error) {
	fs, err := fields(b)
	if err != nil {
		return nil, err
	}
	e := &Event{}
	for _, f := range fs {
		switch f.num {
		case 1:
			e.Type = int(int32(f.value))
		case 2:
			e.Content = f.data
		case 3:
			e.Version = int(int32(f.value))
		case 4:
			e.Timestamp = f.value
		case 5:
			s := string(f.data)
			e.AuthorAddress = &s
		}
	}
	return e, nil
}

// UpdateUUID reads the uuid (field 5) of a serialized DocumentUpdate, which is
// all the server needs to acknowledge it.
func UpdateUUID(du []byte) (string, error) { return stringField(du, 5) }

// splitUpdates returns the serialized DocumentUpdates of a DocumentUpdateArray.
func splitUpdates(arr []byte) ([][]byte, error) {
	fs, err := fields(arr)
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, f := range fs {
		if f.num == 1 && f.wire == 2 {
			out = append(out, f.data)
		}
	}
	return out, nil
}

func joinUpdates(updates [][]byte) []byte {
	var b []byte
	for _, u := range updates {
		b = appendBytes(b, 1, u)
	}
	return b
}

// ClientMessage is a decoded docs-proto ClientMessage: either document updates
// or events, never both.
type ClientMessage struct {
	Updates [][]byte // serialized DocumentUpdates, copied as they are
	Events  []*Event
}

// UnmarshalClientMessage decodes a ClientMessage. Field 2 is
// ClientMessageWithDocumentUpdates{updates: DocumentUpdateArray = 2}, field 3
// is ClientMessageWithEvents{events = 1}.
func UnmarshalClientMessage(b []byte) (*ClientMessage, error) {
	fs, err := fields(b)
	if err != nil {
		return nil, err
	}
	m := &ClientMessage{}
	for _, f := range fs {
		switch {
		case f.num == 2 && f.wire == 2:
			inner, err := fields(f.data)
			if err != nil {
				return nil, err
			}
			for _, g := range inner {
				if g.num == 2 && g.wire == 2 {
					us, err := splitUpdates(g.data)
					if err != nil {
						return nil, err
					}
					m.Updates = append(m.Updates, us...)
				}
			}
		case f.num == 3 && f.wire == 2:
			inner, err := fields(f.data)
			if err != nil {
				return nil, err
			}
			for _, g := range inner {
				if g.num == 1 && g.wire == 2 {
					e, err := UnmarshalEvent(g.data)
					if err != nil {
						return nil, err
					}
					m.Events = append(m.Events, e)
				}
			}
		}
	}
	return m, nil
}

// MarshalClientUpdates builds a ClientMessage carrying document updates. The
// server never sends one; tests use it to play a client.
func MarshalClientUpdates(updates [][]byte) []byte {
	return appendBytes(nil, 2, appendBytes(nil, 2, joinUpdates(updates)))
}

// MarshalClientEvents builds a ClientMessage carrying events.
func MarshalClientEvents(events ...*Event) []byte {
	var inner []byte
	for _, e := range events {
		inner = appendBytes(inner, 1, e.Marshal())
	}
	return appendBytes(nil, 3, inner)
}

// MarshalDocumentUpdate builds a DocumentUpdate. Tests use it to play a client.
func MarshalDocumentUpdate(content []byte, timestamp uint64, author, uuid string) []byte {
	var b []byte
	b = appendBytes(b, 1, content)
	b = appendVarint(b, 2, 1)
	b = appendVarint(b, 3, timestamp)
	if author != "" {
		b = appendBytes(b, 4, []byte(author))
	}
	return appendBytes(b, 5, []byte(uuid))
}

// ServerMessage is a decoded docs-proto ServerMessage.
type ServerMessage struct {
	Type    int
	Updates [][]byte
	Events  []*Event
	Acks    []string
}

// MarshalServerUpdates builds ServerMessage{type 0, documentUpdatesMessage(2){updates(1): DocumentUpdateArray}}.
func MarshalServerUpdates(updates [][]byte) []byte {
	b := appendVarint(nil, 1, ServerRelayDocumentUpdates)
	return appendBytes(b, 2, appendBytes(nil, 1, joinUpdates(updates)))
}

// MarshalServerEvents builds ServerMessage{type 1, eventsMessage(3){events(1)}}.
func MarshalServerEvents(events ...*Event) []byte {
	var inner []byte
	for _, e := range events {
		inner = appendBytes(inner, 1, e.Marshal())
	}
	b := appendVarint(nil, 1, ServerRelayClientEvents)
	return appendBytes(b, 3, inner)
}

// MarshalServerAcks builds ServerMessage{type 2, acksMessage(4){acks(1): MessageAck{uuid(1)}}}.
func MarshalServerAcks(uuids ...string) []byte {
	var inner []byte
	for _, u := range uuids {
		inner = appendBytes(inner, 1, appendBytes(nil, 1, []byte(u)))
	}
	b := appendVarint(nil, 1, ServerMessageAck)
	return appendBytes(b, 4, inner)
}

// UnmarshalServerMessage decodes a ServerMessage. Tests use it to play a client.
func UnmarshalServerMessage(b []byte) (*ServerMessage, error) {
	fs, err := fields(b)
	if err != nil {
		return nil, err
	}
	m := &ServerMessage{}
	for _, f := range fs {
		switch {
		case f.num == 1 && f.wire == 0:
			m.Type = int(int32(f.value))
		case f.num == 2 && f.wire == 2:
			inner, err := fields(f.data)
			if err != nil {
				return nil, err
			}
			for _, g := range inner {
				if g.num == 1 && g.wire == 2 {
					us, err := splitUpdates(g.data)
					if err != nil {
						return nil, err
					}
					m.Updates = append(m.Updates, us...)
				}
			}
		case (f.num == 3 || f.num == 4) && f.wire == 2:
			inner, err := fields(f.data)
			if err != nil {
				return nil, err
			}
			for _, g := range inner {
				if g.num != 1 || g.wire != 2 {
					continue
				}
				if f.num == 3 {
					e, err := UnmarshalEvent(g.data)
					if err != nil {
						return nil, err
					}
					m.Events = append(m.Events, e)
				} else {
					id, err := stringField(g.data, 1)
					if err != nil {
						return nil, err
					}
					m.Acks = append(m.Acks, id)
				}
			}
		}
	}
	return m, nil
}

// stringField reads string field num of a message.
func stringField(b []byte, num int) (string, error) {
	fs, err := fields(b)
	if err != nil {
		return "", err
	}
	for _, f := range fs {
		if f.num == num && f.wire == 2 {
			return string(f.data), nil
		}
	}
	return "", nil
}

// Commit is a docs-proto Commit: the document as a list of encrypted updates.
// Commit{updates(1): DocumentUpdateArray, version(2), lockId(3)}.
type Commit struct {
	Updates [][]byte
	Version int
	LockID  string
}

func (c *Commit) Marshal() []byte {
	var b []byte
	if len(c.Updates) > 0 {
		b = appendBytes(b, 1, joinUpdates(c.Updates))
	}
	if c.Version != 0 {
		b = appendVarint(b, 2, uint64(int64(c.Version)))
	}
	if c.LockID != "" {
		b = appendBytes(b, 3, []byte(c.LockID))
	}
	return b
}

// UnmarshalCommit decodes a Commit.
func UnmarshalCommit(b []byte) (*Commit, error) {
	fs, err := fields(b)
	if err != nil {
		return nil, err
	}
	c := &Commit{}
	for _, f := range fs {
		switch {
		case f.num == 1 && f.wire == 2:
			us, err := splitUpdates(f.data)
			if err != nil {
				return nil, err
			}
			c.Updates = append(c.Updates, us...)
		case f.num == 2 && f.wire == 0:
			c.Version = int(int32(f.value))
		case f.num == 3 && f.wire == 2:
			c.LockID = string(f.data)
		}
	}
	return c, nil
}

// MarshalSquashLock builds SquashLock{lockId(1), lockExpiration(2), commitId(3), commit(4)}.
func MarshalSquashLock(lockID string, expiration uint64, commitID string, commit []byte) []byte {
	b := appendBytes(nil, 1, []byte(lockID))
	b = appendVarint(b, 2, expiration)
	b = appendBytes(b, 3, []byte(commitID))
	if commit != nil {
		b = appendBytes(b, 4, commit)
	}
	return b
}

// SquashCommit is SquashCommit{lockId(1), commitId(2), commit(3)}.
type SquashCommit struct {
	LockID, CommitID string
	Commit           []byte // serialized Commit
}

func (s *SquashCommit) Marshal() []byte {
	b := appendBytes(nil, 1, []byte(s.LockID))
	b = appendBytes(b, 2, []byte(s.CommitID))
	return appendBytes(b, 3, s.Commit)
}

// UnmarshalSquashCommit decodes a SquashCommit.
func UnmarshalSquashCommit(b []byte) (*SquashCommit, error) {
	fs, err := fields(b)
	if err != nil {
		return nil, err
	}
	s := &SquashCommit{}
	for _, f := range fs {
		if f.wire != 2 {
			continue
		}
		switch f.num {
		case 1:
			s.LockID = string(f.data)
		case 2:
			s.CommitID = string(f.data)
		case 3:
			s.Commit = f.data
		}
	}
	return s, nil
}

// UnmarshalSquashLock decodes a SquashLock. Tests use it to play a client.
func UnmarshalSquashLock(b []byte) (lockID, commitID string, expiration uint64, commit []byte, err error) {
	fs, err := fields(b)
	if err != nil {
		return "", "", 0, nil, err
	}
	for _, f := range fs {
		switch f.num {
		case 1:
			lockID = string(f.data)
		case 2:
			expiration = f.value
		case 3:
			commitID = string(f.data)
		case 4:
			commit = f.data
		}
	}
	return
}
