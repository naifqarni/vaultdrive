// Package auditchain makes an organization's audit log tamper-evident and
// lets anyone check it.
//
// Every audit event of a tenant is linked to the one before it (the chain,
// written by internal/server/audit_chain.go as events are recorded): its
// hash covers its own fields and the previous event's hash, so editing,
// removing or reordering any event changes every hash after it. The server
// also signs the newest hash of each chain (the signed head, and from time
// to time a checkpoint kept for good) with an Ed25519 key that lives outside
// the database. Someone who can write to the database but does not hold the
// key can therefore neither change history that a signature covers nor
// rebuild the chain to hide the change.
//
// Against the operator, who holds the key, the defence is outside copies:
// an organization administrator keeps signed heads they downloaded, and a
// later chain must still pass through them. Verify checks that too.
//
// Everything in this package is pure (no database) so that the same code
// checks the chain on the server, in `vaultdrive audit verify`, and offline
// against a downloaded copy. The format is in docs/audit-integrity.md.
package auditchain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// Version names the event hash below.
	Version          = "vaultdrive-audit-v1"
	checkpointDomain = "vaultdrive audit checkpoint v1"
	pruneDomain      = "vaultdrive audit prune v1"
)

// Event is one audit event as the chain covers it, with the field names of
// the JSON export.
type Event struct {
	Seq          int64  `json:"Seq"`
	Tenant       string `json:"Tenant"`
	Time         int64  `json:"Time"`
	ActorUser    string `json:"ActorUser"`
	ActorSession string `json:"ActorSession"`
	Action       string `json:"Action"`
	Target       string `json:"Target"`
	IP           string `json:"IP"`
	RequestID    string `json:"RequestID"`
	PrevHash     string `json:"PrevHash"`
	Hash         string `json:"Hash"`
}

// Genesis is the PrevHash of a chain's first event.
const Genesis = ""

// EventHash is the hash of an event: SHA-256 over Version, the previous
// hash, seq, tenant, time and the other fields, each written as its length
// in bytes, a colon and the value, so no two different events read the
// same.
func EventHash(e Event) string {
	h := sha256.New()
	for _, f := range []string{Version, e.PrevHash, strconv.FormatInt(e.Seq, 10), e.Tenant,
		strconv.FormatInt(e.Time, 10), e.ActorUser, e.ActorSession, e.Action, e.Target, e.IP, e.RequestID} {
		h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Checkpoint is a signed statement that tenant's chain had Hash at Seq at
// Time (Unix seconds). The signed head is one.
type Checkpoint struct {
	Tenant    string `json:"Tenant"`
	Seq       int64  `json:"Seq"`
	Hash      string `json:"Hash"`
	Time      int64  `json:"Time"`
	KeyID     string `json:"KeyID"`
	Signature string `json:"Signature"` // base64 Ed25519 over CheckpointMessage
}

// CheckpointMessage is the exact text a checkpoint's signature covers.
func CheckpointMessage(tenant string, seq int64, hash string, at int64) []byte {
	return fmt.Appendf(nil, "%s\ntenant %s\nseq %d\nhash %s\ntime %d\n", checkpointDomain, tenant, seq, hash, at)
}

// Anchor is where the stored chain starts when retention has removed its
// oldest events: the seq and hash of the last removed event, signed so that
// someone without the key cannot cut history off and claim it expired.
type Anchor struct {
	Seq       int64  `json:"Seq"`
	Hash      string `json:"Hash"`
	Cutoff    int64  `json:"Cutoff"` // events before this time were due for removal
	Time      int64  `json:"Time"`
	KeyID     string `json:"KeyID"`
	Signature string `json:"Signature"`
}

// AnchorMessage is the exact text an anchor's signature covers.
func AnchorMessage(tenant string, seq int64, hash string, cutoff, at int64) []byte {
	return fmt.Appendf(nil, "%s\ntenant %s\nthrough %d\nhash %s\ncutoff %d\ntime %d\n", pruneDomain, tenant, seq, hash, cutoff, at)
}

// KeyID names a public key: the first 16 hex digits of its SHA-256.
func KeyID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

// Signer signs checkpoints and anchors.
type Signer struct {
	priv ed25519.PrivateKey
	ID   string
}

// NewSigner wraps an Ed25519 private key.
func NewSigner(priv ed25519.PrivateKey) *Signer {
	return &Signer{priv: priv, ID: KeyID(priv.Public().(ed25519.PublicKey))}
}

// Public is the signer's public key.
func (s *Signer) Public() ed25519.PublicKey { return s.priv.Public().(ed25519.PublicKey) }

// Checkpoint signs a checkpoint.
func (s *Signer) Checkpoint(tenant string, seq int64, hash string, at int64) Checkpoint {
	sig := ed25519.Sign(s.priv, CheckpointMessage(tenant, seq, hash, at))
	return Checkpoint{Tenant: tenant, Seq: seq, Hash: hash, Time: at, KeyID: s.ID, Signature: base64.StdEncoding.EncodeToString(sig)}
}

// Anchor signs an anchor.
func (s *Signer) Anchor(tenant string, seq int64, hash string, cutoff, at int64) Anchor {
	sig := ed25519.Sign(s.priv, AnchorMessage(tenant, seq, hash, cutoff, at))
	return Anchor{Seq: seq, Hash: hash, Cutoff: cutoff, Time: at, KeyID: s.ID, Signature: base64.StdEncoding.EncodeToString(sig)}
}

// Keys are the public keys a verifier trusts, by key ID.
type Keys map[string]ed25519.PublicKey

// ParseKeys reads comma-separated base64 Ed25519 public keys.
func ParseKeys(s string) (Keys, error) {
	out := Keys{}
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(part)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("audit key %q is not a base64 Ed25519 public key", part)
		}
		out[KeyID(b)] = ed25519.PublicKey(b)
	}
	return out, nil
}

func (k Keys) verify(keyID, sig string, msg []byte) error {
	pub, ok := k[keyID]
	if !ok {
		return fmt.Errorf("signed by key %s, which this verifier does not trust", keyID)
	}
	b, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || !ed25519.Verify(pub, msg, b) {
		return errors.New("signature does not verify")
	}
	return nil
}

// VerifyCheckpoint checks a checkpoint's signature.
func (k Keys) VerifyCheckpoint(c Checkpoint) error {
	if !Plain(c.Tenant) || !Plain(c.Hash) {
		return errors.New("malformed checkpoint")
	}
	return k.verify(c.KeyID, c.Signature, CheckpointMessage(c.Tenant, c.Seq, c.Hash, c.Time))
}

// VerifyAnchor checks an anchor's signature.
func (k Keys) VerifyAnchor(tenant string, a Anchor) error {
	if !Plain(tenant) || !Plain(a.Hash) {
		return errors.New("malformed anchor")
	}
	return k.verify(a.KeyID, a.Signature, AnchorMessage(tenant, a.Seq, a.Hash, a.Cutoff, a.Time))
}

// Plain reports whether a field of a signed message is one token of
// printable ASCII: the messages are lines of "name value", so a value with a
// line break could read as another message.
func Plain(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func hashEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// Verifier checks one tenant's chain an event at a time, oldest first, so
// that a long chain never has to be held in memory. Feed it with Add, then
// call Finish. Problems are collected, not returned at the first one, so
// that a report names everything that is wrong.
type Verifier struct {
	Tenant string
	Keys   Keys

	next       int64            // the seq the next event must have
	prev       string           // the hash it must link to
	want       map[int64]string // seq -> hash a checkpoint says the chain has there
	nextBefore int64
	signed     []int64 // seqs of trusted signed checkpoints
	started    bool
	anchor     *Anchor
	Problems   []string
	// Notes are facts worth showing that are not problems, such as events
	// removed by retention.
	Notes  []string
	Events int64
	// FirstBad is the number of the first event that did not check (or
	// that is missing), 0 for none.
	FirstBad int64
	// Through is the seq and hash of the last event that checked out.
	Through     int64
	ThroughHash string
}

// maxProblems bounds a report.
const maxProblems = 100

func (v *Verifier) problem(format string, args ...any) {
	if len(v.Problems) < maxProblems {
		v.Problems = append(v.Problems, fmt.Sprintf(format, args...))
	} else if len(v.Problems) == maxProblems {
		v.Problems = append(v.Problems, "more problems not listed")
	}
}

// AnchorSlack is how much later than a retention cutoff an event can have
// been sealed and still be due for removal: events are sealed seconds after
// they are written, and servers' clocks differ by less than this.
const AnchorSlack = 3600

// Start sets where the chain begins: at the genesis, or after an anchor.
// checkpoints are the signed checkpoints to hold the chain to, from the
// server or kept by the person verifying.
func (v *Verifier) Start(anchor *Anchor, checkpoints []Checkpoint) {
	v.started = true
	v.want = map[int64]string{}
	v.next, v.prev = 1, Genesis
	if anchor != nil && anchor.Seq > 0 {
		if err := v.Keys.VerifyAnchor(v.Tenant, *anchor); err != nil {
			v.problem("the record of events removed by retention (through #%d): %v", anchor.Seq, err)
		} else if anchor.Cutoff > anchor.Time {
			v.problem("the record of events removed by retention (through #%d) has a cutoff after its own time", anchor.Seq)
		}
		v.anchor = anchor
		v.next, v.prev = anchor.Seq+1, anchor.Hash
		v.Notes = append(v.Notes, fmt.Sprintf("events #1 to #%d were removed by retention at %d (those older than %d)", anchor.Seq, anchor.Time, anchor.Cutoff))
	}
	v.Through, v.ThroughHash = v.next-1, v.prev
	v.AddCheckpoints(checkpoints)
}

// Resume starts the chain after event seq with hash, without a signed
// anchor: for a start the caller has checked itself, or one it reports as
// unsigned.
func (v *Verifier) Resume(seq int64, hash string) {
	v.started = true
	v.want = map[int64]string{}
	v.next, v.prev = seq+1, hash
	v.Through, v.ThroughHash = seq, hash
}

// AddCheckpoints holds the chain to signed checkpoints. Call it after
// Start or Resume.
func (v *Verifier) AddCheckpoints(checkpoints []Checkpoint) {
	if !v.started {
		v.Start(nil, nil)
	}
	for _, c := range checkpoints {
		if c.Tenant != v.Tenant {
			v.problem("checkpoint at #%d is for another organization", c.Seq)
			continue
		}
		if err := v.Keys.VerifyCheckpoint(c); err != nil {
			v.problem("checkpoint at #%d: %v", c.Seq, err)
			continue
		}
		// A head signed at time T at #c means #c was sealed by T, and every
		// later event after T. Events are sealed seconds after they are
		// written, so if T is well after the retention cutoff, #c and the
		// events after it were not old enough to be removed.
		if v.anchor != nil && c.Seq <= v.anchor.Seq && c.Time > v.anchor.Cutoff+AnchorSlack {
			v.problem("checkpoint at #%d was signed after the retention cutoff, yet events up to #%d were removed as expired: history was cut off", c.Seq, v.anchor.Seq)
			continue
		}
		if c.Seq < v.next-1 {
			v.Notes = append(v.Notes, fmt.Sprintf("checkpoint at #%d is older than the stored log and could not be compared", c.Seq))
			continue
		}
		v.Expect(c.Seq, c.Hash, "signed checkpoints")
		v.signed = append(v.signed, c.Seq)
	}
}

// Expect holds the chain to having hash at seq, as a checkpoint does. It is
// for hashes the verifier already trusts without a signature, such as the
// heads a server noted itself. Call it after Start.
func (v *Verifier) Expect(seq int64, hash, what string) {
	if !v.started {
		v.Start(nil, nil)
	}
	if seq < v.next-1 {
		return
	}
	if old, ok := v.want[seq]; ok && !hashEqual(old, hash) {
		v.problem("%s disagree about event #%d: the history was rewritten", what, seq)
		return
	}
	v.want[seq] = hash
	if seq == v.next-1 && !hashEqual(hash, v.prev) {
		v.problem("%s at #%d do not match where the stored log starts", what, seq)
	}
}

// Add checks the next event.
func (v *Verifier) Add(e Event) {
	if !v.started {
		v.Start(nil, nil)
	}
	v.Events++
	before := len(v.Problems)
	defer func() {
		if len(v.Problems) > before && v.FirstBad == 0 {
			v.FirstBad = min(e.Seq, v.nextBefore)
		}
	}()
	v.nextBefore = v.next
	if e.Seq != v.next {
		if e.Seq > v.next {
			v.problem("events #%d to #%d are missing", v.next, e.Seq-1)
		} else {
			v.problem("event #%d appears out of order or twice", e.Seq)
		}
	}
	if !hashEqual(e.PrevHash, v.prev) {
		v.problem("event #%d does not link to the event before it", e.Seq)
	}
	if e.Tenant != v.Tenant {
		v.problem("event #%d belongs to another organization", e.Seq)
	}
	if got := EventHash(e); !hashEqual(got, e.Hash) {
		v.problem("event #%d was changed after it was recorded", e.Seq)
	}
	if w, ok := v.want[e.Seq]; ok && !hashEqual(w, e.Hash) {
		v.problem("event #%d differs from a checkpoint", e.Seq)
	}
	// Carry on from the stored hash, so that one bad event is reported
	// once rather than breaking every link after it.
	v.next, v.prev = e.Seq+1, e.Hash
	if len(v.Problems) == 0 {
		v.Through, v.ThroughHash = e.Seq, e.Hash
	}
}

// Finish checks the end of the chain against the head the server keeps and
// against the newest checkpoint: events removed from the end show here.
// headSeq < 0 skips the head check (an offline copy has no head).
func (v *Verifier) Finish(headSeq int64, headHash string) {
	if !v.started {
		v.Start(nil, nil)
	}
	last := v.next - 1
	if before := len(v.Problems); true {
		defer func() {
			if len(v.Problems) > before && v.FirstBad == 0 {
				v.FirstBad = last + 1
			}
		}()
	}
	if headSeq >= 0 && (headSeq != last || !hashEqual(headHash, v.prev)) {
		v.problem("the log ends at #%d, but the server recorded #%d as its newest event: events were removed from the end", last, headSeq)
	}
	for seq := range v.want {
		if seq > last {
			v.problem("a checkpoint covers event #%d, but the log ends at #%d: events were removed", seq, last)
		}
	}
}

// OK reports whether nothing was wrong.
func (v *Verifier) OK() bool { return len(v.Problems) == 0 }

// Attested is the newest seq a trusted checkpoint covers and that checked
// out: everything up to it cannot have been changed without the key.
func (v *Verifier) Attested() int64 {
	var best int64
	for _, seq := range v.signed {
		if seq <= v.Through && seq > best {
			best = seq
		}
	}
	return best
}
