package server

import "testing"

func TestClientDescription(t *testing.T) {
	for _, tc := range []struct{ app, ua, want string }{
		{"web-account@5.0.1", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36 Edg/120.0",
			"Vault Account for web, Edge on Windows"},
		{"", "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15", "Safari on macOS"},
		{"", "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0", "Firefox on Linux"},
		{"", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1", "Safari on iOS"},
		{"weird\r\nBcc: x", "Go-http-client/1.1", "weird Bcc: x"},
		{"", "", "unknown"},
	} {
		if got := clientDescription("Vault", tc.app, tc.ua); got != tc.want {
			t.Errorf("clientDescription(%q, %q) = %q, want %q", tc.app, tc.ua, got, tc.want)
		}
	}
}
