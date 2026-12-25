package server

import (
	"strings"
	"sync"
	"time"
)

// Pending SRP challenges and failed-attempt counters are kept in memory.
// Both maps are filled by unauthenticated requests, so they are bounded.

// maxPendingSRP caps the SRP challenges waiting for a proof. A challenge
// lives srpSessionTTL; past the cap, new challenges are refused until old
// ones expire. Variables, not constants, so tests can lower them.
var (
	maxPendingSRP  = 50000
	maxFailEntries = 50000
)

// errBusy is a sign-in limit, so it answers 422/2028 rather than 429: an
// automatic retry cannot help and a 429 makes Windows pause every request to
// the host (docs/server-behavior.md 4.6).
var errBusy = errf(422, codeTooManyAttempts, "Too many sign-in attempts in progress. Please try again later")

// putSRP stores a new SRP challenge.
func (s *Server) putSRP(id string, sess *srpSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.srp) >= maxPendingSRP || now.Sub(s.srpPruned) > time.Minute {
		for k, v := range s.srp {
			if v.expires.Before(now) {
				delete(s.srp, k)
			}
		}
		s.srpPruned = now
	}
	if len(s.srp) >= maxPendingSRP {
		return errBusy
	}
	s.srp[id] = sess
	return nil
}

// takeSRP removes and returns an SRP challenge; each can be answered once.
func (s *Server) takeSRP(id string) *srpSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.srp[id]
	delete(s.srp, id)
	return sess
}

// loginFailKey names the counter a sign-in attempt counts against. Attempts
// on an existing account count against the account, whichever of its names,
// spellings or addresses was typed; others against the normalised name.
func loginFailKey(sess *srpSession, username string) string {
	if sess != nil && sess.user != "" {
		return "user:" + sess.user
	}
	return "name:" + strings.ToLower(strings.TrimSpace(username))
}

// failTable holds the failed-attempt counters, in a map with queues in the
// order they were made (security review 2026-12-25, F5). Counters expire in
// that order, so each new counter drops the expired ones at the front of the
// queues: every counter is queued once and dropped once, constant time per
// insert on average, rather than a scan of the whole map under the server's
// lock once it is large. The map holds at most maxFailEntries counters. Its
// own lock keeps it off the server's.
//
// Past the cap only a counter of one address or of one typed name
// (evictableFailKey) that has not reached its limit is dropped to make room,
// the oldest first. An account's, a link's or a global counter is never
// dropped, nor a counter at its limit: otherwise anyone with enough addresses
// (an IPv6 /64 each) could flush the table and reset the password, second
// factor or code guesses of an account they attack. When nothing can be
// dropped, a new counter is refused and its key counts as limited until
// room is made, by expiry or by a counter being cleared.
type failTable struct {
	mu sync.Mutex
	m  map[string]*failCount
	// ev holds the counters that may be dropped for room; held the ones of
	// ev found at their limit when room was needed; prot the others.
	ev, held, prot failQueue
}

type failQueue struct {
	q    []failRef
	head int
}

type failRef struct {
	key string
	fc  *failCount
}

func newFailTable() *failTable { return &failTable{m: map[string]*failCount{}} }

// evictableFailKey reports whether key counts the attempts of one client
// address or of one typed, unchecked name, the counters an attacker can make
// as many of as they have addresses. Every other key (an account's: user:,
// 2fa-user:, mnemonic-user:, forkcode:, verifyrecovery:, urlkeys-user:,
// invitemail-user:; a link's: url:, linkcode:, linkcode-url:; an address
// that was sent a code: emailsend:, emailcode:, invitemail-to:; the
// operator's: admin-all, admin-name:; and the global emailsend-all) is kept
// until it expires. A key not listed here is kept: a new kind of counter is
// safe by default.
func evictableFailKey(key string) bool {
	if strings.Contains(key, "|") { // an account or name from one address (loginLimits)
		return true
	}
	prefix, _, ok := strings.Cut(key, ":")
	if !ok {
		return false
	}
	switch prefix {
	case "ip", "name", "mnemonic", "forgotuser":
		return true
	}
	return strings.HasSuffix(prefix, "-ip")
}

func (t *failTable) live(r failRef) bool { return t.m[r.key] == r.fc }

func (q *failQueue) push(t *failTable, r failRef) {
	// Counters cleared or expired out of order leave dead entries behind;
	// they are compacted away once they outnumber the live ones, so the queue
	// stays within a small multiple of the map.
	if n := len(q.q) - q.head; n >= 64 && n >= 2*len(t.m) {
		kept := make([]failRef, 0, len(t.m)+1)
		for _, e := range q.q[q.head:] {
			if t.live(e) {
				kept = append(kept, e)
			}
		}
		q.q, q.head = kept, 0
	}
	q.q = append(q.q, r)
}

func (q *failQueue) pop() {
	q.q[q.head] = failRef{}
	q.head++
	if q.head > 64 && q.head*2 >= len(q.q) {
		q.q = append([]failRef(nil), q.q[q.head:]...)
		q.head = 0
	}
}

// expire drops the counters at the front of q that expired or were removed.
func (t *failTable) expire(q *failQueue, now time.Time) {
	for q.head < len(q.q) {
		r := q.q[q.head]
		live := t.live(r)
		if live && now.Sub(r.fc.since) <= loginFailWindow {
			return
		}
		if live {
			delete(t.m, r.key)
		}
		q.pop()
	}
}

// room reports whether a new counter fits, after dropping the expired ones
// and, if evict is set and the map is full, the oldest droppable one.
func (t *failTable) room(now time.Time, evict bool) bool {
	t.expire(&t.prot, now)
	t.expire(&t.held, now)
	t.expire(&t.ev, now)
	if len(t.m) < maxFailEntries {
		return true
	}
	for t.ev.head < len(t.ev.q) {
		r := t.ev.q[t.ev.head]
		if !t.live(r) {
			t.ev.pop()
			continue
		}
		if r.fc.n >= r.fc.limit {
			// At its limit: kept until it expires. It moves once, so a full
			// table costs no scan.
			t.held.push(t, r)
			t.ev.pop()
			continue
		}
		if evict {
			delete(t.m, r.key)
			t.ev.pop()
		}
		return true
	}
	return false
}

// counter returns key's live counter, or nil.
func (t *failTable) counter(key string, now time.Time) *failCount {
	fc := t.m[key]
	if fc != nil && now.Sub(fc.since) > loginFailWindow {
		delete(t.m, key)
		return nil
	}
	return fc
}

// add makes a counter for key, or returns nil when there is no room.
func (t *failTable) add(key string, limit int, now time.Time) *failCount {
	if !t.room(now, true) {
		return nil
	}
	fc := &failCount{since: now, limit: limit}
	t.m[key] = fc
	if evictableFailKey(key) {
		t.ev.push(t, failRef{key, fc})
	} else {
		t.prot.push(t, failRef{key, fc})
	}
	return fc
}

// blocked reports whether a key has used up its limit failed attempts. A key
// with no counter is blocked when the table is full and no counter could be
// made for it.
func (s *Server) blocked(key string, limit int) bool {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	fc := t.counter(key, now)
	if fc == nil {
		return !t.room(now, false)
	}
	fc.limit = max(fc.limit, limit)
	return fc.n >= limit
}

// failed records a failed attempt against a key whose limit is limit. With
// no room for a new counter nothing is recorded, and blocked reports the key
// as limited.
func (s *Server) failed(key string, limit int) {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	fc := t.counter(key, now)
	if fc == nil {
		if fc = t.add(key, limit, now); fc == nil {
			return
		}
	}
	fc.limit = max(fc.limit, limit)
	fc.n++
}

// reserve counts an attempt as failed before it is checked, unless key has
// used up its limit already (or no counter can be made for it): it reports
// false then, and counts nothing. Checking and counting are one step, so
// parallel attempts cannot all pass the check before any of them is counted;
// an attempt that could not be checked gives its reservation back
// (unreserve), and a correct one clears the key (succeeded).
func (s *Server) reserve(key string, limit int) bool {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	fc := t.counter(key, now)
	if fc == nil {
		if fc = t.add(key, limit, now); fc == nil {
			return false
		}
	}
	fc.limit = max(fc.limit, limit)
	if fc.n >= limit {
		return false
	}
	fc.n++
	return true
}

// unreserve takes back a reservation of an attempt that was not checked.
func (s *Server) unreserve(key string) {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	if fc := t.m[key]; fc != nil && fc.n > 0 {
		fc.n--
	}
}

// succeeded clears the failed attempts of a key.
func (s *Server) succeeded(key string) {
	s.fails.mu.Lock()
	delete(s.fails.m, key)
	s.fails.mu.Unlock()
}
