package rts

import (
	"bytes"
	"testing"
)

// The expected bytes follow the field numbers of docs-proto's generated code,
// written out by hand.
func TestWireLayout(t *testing.T) {
	// ServerMessage{type=2, acksMessage(4){acks(1): MessageAck{uuid(1)="u"}}}
	if got, want := MarshalServerAcks("u"), []byte{0x08, 0x02, 0x22, 0x05, 0x0a, 0x03, 0x0a, 0x01, 'u'}; !bytes.Equal(got, want) {
		t.Fatalf("acks: % x, want % x", got, want)
	}
	// ServerMessage{type=0 (default, omitted on the wire by protoc but harmless), documentUpdatesMessage(2){updates(1){documentUpdates(1)}}}
	du := []byte{0x0a, 0x01, 0xff}
	if got, want := MarshalServerUpdates([][]byte{du}), []byte{0x08, 0x00, 0x12, 0x07, 0x0a, 0x05, 0x0a, 0x03, 0x0a, 0x01, 0xff}; !bytes.Equal(got, want) {
		t.Fatalf("updates: % x, want % x", got, want)
	}
	// ClientMessage{documentUpdatesMessage(2){updates(2){documentUpdates(1)}}}
	m, err := UnmarshalClientMessage([]byte{0x12, 0x07, 0x12, 0x05, 0x0a, 0x03, 0x0a, 0x01, 0xff})
	if err != nil || len(m.Updates) != 1 || !bytes.Equal(m.Updates[0], du) {
		t.Fatalf("client updates: %v %v", m, err)
	}
	// Event{type=15, content="{}", version=1}
	ev := (&Event{Type: 15, Content: []byte("{}"), Version: 1}).Marshal()
	if want := []byte{0x08, 0x0f, 0x12, 0x02, '{', '}', 0x18, 0x01}; !bytes.Equal(ev, want) {
		t.Fatalf("event: % x", ev)
	}
	if _, err := UnmarshalClientMessage([]byte{0x12, 0x09, 0x00}); err == nil {
		t.Fatal("a truncated message decoded")
	}
}

func TestCommitRoundTrip(t *testing.T) {
	u1 := MarshalDocumentUpdate([]byte("ciphertext"), 42, "a@b", "id-1")
	if id, err := UpdateUUID(u1); err != nil || id != "id-1" {
		t.Fatalf("uuid: %q %v", id, err)
	}
	c, err := UnmarshalCommit((&Commit{Updates: [][]byte{u1, u1}, Version: 1, LockID: "l"}).Marshal())
	if err != nil || len(c.Updates) != 2 || !bytes.Equal(c.Updates[1], u1) || c.LockID != "l" || c.Version != 1 {
		t.Fatalf("commit: %+v %v", c, err)
	}
}

func TestToken(t *testing.T) {
	secret := []byte("secret")
	tok := SignToken(secret, Claims{VolumeID: "v", LinkID: "l", Permissions: 6})
	c, err := VerifyToken(secret, tok)
	if err != nil || c.LinkID != "l" || !c.CanWrite() {
		t.Fatalf("verify: %+v %v", c, err)
	}
	if _, err := VerifyToken([]byte("other"), tok); err == nil {
		t.Fatal("a token signed with another key verified")
	}
	if _, err := VerifyToken(secret, SignToken(secret, Claims{Expires: 1})); err == nil {
		t.Fatal("an expired token verified")
	}
}
