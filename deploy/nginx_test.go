package deploy

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// nginxSize parses an nginx size ("16k", "2m", "4096") into bytes.
func nginxSize(t *testing.T, v string) int64 {
	t.Helper()
	mult := int64(1)
	switch strings.ToLower(v[len(v)-1:]) {
	case "k":
		mult, v = 1<<10, v[:len(v)-1]
	case "m":
		mult, v = 1<<20, v[:len(v)-1]
	case "g":
		mult, v = 1<<30, v[:len(v)-1]
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		t.Fatalf("bad nginx size %q", v)
	}
	return n * mult
}

// nginxServers returns the server blocks of an nginx config, or of the
// nginx code blocks of a Markdown file.
func nginxServers(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if strings.HasSuffix(file, ".md") {
		var code []string
		for _, m := range regexp.MustCompile("(?s)```nginx\n(.*?)```").FindAllStringSubmatch(text, -1) {
			code = append(code, m[1])
		}
		text = strings.Join(code, "\n")
	}
	return regexp.MustCompile(`(?m)^server\s*\{`).Split(text, -1)[1:]
}

// Every example nginx server that takes file blocks must give HTTP/2 uploads
// a window of megabytes. With nginx's defaults (http2_body_preread_size 64k,
// client_body_buffer_size 16k) a 4 MiB block moves 64 KB per round trip:
// 5.4 s per block at an 80 ms round trip instead of 0.3 s
// (docs/performance.md, "Uploads").
func TestNginxExamplesKeepUploadsFast(t *testing.T) {
	directive := func(server, name string) (string, bool) {
		m := regexp.MustCompile(`(?m)^\s*` + name + `\s+([0-9]+[kKmMgG]?)\s*;`).FindStringSubmatch(server)
		if m == nil {
			return "", false
		}
		return m[1], true
	}
	checked := 0
	for _, file := range []string{"proxy/nginx.conf.example", "../docs/self-hosting.md", "proxy/customer-host.conf.template"} {
		for _, server := range nginxServers(t, file) {
			if !strings.Contains(server, "client_max_body_size 0;") {
				continue // this host takes no uploads
			}
			checked++
			if !regexp.MustCompile(`proxy_request_buffering\s+off;`).MatchString(server) {
				t.Errorf("%s: an upload server block does not set proxy_request_buffering off", file)
			}
			for _, name := range []string{"client_body_buffer_size", "http2_body_preread_size"} {
				v, ok := directive(server, name)
				if !ok {
					t.Errorf("%s: an upload server block does not set %s", file, name)
					continue
				}
				if n := nginxSize(t, v); n < 1<<20 {
					t.Errorf("%s: %s %s is under 1m; HTTP/2 uploads would crawl", file, name, v)
				}
			}
		}
	}
	if checked < 3 {
		t.Fatalf("checked %d nginx upload server blocks, want one in each example", checked)
	}
}

// Every example nginx config that terminates TLS offers the hybrid
// post-quantum key exchange X25519MLKEM768 first (docs/crypto-cnsa.md,
// "Transport"). Browsers have sent it by default since 2024.
func TestNginxExamplesOfferPostQuantumTLS(t *testing.T) {
	re := regexp.MustCompile(`(?m)^\s*ssl_ecdh_curve\s+([^;]+);`)
	for _, file := range []string{"proxy/nginx.conf.example", "../docs/self-hosting.md", "proxy/customer-host.conf.template"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "listen 443 ssl") {
			continue
		}
		m := re.FindStringSubmatch(string(b))
		if m == nil {
			t.Errorf("%s terminates TLS but sets no ssl_ecdh_curve", file)
			continue
		}
		if first := strings.Split(strings.TrimSpace(m[1]), ":")[0]; first != "X25519MLKEM768" {
			t.Errorf("%s: ssl_ecdh_curve starts with %s, want X25519MLKEM768", file, first)
		}
		if !strings.Contains(m[1], "X25519:") {
			t.Errorf("%s: ssl_ecdh_curve drops X25519, which older browsers need", file)
		}
	}
}
