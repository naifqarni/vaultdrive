package deploy

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// The chat stack (deploy/chat) must stay closed to other Matrix servers, keep
// sign-in on the Drive account (company SSO only when turned on), encrypt
// every room, and only let Drive frame it.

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
		// Drive signs people in (POST /chat/v1/session): only its JWTs, for one audience.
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
	// Conversations is its own app: no page may frame it (clickjacking), Drive included.
	if n := strings.Count(ng, "frame-ancestors 'none'"); n < 5 || strings.Contains(ng, "frame-ancestors 'self'") {
		t.Errorf("element/nginx.conf: frame-ancestors 'none' set in %d places, want every location and nothing else", n)
	}
	// Phones get chat, not Element's "download the app" page.
	if !strings.Contains(ng, "absolute_redirect off;") {
		t.Error("element/nginx.conf: redirects name http://, which the gateway does not serve")
	}
	if !strings.Contains(ng, "location /mobile_guide { return 302 /; }") {
		t.Error("element/nginx.conf: the mobile app page is still served")
	}
	install := readChat(t, "scripts/install-element.sh")
	// The connector comes first: sign-in and keys use it.
	if !strings.Contains(install, `rm -rf "$webroot.new/mobile_guide"`) ||
		!strings.Contains(install, `<script src="vaultdrive/vaultdrive-bridge.js"></script><script src="vaultdrive/vaultdrive-signin.js"></script><script src="vaultdrive/vaultdrive-keys.js"></script>`) {
		t.Error("install-element.sh: a vaultdrive script or the mobile page change is missing")
	}
	if b := readChat(t, "element/vaultdrive/vaultdrive-bridge.js"); !strings.Contains(b, "event.origin !== DRIVE || event.source !== frame.contentWindow") ||
		!strings.Contains(b, "frame.contentWindow.postMessage(msg, DRIVE)") {
		t.Error("vaultdrive-bridge.js: the connector must hear only its own frame and post only to the Drive origin")
	}
	// The sign-in token goes back to this origin's root only: with location.pathname, a
	// path like //evil.example would send it to another site.
	if signin := readChat(t, "element/vaultdrive/vaultdrive-signin.js"); strings.Contains(signin, "location.pathname") ||
		!strings.Contains(signin, "location.replace(location.origin + '/?loginToken='") {
		t.Error("vaultdrive-signin.js: the login token must go to location.origin + '/', never to a path from the address")
	}
	if !strings.Contains(readChat(t, "element/vaultdrive/vaultdrive-signin.js"), "skip_mobile_redirect") {
		t.Error("vaultdrive-signin.js: Element's mobile redirect is not skipped")
	}
}

const chatEnv = "CHAT_HOST=chat.example.test\nDRIVE_URL=https://drive.example.test\nDB_PASSWORD=a\nREGISTRATION_SECRET=b\nMACAROON_SECRET=c\nFORM_SECRET=d\nCHAT_JWT_SECRET=chat-secret\n"

// renderChat runs deploy/chat/scripts/render.sh on an .env and returns the
// homeserver.yaml it writes, or the script's output with its error.
func renderChat(t *testing.T, env string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	envFile, out := filepath.Join(dir, "env"), filepath.Join(dir, "homeserver.yaml")
	if err := os.WriteFile(envFile, []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("sh", "chat/scripts/render.sh", envFile, out).CombinedOutput(); err != nil {
		return string(b), err
	}
	b, err := os.ReadFile(out)
	return string(b), err
}

// Every organization shares the chat server, so it asks Drive before anyone
// reaches anyone (synapse/modules/vaultdrive_reach.py): the module is loaded
// with Drive's address and the token Drive expects, the container can import
// it, and the room directory all organizations would share lists nothing.
func TestChatAsksDriveWhoMayReachWhom(t *testing.T) {
	for _, tool := range []string{"sh", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	hs, err := renderChat(t, chatEnv)
	if err != nil {
		t.Fatalf("render: %v\n%s", err, hs)
	}
	for _, want := range []string{
		"modules:\n  - module: vaultdrive_reach.VaultdriveReach\n    config:\n      drive_url: \"https://drive.example.test\"\n      token: \"" + server.ChatReachToken("chat-secret") + "\"",
		"room_list_publication_rules:\n  - action: deny",
	} {
		if !strings.Contains(hs, want) {
			t.Errorf("homeserver.yaml lacks:\n%s", want)
		}
	}
	// Drive's address inside the Docker network, when it has one.
	if hs, err := renderChat(t, chatEnv+"DRIVE_INTERNAL_URL=http://vaultdrive:8080\n"); err != nil || !strings.Contains(hs, `drive_url: "http://vaultdrive:8080"`) {
		t.Errorf("DRIVE_INTERNAL_URL is not used: %v", err)
	}
	compose := readChat(t, "compose.yaml")
	if !strings.Contains(compose, "PYTHONPATH: /modules") || !strings.Contains(compose, "./synapse/modules:/modules:ro") {
		t.Error("compose.yaml: the synapse container cannot import the module")
	}
	mod := readChat(t, "synapse/modules/vaultdrive_reach.py")
	for _, want := range []string{
		"class VaultdriveReach:", `"/chat/v1/reach"`, "user_may_invite=self.user_may_invite",
		"user_may_join_room=self.user_may_join_room", "user_may_send_3pid_invite=self.user_may_send_3pid_invite",
		// No answer from Drive is a no.
		"except Exception as e:  # Drive is down or refused: nobody new is reached",
	} {
		if !strings.Contains(mod, want) {
			t.Errorf("vaultdrive_reach.py lacks %q", want)
		}
	}
}

// Company SSO is a second way in to chat that skips Drive's checks (the admin
// bot's name, suspended or removed people, admins signed in as a member): the
// rendered homeserver.yaml has it only when OIDC_ISSUER is set, and the
// sign-in page offers it only then.
func TestChatCompanySSOIsOffByDefault(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	base := chatEnv
	render := func(env string) (string, error) { return renderChat(t, env) }

	off, err := render(base + "OIDC_ISSUER=\n")
	if err != nil {
		t.Fatalf("render without SSO: %v\n%s", err, off)
	}
	for _, not := range []string{"oidc_providers", "allow_existing_users", "\nsso:", "@OIDC", "client_secret"} {
		if strings.Contains(off, not) {
			t.Errorf("without OIDC_ISSUER the homeserver still has %q", not)
		}
	}
	// What the cut must leave in place.
	for _, want := range []string{"jwt_config:\n  enabled: true", "login_via_existing_session:\n  enabled: true", "password_config:\n  enabled: false", "enable_registration: false"} {
		if !strings.Contains(off, want) {
			t.Errorf("without OIDC_ISSUER the homeserver lost %q", want)
		}
	}

	on, err := render(base + "OIDC_ISSUER=https://sso.example.test/realms/acme\nOIDC_CLIENT_SECRET=s3cret\n")
	if err != nil {
		t.Fatalf("render with SSO: %v\n%s", err, on)
	}
	for _, want := range []string{"oidc_providers:", `issuer: "https://sso.example.test/realms/acme"`, `client_secret: "s3cret"`, "\nsso:\n  client_whitelist:"} {
		if !strings.Contains(on, want) {
			t.Errorf("with OIDC_ISSUER the homeserver lacks %q", want)
		}
	}
	if strings.Contains(on, "@OIDC") {
		t.Error("with OIDC_ISSUER a marker line is left in the homeserver")
	}
	if out, err := render(base + "OIDC_ISSUER=https://sso.example.test/realms/acme\n"); err == nil {
		t.Errorf("an issuer without a client secret rendered:\n%s", out)
	}

	if env := readChat(t, ".env.example"); !regexp.MustCompile(`(?m)^OIDC_ISSUER=$`).MatchString(env) {
		t.Error(".env.example: company SSO is not off by default")
	}
	signin := readChat(t, "element/vaultdrive/vaultdrive-signin.js")
	if !strings.Contains(signin, "const SSO = '@CHAT_SSO@' === 'on';") || !strings.Contains(signin, "(SSO && params.get('vd') === 'sso')") ||
		!strings.Contains(signin, "if (SSO) {") {
		t.Error("vaultdrive-signin.js: company SSO is offered even when it is off")
	}
	if install := readChat(t, "scripts/install-element.sh"); !strings.Contains(install, `if [ -n "${OIDC_ISSUER:-}" ]; then sso=on; else sso=off; fi`) ||
		!strings.Contains(install, `-e "s|@CHAT_SSO@|$sso|g"`) {
		t.Error("install-element.sh: the sign-in page is not told whether company SSO is on")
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
