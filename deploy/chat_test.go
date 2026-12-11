package deploy

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The chat stack (deploy/chat) must stay closed to other Matrix servers, keep
// sign-in on Keycloak only, encrypt every room, and only let Drive frame it.

func readChat(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("chat/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestChatHomeserverIsolated(t *testing.T) {
	hs := readChat(t, "synapse/homeserver.yaml.in")
	for _, want := range []string{
		"federation_domain_whitelist: []",
		"trusted_key_servers: []",
		"allow_public_rooms_over_federation: false",
		"enable_registration: false",
		"password_config:\n  enabled: false",
		"encryption_enabled_by_default_for_room_type: all",
		"- names: [client]",
		// Drive signs people in (POST /drive/v2/chat/session): only its JWTs, for one audience.
		"jwt_config:\n  enabled: true",
		"algorithm: HS256",
		"issuer: vaultdrive",
		"audiences: [vaultdrive-chat]",
		"login_via_existing_session:\n  enabled: true",
		// Each organization finds only its own people (chat_org.go joins them to its rooms).
		"search_all_users: false",
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("homeserver.yaml.in: missing %q", want)
		}
	}
	if regexp.MustCompile(`names:\s*\[[^\]]*federation`).MatchString(hs) {
		t.Error("homeserver.yaml.in: a listener serves federation")
	}
}

func TestChatGatewayBlocksFederation(t *testing.T) {
	gw := readChat(t, "gateway/chat.conf.template")
	for _, path := range []string{"/_matrix/federation", "/_matrix/key", "/.well-known/matrix/server"} {
		if !regexp.MustCompile(`location \^~ ` + regexp.QuoteMeta(path) + ` \{ return 404; \}`).MatchString(gw) {
			t.Errorf("gateway: %s is not answered with 404", path)
		}
	}
	if !strings.Contains(gw, "location ~ ^/(_matrix|_synapse/client)") {
		t.Error("gateway: the client API does not reach Synapse")
	}
	if !strings.Contains(gw, "location /_synapse { return 404; }") {
		t.Error("gateway: /_synapse (the admin API) is not closed")
	}
}

func TestChatElementConfig(t *testing.T) {
	var cfg map[string]any
	if err := json.Unmarshal([]byte(readChat(t, "element/config.json.in")), &cfg); err != nil {
		t.Fatalf("config.json.in: %v", err)
	}
	if cfg["default_federate"] != false || cfg["disable_custom_urls"] != true || cfg["disable_guests"] != true {
		t.Error("config.json.in: federation, custom servers or guests are on")
	}
	defaults, _ := cfg["setting_defaults"].(map[string]any)
	if defaults["UIFeature.registration"] != false {
		t.Error("config.json.in: Element offers registration")
	}
	ng := readChat(t, "element/nginx.conf")
	if n := strings.Count(ng, "frame-ancestors 'self' @DRIVE_URL@"); n < 5 {
		t.Errorf("element/nginx.conf: frame-ancestors set in %d places, want every location", n)
	}
	// Phones get chat, not Element's "download the app" page.
	if !strings.Contains(ng, "absolute_redirect off;") {
		t.Error("element/nginx.conf: redirects name http://, which the gateway does not serve")
	}
	if !strings.Contains(ng, "location /mobile_guide { return 302 /; }") {
		t.Error("element/nginx.conf: the mobile app page is still served")
	}
	install := readChat(t, "scripts/install-element.sh")
	if !strings.Contains(install, `rm -rf "$webroot.new/mobile_guide"`) || !strings.Contains(install, "vaultdrive/vaultdrive-signin.js") ||
		!strings.Contains(install, "vaultdrive/vaultdrive-theme.js") || !strings.Contains(install, "vaultdrive/vaultdrive-notify.js") ||
		!strings.Contains(install, "vaultdrive/vaultdrive-share.js") {
		t.Error("install-element.sh: a vaultdrive script or the mobile page change is missing")
	}
	if !strings.Contains(readChat(t, "element/vaultdrive/vaultdrive-signin.js"), "skip_mobile_redirect") {
		t.Error("vaultdrive-signin.js: Element's mobile redirect is not skipped")
	}
}

// The chat and Keycloak backup scripts (docs/backup-drill.md) must not read
// the script's own stdin through docker exec, or a script piped in over ssh stops
// after the database dump without an error.
func TestBackupScriptsKeepStdin(t *testing.T) {
	for _, name := range []string{"chat/scripts/backup.sh", "chat/scripts/restore.sh", "keycloak/backup.sh", "keycloak/restore.sh"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.HasPrefix(s, "#!/bin/sh\n") || !strings.Contains(s, "set -eu") {
			t.Errorf("%s: want a POSIX sh script with set -eu", name)
		}
		for _, line := range strings.Split(s, "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "#") || !strings.Contains(l, "docker ") || !strings.Contains(l, " exec ") || strings.Contains(l, "()") {
				continue
			}
			if !strings.Contains(l, "<") {
				t.Errorf("%s: %q reads stdin; give it < /dev/null or the input file", name, l)
			}
		}
	}
	b := readChat(t, "scripts/backup.sh")
	for _, want := range []string{"pg_dump", "data.tar", "chat.env", "SHA256SUMS"} {
		if !strings.Contains(b, want) {
			t.Errorf("backup.sh does not write %s", want)
		}
	}
	// A test restore must never fall back to the live Keycloak database.
	if r := readFile(t, "keycloak/restore.sh"); !strings.Contains(r, "${KC_DB_CONTAINER:?") {
		t.Error("keycloak/restore.sh must require KC_DB_CONTAINER, with no default")
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
