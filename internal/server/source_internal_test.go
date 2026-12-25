package server

import "testing"

func TestSourceRef(t *testing.T) {
	for _, tc := range []struct{ commit, version, want string }{
		{"", "v1.2.3", "v1.2.3"},
		{"", "main-94fb87a", "94fb87a"},
		{"", "94fb87a", "94fb87a"},
		{"", "pr-12+0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567"},
		{"94fb87a1c2d3", "main-0000000", "94fb87a1c2d3"},
		{"not-a-sha", "v2.0.0", "v2.0.0"},
		{"", "dev", "dev"},
		{"", "", ""},
	} {
		if got := sourceRef(tc.commit, tc.version); got != tc.want {
			t.Errorf("sourceRef(%q, %q) = %q, want %q", tc.commit, tc.version, got, tc.want)
		}
	}
	if got := sourceURL("", sourceRef("", "main-94fb87a")); got != "https://github.com/naifqarni/vaultdrive/tree/94fb87a" {
		t.Errorf("got %q", got)
	}
	if got := sourceURL("", sourceRef("", "dev")); got != "https://github.com/naifqarni/vaultdrive/tree/main" {
		t.Errorf("got %q", got)
	}
}
