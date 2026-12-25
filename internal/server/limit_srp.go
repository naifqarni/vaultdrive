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

// failTable holds the failed-attempt counters, in a map with a queue in the
// order they were made (security review 2026-12-25, F5). Counters expire in
// that order, so each new counter drops the expired ones at the front of the
// queue: every counter is queued once and dropped once, constant time per
// insert on average, rather than a scan of the whole map under the server's
// lock once it is large. The queue, and so the map, holds at most
// maxFailEntries counters; past that the oldest is dropped, which takes
// failures from hundreds of addresses within loginFailWindow (each stops
// at maxIPFails). Its own lock keeps it off the server's.
type failTable struct {
	mu   sync.Mutex
	m    map[string]*failCount
	q    []failRef
	head int
}

type failRef struct {
	key string
	fc  *failCount
}

func newFailTable() *failTable { return &failTable{m: map[string]*failCount{}} }

// prune drops the counters at the front of the queue that expired, were
// removed, or are past the cap.
func (t *failTable) prune(now time.Time) {
	for t.head < len(t.q) {
		r := t.q[t.head]
		live := t.m[r.key] == r.fc
		if live && now.Sub(r.fc.since) <= loginFailWindow && len(t.q)-t.head < maxFailEntries {
			break
		}
		if live {
			delete(t.m, r.key)
		}
		t.q[t.head] = failRef{}
		t.head++
	}
	if t.head > 64 && t.head*2 >= len(t.q) {
		t.q = append([]failRef(nil), t.q[t.head:]...)
		t.head = 0
	}
}

// blocked reports whether a key has used up its limit failed attempts.
func (s *Server) blocked(key string, limit int) bool {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	fc := t.m[key]
	if fc != nil && time.Since(fc.since) > loginFailWindow {
		delete(t.m, key)
		return false
	}
	return fc != nil && fc.n >= limit
}

// failed records a failed attempt.
func (s *Server) failed(key string) {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	fc := t.m[key]
	if fc == nil || now.Sub(fc.since) > loginFailWindow {
		t.prune(now)
		fc = &failCount{since: now}
		t.m[key] = fc
		t.q = append(t.q, failRef{key, fc})
	}
	fc.n++
}

// reserve counts an attempt as failed before it is checked, unless key has
// used up its limit already: it reports false then, and counts nothing.
// Checking and counting are one step, so parallel attempts cannot all pass
// the check before any of them is counted; an attempt that could not be
// checked gives its reservation back (unreserve), and a correct one clears
// the key (succeeded).
func (s *Server) reserve(key string, limit int) bool {
	t := s.fails
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	fc := t.m[key]
	if fc == nil || now.Sub(fc.since) > loginFailWindow {
		t.prune(now)
		fc = &failCount{since: now}
		t.m[key] = fc
		t.q = append(t.q, failRef{key, fc})
	}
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
