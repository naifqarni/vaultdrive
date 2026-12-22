package server

import (
	"strings"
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

// blocked reports whether a key has used up its limit failed attempts.
func (s *Server) blocked(key string, limit int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	fc := s.fails[key]
	if fc != nil && time.Since(fc.since) > loginFailWindow {
		delete(s.fails, key)
		return false
	}
	return fc != nil && fc.n >= limit
}

// failed records a failed attempt.
func (s *Server) failed(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fc := s.fails[key]
	if fc == nil || time.Since(fc.since) > loginFailWindow {
		if len(s.fails) >= maxFailEntries {
			for k, v := range s.fails {
				if time.Since(v.since) > loginFailWindow {
					delete(s.fails, k)
				}
			}
		}
		fc = &failCount{since: time.Now()}
		s.fails[key] = fc
	}
	fc.n++
}

// succeeded clears the failed attempts of a key.
func (s *Server) succeeded(key string) {
	s.mu.Lock()
	delete(s.fails, key)
	s.mu.Unlock()
}
