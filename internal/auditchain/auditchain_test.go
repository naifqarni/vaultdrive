package auditchain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
)

func testSigner(t *testing.T) *Signer {
	t.Helper()
	seed := sha256.Sum256([]byte("test key"))
	return NewSigner(ed25519.NewKeyFromSeed(seed[:]))
}

func chain(tenant string, n int) []Event {
	var out []Event
	prev := Genesis
	for i := 1; i <= n; i++ {
		e := Event{Seq: int64(i), Tenant: tenant, PrevHash: prev, Time: int64(1000 + i), ActorUser: "u", ActorSession: "s",
			Action: "member.create", Target: "id=x", IP: "192.0.2.1", RequestID: "r"}
		e.Hash = EventHash(e)
		prev = e.Hash
		out = append(out, e)
	}
	return out
}

func run(s *Signer, tenant string, evs []Event, anchor *Anchor, cps []Checkpoint, headSeq int64, headHash string) *Verifier {
	v := &Verifier{Tenant: tenant, Keys: Keys{s.ID: s.Public()}}
	v.Start(anchor, cps)
	for _, e := range evs {
		v.Add(e)
	}
	v.Finish(headSeq, headHash)
	return v
}

// The encoding is fixed: other verifiers depend on it
// (docs/audit-integrity.md). It changes only with a new version.
func TestEncodingIsStable(t *testing.T) {
	F := func(x string) string { return strconv.Itoa(len(x)) + ":" + x }
	e := chain("t1", 1)[0]
	h := sha256.Sum256([]byte(F("vaultdrive-audit-v1") + F("") + F("1") + F("t1") + F("1001") + F("u") + F("s") +
		F("member.create") + F("id=x") + F("192.0.2.1") + F("r")))
	if e.Hash != hex.EncodeToString(h[:]) {
		t.Fatal("event encoding changed")
	}
	if string(CheckpointMessage("t1", 3, "ab", 9)) != "vaultdrive audit checkpoint v1\ntenant t1\nseq 3\nhash ab\ntime 9\n" {
		t.Fatalf("checkpoint message: %q", CheckpointMessage("t1", 3, "ab", 9))
	}
	if string(AnchorMessage("t1", 3, "ab", 7, 9)) != "vaultdrive audit prune v1\ntenant t1\nthrough 3\nhash ab\ncutoff 7\ntime 9\n" {
		t.Fatal("anchor message")
	}
}

// Moving bytes between fields changes the hash: fields are length-prefixed.
func TestFieldsAreUnambiguous(t *testing.T) {
	a := Event{Seq: 1, Action: "ab", Target: "c"}
	b := Event{Seq: 1, Action: "a", Target: "bc"}
	if EventHash(a) == EventHash(b) {
		t.Fatal("ambiguous encoding")
	}
	c := a
	c.Tenant = "u"
	if EventHash(a) == EventHash(c) {
		t.Fatal("the tenant is not covered")
	}
}

func TestVerifier(t *testing.T) {
	s := testSigner(t)
	evs := chain("t", 5)
	last := evs[4]
	head := s.Checkpoint("t", last.Seq, last.Hash, 2000)
	mid := s.Checkpoint("t", 3, evs[2].Hash, 1500)

	if v := run(s, "t", evs, nil, []Checkpoint{mid, head}, 5, last.Hash); !v.OK() || v.Attested() != 5 || v.Through != 5 || v.Events != 5 {
		t.Fatalf("clean chain: %v", v.Problems)
	}
	if v := run(s, "t", nil, nil, nil, 0, Genesis); !v.OK() {
		t.Fatalf("empty chain: %v", v.Problems)
	}
	// Add without Start, Finish without either.
	v := &Verifier{Tenant: "t", Keys: Keys{}}
	v.Add(evs[0])
	v.Finish(-1, "")
	if !v.OK() {
		t.Fatalf("lazy start: %v", v.Problems)
	}
	(&Verifier{Tenant: "t"}).Finish(-1, "")

	expect := func(name string, v *Verifier, want string) {
		t.Helper()
		if v.OK() || !strings.Contains(strings.Join(v.Problems, "; "), want) {
			t.Fatalf("%s: want %q, got %v", name, want, v.Problems)
		}
	}
	edited := append([]Event(nil), evs...)
	edited[1].Action = "member.delete"
	expect("edited", run(s, "t", edited, nil, []Checkpoint{head}, 5, last.Hash), "#2 was changed")

	expect("deleted", run(s, "t", append(append([]Event(nil), evs[:2]...), evs[3:]...), nil, []Checkpoint{head}, 5, last.Hash), "#3 to #3 are missing")
	expect("truncated", run(s, "t", evs[:4], nil, []Checkpoint{head}, 4, evs[3].Hash), "covers event #5")
	expect("head moved", run(s, "t", evs[:4], nil, nil, 5, last.Hash), "removed from the end")
	expect("duplicate", run(s, "t", append(append([]Event(nil), evs...), evs[4]), nil, nil, 5, last.Hash), "out of order or twice")

	relinked := append([]Event(nil), evs...)
	relinked[2].PrevHash = strings.Repeat("0", 64)
	relinked[2].Hash = EventHash(relinked[2])
	expect("relinked", run(s, "t", relinked, nil, nil, 5, last.Hash), "does not link")

	// A chain rebuilt consistently after an edit still differs from the
	// checkpoint signed before.
	rebuilt := chain("t", 5)
	rebuilt[0].Target = "id=forged"
	prev := Genesis
	for i := range rebuilt {
		rebuilt[i].PrevHash = prev
		rebuilt[i].Hash = EventHash(rebuilt[i])
		prev = rebuilt[i].Hash
	}
	expect("rebuilt", run(s, "t", rebuilt, nil, []Checkpoint{mid}, 5, prev), "differs from a checkpoint")
	forged := s.Checkpoint("t", 5, prev, 3000)
	expect("two heads", run(s, "t", rebuilt, nil, []Checkpoint{head, forged}, 5, prev), "disagree")

	bad := head
	bad.Signature = base64.StdEncoding.EncodeToString(make([]byte, 64))
	expect("bad signature", run(s, "t", evs, nil, []Checkpoint{bad}, 5, last.Hash), "signature does not verify")
	bad.Signature = "%%%"
	expect("garbage signature", run(s, "t", evs, nil, []Checkpoint{bad}, 5, last.Hash), "signature does not verify")
	other := head
	other.KeyID = "0000"
	expect("unknown key", run(s, "t", evs, nil, []Checkpoint{other}, 5, last.Hash), "does not trust")
	foreign := s.Checkpoint("u", 5, last.Hash, 2000)
	moved := append([]Event(nil), evs...)
	moved[0].Tenant = "u"
	moved[0].Hash = EventHash(moved[0])
	expect("event of another tenant", run(s, "t", moved, nil, nil, 5, last.Hash), "belongs to another organization")
	if v := run(s, "t", edited, nil, nil, 5, last.Hash); v.FirstBad != 2 {
		t.Fatalf("first bad: %d", v.FirstBad)
	}
	if v := run(s, "t", evs[:4], nil, nil, 5, last.Hash); v.FirstBad != 5 {
		t.Fatalf("first bad at the end: %d", v.FirstBad)
	}
	expect("other tenant", run(s, "t", evs, nil, []Checkpoint{foreign}, 5, last.Hash), "another organization")

	// After retention: the chain starts at a signed anchor.
	anchor := s.Anchor("t", 2, evs[1].Hash, 1500, 1600)
	if v := run(s, "t", evs[2:], &anchor, []Checkpoint{s.Checkpoint("t", 1, evs[0].Hash, 1), s.Checkpoint("t", 2, evs[1].Hash, 1), head}, 5, last.Hash); !v.OK() || v.Through != 5 {
		t.Fatalf("anchored chain: %v", v.Problems)
	}
	expect("anchor at a different hash", run(s, "t", evs[2:], &anchor, []Checkpoint{s.Checkpoint("t", 2, evs[0].Hash, 1)}, 5, last.Hash), "do not match where the stored log starts")
	// A head signed well after the cutoff, below the anchor: the events
	// after it cannot all have expired.
	late := s.Checkpoint("t", 1, evs[0].Hash, 1500+AnchorSlack+1)
	atAnchor := s.Checkpoint("t", 2, evs[1].Hash, 1500+AnchorSlack+1)
	expect("late head at the anchor", run(s, "t", evs[2:], &anchor, []Checkpoint{atAnchor}, 5, last.Hash), "history was cut off")
	expect("anchor past a late checkpoint", run(s, "t", evs[2:], &anchor, []Checkpoint{late}, 5, last.Hash), "history was cut off")
	v = run(s, "t", evs[2:], &anchor, []Checkpoint{s.Checkpoint("t", 1, evs[0].Hash, 1400)}, 5, last.Hash)
	v.Expect(1, "ignored: below the anchor", "notes")
	if !v.OK() || len(v.Notes) != 2 {
		t.Fatalf("early checkpoint below the anchor: %v %v", v.Problems, v.Notes)
	}
	backwards := s.Anchor("t", 2, evs[1].Hash, 1700, 1600)
	expect("cutoff after the anchor's time", run(s, "t", evs[2:], &backwards, nil, 5, last.Hash), "cutoff after its own time")

	// Trusted but unsigned expectations (the server's own notes).
	v = &Verifier{Tenant: "t", Keys: Keys{s.ID: s.Public()}}
	v.Expect(3, evs[2].Hash, "notes")
	v.Expect(3, evs[2].Hash, "notes")
	for _, e := range evs {
		v.Add(e)
	}
	v.Finish(5, last.Hash)
	if !v.OK() || v.Attested() != 0 {
		t.Fatalf("expectations: %v, attested %d", v.Problems, v.Attested())
	}
	v = &Verifier{Tenant: "t", Keys: Keys{}}
	v.Start(nil, nil)
	v.Expect(3, evs[2].Hash, "notes")
	v.Expect(3, evs[1].Hash, "notes")
	v.Expect(7, evs[1].Hash, "notes")
	for _, e := range evs {
		v.Add(e)
	}
	v.Finish(5, last.Hash)
	expect("conflicting expectations", v, "notes disagree")
	expect("expectation past the end", v, "covers event #7")

	forgedAnchor := anchor
	forgedAnchor.Seq = 3
	expect("forged anchor", run(s, "t", evs[3:], &forgedAnchor, nil, 5, last.Hash), "removed by retention")

	// Reports stay bounded.
	var many []Event
	for i := range 300 {
		many = append(many, Event{Seq: int64(i + 1), Tenant: "t"})
	}
	if v := run(s, "t", many, nil, nil, -1, ""); len(v.Problems) != maxProblems+1 {
		t.Fatalf("%d problems", len(v.Problems))
	}
}

func TestParseKeys(t *testing.T) {
	s := testSigner(t)
	pub := base64.StdEncoding.EncodeToString(s.Public())
	k, err := ParseKeys(" " + pub + " ,, ")
	if err != nil || k[s.ID] == nil || len(k) != 1 {
		t.Fatalf("keys: %v %v", k, err)
	}
	for _, bad := range []string{"x", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := ParseKeys(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if KeyID(s.Public()) != s.ID || len(s.ID) != 16 {
		t.Fatal("key id")
	}
}

func TestResume(t *testing.T) {
	s := testSigner(t)
	evs := chain("t", 5)
	v := &Verifier{Tenant: "t", Keys: Keys{s.ID: s.Public()}}
	v.Resume(2, evs[1].Hash)
	v.AddCheckpoints([]Checkpoint{s.Checkpoint("t", 5, evs[4].Hash, 2000)})
	for _, e := range evs[2:] {
		v.Add(e)
	}
	v.Finish(5, evs[4].Hash)
	if !v.OK() || v.Attested() != 5 || v.Events != 3 {
		t.Fatalf("resumed: %v", v.Problems)
	}
	// A wrong start shows at the first event.
	v = &Verifier{Tenant: "t"}
	v.Resume(2, evs[0].Hash)
	v.Add(evs[2])
	if v.OK() || v.FirstBad != 3 {
		t.Fatalf("wrong start: %v %d", v.Problems, v.FirstBad)
	}
	// Checkpoints without a start begin at the genesis.
	v = &Verifier{Tenant: "t", Keys: Keys{s.ID: s.Public()}}
	v.AddCheckpoints([]Checkpoint{s.Checkpoint("t", 1, evs[0].Hash, 2000)})
	v.Add(evs[0])
	v.Finish(1, evs[0].Hash)
	if !v.OK() || v.Attested() != 1 {
		t.Fatalf("lazy checkpoints: %v", v.Problems)
	}
}

// A field with a line break or space could make one signed message read as
// another; such checkpoints and anchors never verify.
func TestMalformedFieldsRefused(t *testing.T) {
	s := testSigner(t)
	k := Keys{s.ID: s.Public()}
	for _, c := range []Checkpoint{
		s.Checkpoint("t\nseq 1", 2, "ab", 3),
		s.Checkpoint("t", 2, "a b", 3),
		s.Checkpoint("", 2, "ab", 3),
		s.Checkpoint("t", 2, "", 3),
		s.Checkpoint("t", 2, "ab\x7f", 3),
		s.Checkpoint("t\u00a0", 2, "ab", 3),
		s.Checkpoint("t\u3000x", 2, "ab", 3),
	} {
		if k.VerifyCheckpoint(c) == nil {
			t.Fatalf("%q verified", c.Tenant+"|"+c.Hash)
		}
	}
	a := s.Anchor("t", 2, "a\nb", 0, 3)
	if k.VerifyAnchor("t", a) == nil || k.VerifyAnchor("t x", s.Anchor("t x", 2, "ab", 0, 3)) == nil {
		t.Fatal("malformed anchor verified")
	}
	if k.VerifyCheckpoint(s.Checkpoint("t", 2, "ab", 3)) != nil {
		t.Fatal("a plain checkpoint does not verify")
	}
}
