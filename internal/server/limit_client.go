package server

import (
	"container/list"
	"context"
	"hash/maphash"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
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

// maxBuckets caps the anonymous rate-limit buckets kept in memory; past it
// the least recently used are dropped (anonTable). A variable so tests can
// lower it.
var maxBuckets = 100000

var errRateLimited = errf(http.StatusUnprocessableEntity, codeTooManyAttempts, "Too many requests. Please try again later")

// DefaultTrustedProxies are the networks whose X-Forwarded-For header is
// believed when Config.TrustedProxies and Config.TrustedProxyHosts are both
// unset: loopback only, for a proxy on the same machine. A proxy elsewhere,
// such as one in another container, must be named (-trusted-proxies): a
// client on a private network must not be able to name its own address by
// sending the header (security review 2026-12-25, F4).
var DefaultTrustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

// PrivateNetworks are the private (RFC 1918) and unique local (RFC 4193)
// networks, which -trusted-proxies spells "private". The previous default.
var PrivateNetworks = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

// proxiesNamed reports whether the operator listed the trusted proxies,
// rather than leaving the loopback default.
func (s *Server) proxiesNamed() bool {
	return s.cfg.TrustedProxies != nil || len(s.cfg.TrustedProxyHosts) > 0
}

func (s *Server) trusted(a netip.Addr) bool {
	proxies := s.cfg.TrustedProxies
	if !s.proxiesNamed() {
		proxies = DefaultTrustedProxies
	}
	for _, p := range proxies {
		if p.Contains(a) {
			return true
		}
	}
	return s.proxyHosts != nil && s.proxyHosts.contains(a)
}

// lookupProxyHost resolves a trusted proxy's host name. A variable so tests
// can replace it.
var lookupProxyHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

const (
	// proxyHostsTTL is how long the addresses of trusted proxy host names
	// are kept.
	proxyHostsTTL = 30 * time.Second
	// proxyHostsRetry is how soon after a lookup a peer that is not one of
	// the addresses makes another: a proxy container that was recreated has
	// a new address.
	proxyHostsRetry = 2 * time.Second
	// proxyHostsKeep is how long a name that no longer resolves keeps the
	// addresses it last resolved to.
	proxyHostsKeep = 10 * proxyHostsTTL
)

// proxyHosts holds the addresses of the trusted proxies named by host name
// (Config.TrustedProxyHosts), such as the Caddy container in compose, whose
// address Docker assigns. They are looked up again every proxyHostsTTL, and
// sooner when a peer is not one of them, in the background: a request never
// waits for DNS but the first.
type proxyHosts struct {
	names []string
	mu    sync.Mutex
	// byName holds each name's addresses from its last lookup that
	// succeeded, okAt when that was; addrs is all of them, once each.
	byName map[string][]netip.Addr
	okAt   map[string]time.Time
	addrs  []netip.Addr
	at     time.Time // last lookup started; zero before the first
	busy   bool
}

// newProxyHosts resolves the names once before the server takes requests,
// so the first requests are not taken for the proxy's own.
func newProxyHosts(names []string) *proxyHosts {
	if len(names) == 0 {
		return nil
	}
	p := &proxyHosts{names: names, byName: map[string][]netip.Addr{}, okAt: map[string]time.Time{}, at: time.Now()}
	p.lookup()
	return p
}

func (p *proxyHosts) contains(a netip.Addr) bool {
	p.mu.Lock()
	if p.at.IsZero() {
		p.at = time.Now()
		p.mu.Unlock()
		p.lookup()
		p.mu.Lock()
	}
	found := slices.Contains(p.addrs, a)
	age := time.Since(p.at)
	if !p.busy && (age > proxyHostsTTL || (!found && age > proxyHostsRetry)) {
		p.busy, p.at = true, time.Now()
		go p.lookup()
	}
	p.mu.Unlock()
	return found
}

// lookup resolves every name. A name that does not resolve keeps the
// addresses of its last lookup that did, for proxyHostsKeep: the proxy may
// be restarting. Past that they are dropped, so an address Docker has since
// given to another container is not believed for ever.
func (p *proxyHosts) lookup() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	found := map[string][]netip.Addr{}
	for _, n := range p.names {
		as, err := lookupProxyHost(ctx, n)
		if err != nil {
			continue
		}
		var addrs []netip.Addr
		for _, a := range as {
			if a = a.Unmap(); !slices.Contains(addrs, a) {
				addrs = append(addrs, a)
			}
		}
		found[n] = addrs
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy = false
	if p.byName == nil {
		p.byName, p.okAt = map[string][]netip.Addr{}, map[string]time.Time{}
	}
	now := time.Now()
	var all []netip.Addr
	for _, n := range p.names {
		if as, ok := found[n]; ok {
			p.byName[n], p.okAt[n] = as, now
		} else if now.Sub(p.okAt[n]) > proxyHostsKeep {
			delete(p.byName, n)
			delete(p.okAt, n)
		}
		for _, a := range p.byName[n] {
			if !slices.Contains(all, a) {
				all = append(all, a)
			}
		}
	}
	p.addrs = all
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
	return forwardedAddr(r, addr.Unmap(), s.trusted), true
}

// forwardedAddr is the client address behind peer: the last address in
// X-Forwarded-For that is not a trusted proxy's, when peer is one.
func forwardedAddr(r *http.Request, peer netip.Addr, trusted func(netip.Addr) bool) netip.Addr {
	addr := peer
	if trusted(addr) {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			addr = a.Unmap()
			if !trusted(addr) {
				break
			}
		}
	}
	return addr
}

type bucket struct {
	tokens float64
	at     time.Time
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
	// IPv6 clients are counted by /64 (clientIP), so an entry covers the
	// whole /64 it falls in: otherwise the /64's shared bucket and failure
	// counter would take the raised allowance from some of its addresses
	// and not others.
	in := func(p netip.Prefix) bool { return p.Contains(addr) }
	if addr.Is6() {
		net64, _ := addr.Prefix(64)
		in = func(p netip.Prefix) bool { return p.Overlaps(net64) }
	}
	people, bits := 1, -1
	for _, sa := range s.cfg.SharedAddresses {
		if in(sa.Prefix) && sa.Prefix.Bits() > bits && sa.People > 0 {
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
	if !s.anon.take(s.clientIP(r), rate, time.Now()) {
		return errRateLimited
	}
	return nil
}

// anonShards is how many locks the anonymous buckets are spread over.
const anonShards = 64

// anonTable holds the anonymous rate-limit buckets, at most maxBuckets of
// them (security review 2026-12-25, F5). Each shard keeps its buckets in
// least-recently-used order and, when full, drops the one used longest ago
// to make room: that bucket has refilled the most, and a full bucket is the
// same as none. So filling the table, such as from many IPv6 /64s, costs the
// clients evicted at worst a fresh allowance, and never refuses a new client
// because of others. Shards are picked by a hash with a random seed, so a
// client cannot aim at one.
type anonTable struct {
	seed  maphash.Seed
	per   int // buckets per shard
	shard [anonShards]anonShard
}

type anonShard struct {
	mu  sync.Mutex
	m   map[string]*list.Element // of *anonBucket
	lru list.List                // most recently used first
}

type anonBucket struct {
	key string
	bucket
}

func newAnonTable(capacity int) *anonTable {
	t := &anonTable{seed: maphash.MakeSeed(), per: max(1, capacity/anonShards)}
	for i := range t.shard {
		t.shard[i].m = map[string]*list.Element{}
	}
	return t
}

func (t *anonTable) shardOf(key string) *anonShard {
	return &t.shard[maphash.String(t.seed, key)%anonShards]
}

// take takes one token from key's bucket, which holds rate tokens and
// refills at rate per minute.
func (t *anonTable) take(key string, rate float64, now time.Time) bool {
	sh := t.shardOf(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	var b *anonBucket
	if e := sh.m[key]; e != nil {
		sh.lru.MoveToFront(e)
		b = e.Value.(*anonBucket)
		b.tokens = min(rate, b.tokens+now.Sub(b.at).Minutes()*rate)
		b.at = now
	} else {
		if sh.lru.Len() >= t.per {
			old := sh.lru.Back()
			sh.lru.Remove(old)
			delete(sh.m, old.Value.(*anonBucket).key)
		}
		b = &anonBucket{key: key, bucket: bucket{tokens: rate, at: now}}
		sh.m[key] = sh.lru.PushFront(b)
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// exhausted reports whether key's bucket has no token left, without taking
// one or making a bucket.
func (t *anonTable) exhausted(key string, rate float64, now time.Time) bool {
	sh := t.shardOf(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	e := sh.m[key]
	if e == nil {
		return false
	}
	b := e.Value.(*anonBucket)
	return b.tokens+now.Sub(b.at).Minutes()*rate < 1
}

// size is how many buckets are kept.
func (t *anonTable) size() int {
	n := 0
	for i := range t.shard {
		t.shard[i].mu.Lock()
		n += t.shard[i].lru.Len()
		t.shard[i].mu.Unlock()
	}
	return n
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
		s.failed(l.key, l.max)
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
