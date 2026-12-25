package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Per-client limits (security review, finding 6).
//
// Requests to routes that need no session are limited per client address
// with a token bucket, and failed sign-ins are counted per address as well as
// per account. Every refusal is HTTP 422 with code 2028 and no Retry-After:
// clients retry a 429 after Retry-After (and Windows then blocks every request
// to the host), while a 422 ends the attempt cleanly.

const (
	// defaultAnonRate is how many requests without a session one address may
	// send per minute, with bursts of the same size.
	defaultAnonRate = 120
	// maxIPFails is how many failed sign-ins and public-link passwords one
	// address may send per loginFailWindow, whichever accounts they name.
	maxIPFails = 30
	// maxAccountFails is how many failed sign-ins an account accepts from all
	// addresses together per loginFailWindow. Each address has its own
	// allowance of maxLoginFails, so locking someone out takes failures from
	// maxAccountFails/maxLoginFails addresses.
	maxAccountFails = 100
)

// maxBuckets caps the rate-limit buckets kept in memory. A variable so tests
// can lower it.
var maxBuckets = 100000

var errRateLimited = errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many requests. Please try again later")

// DefaultTrustedProxies are the networks whose X-Forwarded-For header is
// believed when Config.TrustedProxies is nil: loopback and private networks,
// where a reverse proxy in front of the server normally sits.
var DefaultTrustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

func (s *Server) trusted(a netip.Addr) bool {
	proxies := s.cfg.TrustedProxies
	if proxies == nil {
		proxies = DefaultTrustedProxies
	}
	for _, p := range proxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// clientIP returns the address a request came from. When the peer is a
// trusted proxy, X-Forwarded-For is read from the right, skipping trusted
// proxies, so a client cannot choose its address by sending the header
// itself. IPv6 clients are grouped by /64, which one client usually holds
// whole.
func (s *Server) clientIP(r *http.Request) string {
	addr, ok := s.clientAddr(r)
	if !ok {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		return host
	}
	if addr.Is6() {
		p, _ := addr.Prefix(64)
		return p.String()
	}
	return addr.String()
}

// clientAddr is the full address of clientIP, IPv6 included, and false when
// the peer's address does not parse.
func (s *Server) clientAddr(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	addr = addr.Unmap()
	if s.trusted(addr) {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			addr = a.Unmap()
			if !s.trusted(addr) {
				break
			}
		}
	}
	return addr, true
}

type bucket struct {
	tokens float64
	at     time.Time
	// rate is the bucket's size and refill per minute: the address's
	// allowance, which a shared address multiplies.
	rate float64
}

// SharedAddress is an address, or a network of addresses, that many people
// share, such as an office's NAT or a VPN's exit (Config.SharedAddresses).
// Each address in it has People times the per-address allowances: requests
// without a session and failed sign-ins. Per-account limits are unchanged.
type SharedAddress struct {
	Prefix netip.Prefix
	People int
}

// sharedBy is how many people the request's address stands for: the People
// of the most specific SharedAddress that contains it, else 1.
func (s *Server) sharedBy(r *http.Request) int {
	if len(s.cfg.SharedAddresses) == 0 {
		return 1
	}
	addr, ok := s.clientAddr(r)
	if !ok {
		return 1
	}
	people, bits := 1, -1
	for _, sa := range s.cfg.SharedAddresses {
		if sa.Prefix.Contains(addr) && sa.Prefix.Bits() > bits && sa.People > 0 {
			people, bits = sa.People, sa.Prefix.Bits()
		}
	}
	return people
}

func (s *Server) anonRate() float64 {
	switch {
	case s.cfg.AnonRateLimit < 0:
		return 0
	case s.cfg.AnonRateLimit == 0:
		return defaultAnonRate
	}
	return float64(s.cfg.AnonRateLimit)
}

// allowAnon takes one token from the bucket of the request's address.
func (s *Server) allowAnon(r *http.Request) error {
	rate := s.anonRate()
	if rate == 0 {
		return nil
	}
	// The bucket of a shared address holds and refills its people's
	// allowances together.
	rate *= float64(s.sharedBy(r))
	ip := s.clientIP(r)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	refill := func(b *bucket) {
		b.tokens = min(b.rate, b.tokens+now.Sub(b.at).Minutes()*b.rate)
		b.at = now
	}
	b := s.buckets[ip]
	if b == nil {
		if len(s.buckets) >= maxBuckets {
			// A full bucket is the same as no bucket.
			for k, v := range s.buckets {
				if refill(v); v.tokens >= v.rate {
					delete(s.buckets, k)
				}
			}
			if len(s.buckets) >= maxBuckets {
				return errRateLimited
			}
		}
		b = &bucket{tokens: rate, at: now, rate: rate}
		s.buckets[ip] = b
	}
	b.rate = rate // the configuration may differ from when it was made
	refill(b)
	if b.tokens < 1 {
		return errRateLimited
	}
	b.tokens--
	return nil
}

// failLimit is one counter a failed attempt is charged to.
type failLimit struct {
	key string
	max int
}

// loginLimits lists the counters a sign-in attempt is checked against: the
// address, the account (or typed name) from this address, and the account
// from everywhere.
func (s *Server) loginLimits(r *http.Request, account string) []failLimit {
	ip := s.clientIP(r)
	return []failLimit{
		{"ip:" + ip, maxIPFails * s.sharedBy(r)},
		{account + "|" + ip, maxLoginFails},
		{account, maxAccountFails},
	}
}

// limited reports whether any of the counters is used up.
func (s *Server) limited(ls []failLimit) bool {
	for _, l := range ls {
		if s.blocked(l.key, l.max) {
			return true
		}
	}
	return false
}

// failedAll charges a failed attempt to every counter.
func (s *Server) failedAll(ls []failLimit) {
	for _, l := range ls {
		s.failed(l.key)
	}
}

// succeededAll clears the account counters after a correct password. The
// address counter is kept, so that an attacker cannot reset it by signing in
// to an account of their own between guesses.
func (s *Server) succeededAll(ls []failLimit) {
	for _, l := range ls {
		if !strings.HasPrefix(l.key, "ip:") {
			s.succeeded(l.key)
		}
	}
}
