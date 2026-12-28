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
