package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "::1": false,
		"fc00::1": false, "fe80::1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false,
		"2001::1": false, "198.18.0.1": false, "240.0.0.1": false, "224.0.0.1": false,
		"::7f00:1": false, "::a00:1": false, "fec0::1": false, "100::1": false,
	} {
		if got := publicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicAddr(%s) = %v, want %v", addr, got, want)
		}
	}
}

// The guarded client refuses to dial a private address, and never follows
// a redirect.
func TestOutboundClientGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
	}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(context.Background(), "GET", srv.URL, nil)
	resp, err := outboundClient(publicAddr).Do(req)
	if err == nil {
		resp.Body.Close()
	}
	if !errors.Is(err, errPrivate) {
		t.Fatalf("guarded client reached a loopback server: %v", err)
	}
	resp, err = outboundClient(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("redirect was followed: %d", resp.StatusCode)
	}
}
