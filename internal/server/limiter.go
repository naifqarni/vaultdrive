package server

import (
	"hash/maphash"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Per-session rate limit (docs/architecture.md, section 8).
//
// Every signed-in request takes a token from its session's bucket. The
// limit is high enough that only a runaway client reaches it; such a client
// gets 429 with Retry-After, which the web and Android clients honour. The
// buckets are sharded so that busy nodes do not serialise on one lock, and
// each shard is bounded.

const (
	defaultSessionRate = 1200 // requests per minute per session
	// defaultTenantRate is per tenant and node: 25 sessions of one
	// organization at their own limit, or a few hundred at a normal pace.
	defaultTenantRate = 30000
	limiterShards     = 64
	maxShardBuckets   = 4096
)

type limiter struct {
	rate  float64 // tokens per second
	burst float64
	seed  maphash.Seed
	shard [limiterShards]struct {
		mu      sync.Mutex
		buckets map[string]*bucket
	}
}

func newLimiter(perMinute int) *limiter {
	l := &limiter{rate: float64(perMinute) / 60, burst: float64(perMinute) / 2, seed: maphash.MakeSeed()}
	for i := range l.shard {
		l.shard[i].buckets = map[string]*bucket{}
	}
	return l
}

// take takes one token for key. When none is left it returns how long until
// one is.
func (l *limiter) take(key string, now time.Time) (bool, time.Duration) {
	sh := &l.shard[maphash.String(l.seed, key)%limiterShards]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	b := sh.buckets[key]
	if b == nil {
		if len(sh.buckets) >= maxShardBuckets {
			// Drop the buckets that have refilled: a full bucket is the
			// same as none.
			for k, v := range sh.buckets {
				if v.tokens+now.Sub(v.at).Seconds()*l.rate >= l.burst {
					delete(sh.buckets, k)
				}
			}
		}
		if len(sh.buckets) >= maxShardBuckets {
			return true, 0 // never refuse a client because of others
		}
		b = &bucket{tokens: l.burst, at: now}
		sh.buckets[key] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	}
	b.tokens--
	return true, 0
}

// allowSession charges a signed-in request to its session.
func (s *Server) allowSession(c *ctx) error {
	if s.sessionLimiter == nil || c.uid == "" {
		return nil
	}
	ok, wait := s.sessionLimiter.take(c.uid, time.Now())
	if ok {
		return nil
	}
	s.m.rateLimited.With("session").Inc()
	c.w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	return errf(http.StatusTooManyRequests, codeTooManyAttempts, "Too many requests. Please try again later")
}

// allowTenant charges a signed-in request to its tenant, so one
// organization's runaway sync clients cannot starve the others.
func (s *Server) allowTenant(c *ctx) error {
	if s.tenantLimiter == nil || c.tenantID == "" {
		return nil
	}
	ok, wait := s.tenantLimiter.take(c.tenantID, time.Now())
	if ok {
		return nil
	}
	s.m.rateLimited.With("tenant").Inc()
	c.w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	return errf(http.StatusTooManyRequests, codeTooManyAttempts, "Too many requests. Please try again later")
}
