package rts

// Fuzz tests for the Docs relay's wire format and connection tokens, which
// come straight from the network. Run one target with, for example:
//
//	go test ./internal/rts -run '^$' -fuzz '^FuzzUnmarshalClientMessage$' -fuzztime 60s

import (
	"testing"
)

func FuzzUnmarshalClientMessage(f *testing.F) {
	f.Add(MarshalClientUpdates([][]byte{MarshalDocumentUpdate([]byte("c"), 1, "a", "u")}))
	f.Add(MarshalClientEvents(&Event{}))
	f.Add([]byte{0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01})
	f.Add([]byte{0x12, 0xff, 0xff, 0xff, 0xff, 0x0f})
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = UnmarshalClientMessage(b)
	})
}

func FuzzUnmarshalServerMessage(f *testing.F) {
	f.Add(MarshalServerAcks("u"))
	f.Add(MarshalServerUpdates([][]byte{[]byte("x")}))
	f.Add(MarshalServerEvents(&Event{}))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = UnmarshalServerMessage(b)
	})
}

func FuzzUnmarshalCommit(f *testing.F) {
	f.Add((&Commit{}).Marshal())
	f.Add([]byte{0x0a, 0x00})
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := UnmarshalCommit(b)
		if err != nil {
			return
		}
		// A commit that parsed survives a round trip.
		if _, err := UnmarshalCommit(c.Marshal()); err != nil {
			t.Fatalf("re-reading a marshalled commit: %v", err)
		}
	})
}

func FuzzUnmarshalEvent(f *testing.F) {
	f.Add((&Event{}).Marshal())
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = UnmarshalEvent(b)
		_, _ = UpdateUUID(b)
	})
}

func FuzzVerifyToken(f *testing.F) {
	secret := []byte("fuzz secret")
	valid := SignToken(secret, Claims{})
	f.Add(valid)
	f.Add(valid + "x")
	f.Add("a.b.c")
	f.Add("")
	f.Fuzz(func(t *testing.T, token string) {
		c, err := VerifyToken(secret, token)
		if err == nil && c == nil {
			t.Fatal("no claims and no error")
		}
	})
}
