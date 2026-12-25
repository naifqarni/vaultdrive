package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func xffRequest(peer, xff string) *http.Request {
	r := httptest.NewRequest("GET", "/core/v4/auth/modulus", nil)
	r.RemoteAddr = peer
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	return r
}

// F4: by default only a proxy on loopback is believed. A client on a
// private network (a VPN, an office LAN) that sends X-Forwarded-For itself
// is known by its own address, so it cannot pass an organization's network
// allow-list or pick the address its actions are audited under.
func TestTrustedProxiesDefaultLoopbackOnly(t *testing.T) {
	s := &Server{}
	for _, tc := range []struct{ peer, xff, want string }{
		{"10.30.0.7:4000", "10.20.0.5", "10.30.0.7"},
		{"192.168.1.9:4000", "198.51.100.1", "192.168.1.9"},
		{"172.18.0.3:4000", "198.51.100.1", "172.18.0.3"},
		{"[fd00::1]:4000", "198.51.100.1", "fd00::/64"},
		// A proxy on the same machine is still believed.
		{"127.0.0.1:4000", "198.51.100.1", "198.51.100.1"},
		{"[::1]:4000", "10.30.0.7, 198.51.100.1", "198.51.100.1"},
	} {
		if got := s.clientIP(xffRequest(tc.peer, tc.xff)); got != tc.want {
			t.Errorf("peer %s, X-Forwarded-For %q: client %s, want %s", tc.peer, tc.xff, got, tc.want)
		}
	}
	// Named private networks are believed, as before.
	s = &Server{cfg: Config{TrustedProxies: PrivateNetworks}}
	if got := s.clientIP(xffRequest("10.30.0.7:4000", "203.0.113.5")); got != "203.0.113.5" {
		t.Fatalf("named private networks: %s", got)
	}
	// A named list replaces the default: loopback is no longer believed.
	if got := s.clientIP(xffRequest("127.0.0.1:4000", "203.0.113.5")); got != "127.0.0.1" {
		t.Fatalf("loopback with a named list: %s", got)
	}
}

// A proxy named by host name (the Caddy container) is believed at the
// addresses its name resolves to, and only there; a new address after the
// container is recreated is picked up.
func TestTrustedProxyHosts(t *testing.T) {
	var addr atomic.Value
	addr.Store(netip.MustParseAddr("172.18.0.3"))
	var lookups atomic.Int32
	old := lookupProxyHost
	lookupProxyHost = func(_ context.Context, host string) ([]netip.Addr, error) {
		lookups.Add(1)
		if host != "caddy" {
			return nil, errors.New("no such host")
		}
		return []netip.Addr{addr.Load().(netip.Addr)}, nil
	}
	t.Cleanup(func() { lookupProxyHost = old })

	s := &Server{cfg: Config{TrustedProxyHosts: []string{"caddy"}}}
	s.proxyHosts = newProxyHosts(s.cfg.TrustedProxyHosts)
	if got := s.clientIP(xffRequest("172.18.0.3:4000", "203.0.113.5")); got != "203.0.113.5" {
		t.Fatalf("through the proxy: %s", got)
	}
	// Another container on the same network, or the gateway of a
	// published port, is not the proxy.
	if got := s.clientIP(xffRequest("172.18.0.1:4000", "203.0.113.5")); got != "172.18.0.1" {
		t.Fatalf("another peer: %s", got)
	}
	if got := s.clientIP(xffRequest("127.0.0.1:4000", "203.0.113.5")); got != "127.0.0.1" {
		t.Fatalf("loopback: %s", got)
	}
	// The proxy comes back with a new address.
	addr.Store(netip.MustParseAddr("172.18.0.9"))
	s.proxyHosts.mu.Lock()
	s.proxyHosts.at = time.Now().Add(-time.Minute)
	s.proxyHosts.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for s.clientIP(xffRequest("172.18.0.9:4000", "203.0.113.5")) != "203.0.113.5" {
		if time.Now().After(deadline) {
			t.Fatal("the new address was never believed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.clientIP(xffRequest("172.18.0.3:4000", "203.0.113.5")); got != "172.18.0.3" {
		t.Fatalf("the old address is still believed: %s", got)
	}
	// The admin listener does not use this list: it believes the header
	// only from VAULTDRIVE_ADMIN_TRUSTED_PROXIES (64e719e).
	a := &adminAPI{s: s}
	if got := a.clientIP(xffRequest("172.18.0.9:4000", "203.0.113.5")); got != "172.18.0.9" {
		t.Fatalf("admin through the API's named proxy: %s", got)
	}
	if got := a.clientIP(xffRequest("172.18.0.1:4000", "203.0.113.5")); got != "172.18.0.1" {
		t.Fatalf("admin from the gateway: %s", got)
	}
}

// The names are resolved before the first request; a name that stops
// resolving keeps its own last addresses, once, for proxyHostsKeep, rather
// than the whole list being appended again on every lookup (review of
// 327e8dd).
func TestTrustedProxyHostsFailedLookup(t *testing.T) {
	var down atomic.Bool
	old := lookupProxyHost
	lookupProxyHost = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch {
		case host == "caddy" && down.Load():
			return nil, errors.New("no such host")
		case host == "caddy":
			return []netip.Addr{netip.MustParseAddr("172.18.0.3"), netip.MustParseAddr("::ffff:172.18.0.3")}, nil
		case host == "web":
			return []netip.Addr{netip.MustParseAddr("172.18.0.4")}, nil
		}
		return nil, errors.New("no such host")
	}
	t.Cleanup(func() { lookupProxyHost = old })
	p := newProxyHosts([]string{"caddy", "web"})
	addrs := func() []netip.Addr {
		p.mu.Lock()
		defer p.mu.Unlock()
		return slices.Clone(p.addrs)
	}
	want := []netip.Addr{netip.MustParseAddr("172.18.0.3"), netip.MustParseAddr("172.18.0.4")}
	if got := addrs(); !slices.Equal(got, want) {
		t.Fatalf("at start: %v, want %v", got, want)
	}
	down.Store(true)
	for range 20 {
		p.lookup()
	}
	if got := addrs(); !slices.Equal(got, want) {
		t.Fatalf("after failed lookups: %v, want %v", got, want)
	}
	p.mu.Lock()
	p.okAt["caddy"] = time.Now().Add(-proxyHostsKeep - time.Second)
	p.mu.Unlock()
	p.lookup()
	if got := addrs(); !slices.Equal(got, want[1:]) {
		t.Fatalf("after %v unresolved: %v, want %v", proxyHostsKeep, got, want[1:])
	}
}

// F5: the failed-attempt counters stay bounded however many keys fail, the
// expired ones are dropped as new ones come, and a live counter keeps
// counting.
func TestFailTableBounded(t *testing.T) {
	old := maxFailEntries
	maxFailEntries = 100
	t.Cleanup(func() { maxFailEntries = old })
	s := &Server{fails: newFailTable()}
	for i := range 5000 {
		s.failed(fmt.Sprintf("name:%d", i), maxLoginFails)
	}
	if n := len(s.fails.m); n > maxFailEntries {
		t.Fatalf("%d counters kept, cap %d", n, maxFailEntries)
	}
	if n := len(s.fails.ev.q) - s.fails.ev.head; n > 2*maxFailEntries+64 {
		t.Fatalf("%d queued, cap %d", n, maxFailEntries)
	}
	for range 5 {
		s.failed("ip:198.51.100.1", 5)
	}
	if !s.blocked("ip:198.51.100.1", 5) || s.blocked("ip:198.51.100.1", 6) {
		t.Fatal("a live counter does not count")
	}
	s.succeeded("ip:198.51.100.1")
	if s.blocked("ip:198.51.100.1", 1) {
		t.Fatal("a cleared counter still blocks")
	}
	// Expired counters go first, without a scan: make every counter old.
	s.fails.mu.Lock()
	for _, fc := range s.fails.m {
		fc.since = time.Now().Add(-2 * loginFailWindow)
	}
	s.fails.mu.Unlock()
	s.failed("name:new", maxLoginFails)
	if n := len(s.fails.m); n != 1 {
		t.Fatalf("%d counters after expiry, want 1", n)
	}
}

// An attacker with many addresses cannot flush the fail table to reset the
// counters of an account they attack (security review, 4b4eb6d): account,
// link and global counters, and counters at their limit, are never dropped
// for room; only an address's or a typed name's are, and the table stays
// bounded.
func TestFailTableFlushKeepsVictimBlocked(t *testing.T) {
	old := maxFailEntries
	maxFailEntries = 200
	t.Cleanup(func() { maxFailEntries = old })
	s := &Server{fails: newFailTable()}
	victims := []failLimit{
		{"user:victim", maxAccountFails},
		{"2fa-user:victim", maxTwoFactorAccountFails},
		{"emailcode:victim@example.com", maxEmailCodeTries},
		{"admin-all", adminFailsTotal},
		{"emailsend-all", maxEmailCodeSendsAll},
		{"mnemonic-user:victim", maxAccountFails},
		{"forkcode:victim", maxCodeGuesses},
	}
	for _, v := range victims {
		for range v.max {
			s.failed(v.key, v.max)
		}
		if !s.blocked(v.key, v.max) {
			t.Fatalf("%s not blocked after %d failures", v.key, v.max)
		}
	}
	// A locked per-address counter is kept too.
	for range maxIPFails {
		s.failed("ip:198.51.100.7", maxIPFails)
	}
	// The flush: thousands of fresh addresses and names, one failure each.
	for i := range 20 * maxFailEntries {
		ip, name := fmt.Sprintf("2001:db8:%x::", i), fmt.Sprintf("name:x%d", i)
		s.failedAll([]failLimit{{"ip:" + ip, maxIPFails}, {name + "|" + ip, maxLoginFails}, {name, maxAccountFails}})
	}
	for _, v := range victims {
		if !s.blocked(v.key, v.max) {
			t.Errorf("%s was flushed out of the fail table", v.key)
		}
		if s.reserve(v.key, v.max) {
			t.Errorf("%s accepts another attempt after the flush", v.key)
		}
	}
	if !s.blocked("ip:198.51.100.7", maxIPFails) {
		t.Error("a locked address was flushed out of the fail table")
	}
	s.fails.mu.Lock()
	n := len(s.fails.m)
	queued := len(s.fails.ev.q) - s.fails.ev.head + len(s.fails.held.q) - s.fails.held.head + len(s.fails.prot.q) - s.fails.prot.head
	s.fails.mu.Unlock()
	if n > maxFailEntries {
		t.Fatalf("%d counters kept, cap %d", n, maxFailEntries)
	}
	if queued > 3*maxFailEntries+3*64 {
		t.Fatalf("%d queued for %d counters", queued, n)
	}
}

// When every counter is protected or at its limit, a new one is refused and
// its key counts as limited, rather than one being dropped.
func TestFailTableFullOfLockedRefuses(t *testing.T) {
	old := maxFailEntries
	maxFailEntries = 50
	t.Cleanup(func() { maxFailEntries = old })
	s := &Server{fails: newFailTable()}
	for i := range maxFailEntries {
		s.failed(fmt.Sprintf("user:u%d", i), maxAccountFails)
	}
	if !s.blocked("ip:203.0.113.1", maxIPFails) {
		t.Fatal("a new counter is not refused in a table full of account counters")
	}
	if s.reserve("ip:203.0.113.1", maxIPFails) {
		t.Fatal("reserve passes with no room for its counter")
	}
	s.failed("ip:203.0.113.1", maxIPFails)
	s.fails.mu.Lock()
	n := len(s.fails.m)
	s.fails.mu.Unlock()
	if n != maxFailEntries {
		t.Fatalf("%d counters, want %d", n, maxFailEntries)
	}
	// Clearing one makes room again.
	s.succeeded("user:u0")
	if s.blocked("ip:203.0.113.1", maxIPFails) {
		t.Fatal("still refused with room")
	}
}

func TestEvictableFailKeys(t *testing.T) {
	for _, k := range []string{"ip:1.2.3.4", "name:bob", "user:u1|1.2.3.4", "url:t|1.2.3.4", "mnemonic:bob",
		"forgotuser:a@b.c", "admin-ip:1.2.3.4", "emailsend-ip:1.2.3.4", "forgotuser-ip:1.2.3.4", "urlkeys-ip:1.2.3.4",
		"linkcode-ip:1.2.3.4", "linkverify-ip:1.2.3.4"} {
		if !evictableFailKey(k) {
			t.Errorf("%s is not evictable", k)
		}
	}
	for _, k := range []string{"user:u1", "2fa-user:u1", "mnemonic-user:u1", "forkcode:u1", "verifyrecovery:u1",
		"urlkeys-user:u1", "invitemail-user:u1", "invitemail-to:a@b.c", "url:t", "linkcode:l:a@b.c", "linkcode-url:l",
		"emailsend:a@b.c", "emailcode:a@b.c", "admin-all", "admin-name:root", "emailsend-all", "unknown:x"} {
		if evictableFailKey(k) {
			t.Errorf("%s is evictable", k)
		}
	}
}

// F5: the anonymous buckets stay bounded, and the bucket dropped to make
// room is the one used longest ago.
func TestAnonTableEvictsOldest(t *testing.T) {
	tb := newAnonTable(anonShards * 4)
	now := time.Unix(1000, 0)
	for i := range 10000 {
		tb.take(fmt.Sprintf("10.0.%d.%d", i>>8, i&255), 2, now)
	}
	if n := tb.size(); n > anonShards*4 {
		t.Fatalf("%d buckets kept", n)
	}
	// A key used up now is limited...
	tb.take("a", 2, now)
	tb.take("a", 2, now)
	if tb.take("a", 2, now) || !tb.exhausted("a", 2, now) {
		t.Fatal("over the limit")
	}
	// ...and, once refilled, is the same as no bucket.
	if !tb.take("a", 2, now.Add(time.Minute)) {
		t.Fatal("no refill")
	}
}
