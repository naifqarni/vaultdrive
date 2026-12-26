package deploy

import (
	"net"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The operator's admin panel speaks plain HTTP, so compose.admin.yaml must
// keep it off every network a neighbouring container is on: it listens only
// on vaultdrive's address in a network of its own (no other service joins
// it), and the host publishes it on loopback only.
func TestAdminPanelIsReachableOnlyFromTheHostLoopback(t *testing.T) {
	type endpoint struct {
		IPv4Address string `yaml:"ipv4_address"`
		GWPriority  int    `yaml:"gw_priority"`
	}
	type service struct {
		Environment map[string]string    `yaml:"environment"`
		Networks    map[string]*endpoint `yaml:"networks"`
		Ports       []string             `yaml:"ports"`
	}
	var f struct {
		Services map[string]service `yaml:"services"`
		Networks map[string]struct {
			Internal bool `yaml:"internal"`
			IPAM     struct {
				Config []struct {
					Subnet string `yaml:"subnet"`
				} `yaml:"config"`
			} `yaml:"ipam"`
		} `yaml:"networks"`
	}
	b, err := os.ReadFile("compose.admin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	// ${VAR:-default} as Compose expands it with VAR unset.
	expand := func(s string) string {
		return regexp.MustCompile(`\$\{[A-Z_]+:-([^}]*)\}`).ReplaceAllString(s, "$1")
	}

	vd, ok := f.Services["vaultdrive"]
	if !ok {
		t.Fatal("compose.admin.yaml does not configure the vaultdrive service")
	}
	addr := expand(vd.Environment["VAULTDRIVE_ADMIN_ADDR"])
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("VAULTDRIVE_ADMIN_ADDR %q: %v", addr, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.IsUnspecified() {
		t.Fatalf("VAULTDRIVE_ADMIN_ADDR %q must name one address, not all interfaces", addr)
	}

	admin := vd.Networks["admin"]
	if admin == nil {
		t.Fatal("vaultdrive is not on the admin network")
	}
	if got := expand(admin.IPv4Address); got != host {
		t.Errorf("the panel listens on %s but vaultdrive's admin-network address is %s", host, got)
	}
	// Docker publishes a container's ports on its gateway network.
	if admin.GWPriority <= 0 {
		t.Error("the admin network must be vaultdrive's gateway (gw_priority > 0), or the published port does not reach the panel")
	}
	if _, ok := vd.Networks["default"]; !ok {
		t.Error("vaultdrive must stay on the default network, where Caddy reaches it")
	}
	n, ok := f.Networks["admin"]
	if !ok || len(n.IPAM.Config) != 1 {
		t.Fatal("the admin network must be declared with one subnet")
	}
	if n.Internal {
		t.Error("an internal admin network cannot publish ports to the host")
	}
	subnet, err := netip.ParsePrefix(expand(n.IPAM.Config[0].Subnet))
	if err != nil || !subnet.Contains(ip) || !subnet.Addr().IsPrivate() {
		t.Errorf("admin subnet %q must be private and contain %s", n.IPAM.Config[0].Subnet, ip)
	}
	for name, s := range f.Services {
		if name != "vaultdrive" && s.Networks["admin"] != nil {
			t.Errorf("service %s joins the admin network", name)
		}
	}

	if len(vd.Ports) != 1 || vd.Ports[0] != "127.0.0.1:"+port+":"+port {
		t.Errorf("ports = %q, want only 127.0.0.1:%s:%s", vd.Ports, port, port)
	}

	// No other compose file publishes the panel or joins its network.
	for _, file := range []string{"compose.yaml", "compose.web.yaml", "compose.postgres.yaml", "proxy/compose.yaml"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if s := string(b); strings.Contains(s, "VAULTDRIVE_ADMIN_ADDR") || strings.Contains(s, ":"+port+"\"") {
			t.Errorf("%s configures or publishes the admin panel; keep it in compose.admin.yaml", file)
		}
	}
}
