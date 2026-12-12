package kt

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// vrfFixture holds proofs the server made, checked with the web client's own
// verification code (testdata/vrf_client.mjs, run with
// `node testdata/vrf_client.mjs testdata/vrf.json` after `npm i @noble/ed25519@1.7.5`).
// UPDATE_VRF_FIXTURE=1 writes it again.
type vrfFixture struct {
	Seed, Public string
	Vectors      []struct{ Alpha, Proof, Output string }
}

func TestVRFMatchesClient(t *testing.T) {
	const path = "testdata/vrf.json"
	if os.Getenv("UPDATE_VRF_FIXTURE") == "1" {
		seed := bytes.Repeat([]byte{7}, 32)
		k, err := NewVRFKey(seed)
		if err != nil {
			t.Fatal(err)
		}
		fx := vrfFixture{Seed: hex.EncodeToString(seed), Public: hex.EncodeToString(k.Public())}
		for _, a := range []string{"alice@example.test", "bob@example.test", "", "a.very.long.address+tag@sub.example.org"} {
			p, o, err := k.Prove([]byte(a))
			if err != nil {
				t.Fatal(err)
			}
			fx.Vectors = append(fx.Vectors, struct{ Alpha, Proof, Output string }{a, hex.EncodeToString(p), hex.EncodeToString(o)})
		}
		b, _ := json.MarshalIndent(fx, "", "  ")
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fx vrfFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	seed, _ := hex.DecodeString(fx.Seed)
	k, err := NewVRFKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(k.Public()) != fx.Public {
		t.Fatal("public key differs from the fixture")
	}
	for _, v := range fx.Vectors {
		p, o, err := k.Prove([]byte(v.Alpha))
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(p) != v.Proof || hex.EncodeToString(o) != v.Output {
			t.Fatalf("%q: proof or output differs from the one the client verified", v.Alpha)
		}
		out, err := Verify(k.Public(), []byte(v.Alpha), p)
		if err != nil || !bytes.Equal(out, o) {
			t.Fatalf("%q: own verification: %v", v.Alpha, err)
		}
		bad := append([]byte(nil), p...)
		bad[40] ^= 1
		if _, err := Verify(k.Public(), []byte(v.Alpha), bad); err == nil {
			t.Fatalf("%q: a tampered proof verified", v.Alpha)
		}
		if _, err := Verify(k.Public(), []byte(v.Alpha+"x"), p); err == nil {
			t.Fatalf("%q: a proof verified for another input", v.Alpha)
		}
	}
}

func TestDecodePointRejectsNonCanonical(t *testing.T) {
	p := make([]byte, 32)
	copy(p, fieldP[:]) // y = p
	if _, err := decodePoint(p); err == nil {
		t.Fatal("y = p decoded")
	}
	one := make([]byte, 32)
	one[0] = 1 // y = 1, the identity
	if _, err := decodePoint(one); err != nil {
		t.Fatalf("identity: %v", err)
	}
}
