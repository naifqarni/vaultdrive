package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
	// The admin listener believes the header from a named proxy only.
	a := &adminAPI{s: s}
	if got := a.clientIP(xffRequest("172.18.0.9:4000", "203.0.113.5")); got != "203.0.113.5" {
		t.Fatalf("admin through the named proxy: %s", got)
	}
	if got := a.clientIP(xffRequest("172.18.0.1:4000", "203.0.113.5")); got != "172.18.0.1" {
		t.Fatalf("admin from the gateway: %s", got)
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
		s.failed(fmt.Sprintf("name:%d", i))
	}
	if n := len(s.fails.m); n > maxFailEntries {
		t.Fatalf("%d counters kept, cap %d", n, maxFailEntries)
	}
	if n := len(s.fails.q) - s.fails.head; n > maxFailEntries {
		t.Fatalf("%d queued, cap %d", n, maxFailEntries)
	}
	for range 5 {
		s.failed("ip:198.51.100.1")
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
	s.failed("name:new")
	if n := len(s.fails.m); n != 1 {
		t.Fatalf("%d counters after expiry, want 1", n)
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
