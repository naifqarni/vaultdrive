package server

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Outbound requests to addresses someone other than the operator chose
// (calendars subscribed by URL, organizations' identity providers) go
// through outboundClient(publicAddr), so they can't be pointed at the
// server's own network (SSRF).

// outboundClient makes an HTTP client that, with a guard, only dials
// addresses the guard allows. It never follows redirects and uses no proxy,
// so the check sees the real destination.
func outboundClient(guard func(netip.Addr) bool) *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	if guard != nil {
		// Checked on the address actually dialled, so a name that resolves
		// to a public address and then to a private one gets nowhere.
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !guard(ap.Addr().Unmap()) {
				return errPrivate
			}
			return nil
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // the address check must see the real destination
	tr.DialContext = dialer.DialContext
	return &http.Client{
		Transport: tr,
		Timeout:   0, // each request carries the caller's context
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var (
	errPrivate     = errors.New("not a public address")
	errPrivateAddr = errf(http.StatusUnprocessableEntity, codeNotAllowed, "That address is on a private network, which this server does not reach")
)

var cgnatRange = netip.MustParsePrefix("100.64.0.0/10")

// specialRanges look public but can lead inside on some networks: NAT64,
// 6to4 and Teredo (which embed an IPv4 address), IETF protocol
// assignments, benchmarking and reserved space.
var specialRanges = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv4-compatible addresses (::a.b.c.d, deprecated) reach the IPv4
	// address on hosts with an automatic tunnel; site-local (deprecated) and
	// the discard prefix are no public destinations either.
	netip.MustParsePrefix("::/96"), netip.MustParsePrefix("fec0::/10"), netip.MustParsePrefix("100::/64"),
}

// publicAddr reports whether a is a public unicast address.
func publicAddr(a netip.Addr) bool {
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || cgnatRange.Contains(a) {
		return false
	}
	for _, p := range specialRanges {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// lanAddr allows private networks, for an operator who lets people reach
// servers on the LAN, but never this machine, link-local addresses (cloud
// metadata among them), multicast or unspecified ones.
func lanAddr(a netip.Addr) bool {
	if !a.IsValid() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range lanRefused {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// lanRefused are refused even where private networks are allowed: the
// ranges that embed another address (specialRanges), "this network"
// (0.0.0.0/8) and the cloud metadata addresses that are not link-local.
var lanRefused = append([]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.100.100.200/32"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
}, specialRanges...)
