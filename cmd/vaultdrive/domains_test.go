package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// "domains list" reads the web addresses on the server itself, with
// operator accounts present (which turn the shared admin token off), and
// the certificate script issues from it without any credential.
func TestDomainsListForCertificates(t *testing.T) {
	data := t.TempDir()
	st, err := openStore(data, testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.AddOperator(st, "alice", "root"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO organizations(id,name,created,max_space,max_members) VALUES('o1','Medna',1,0,0)`,
		`INSERT INTO organizations(id,name,created,max_space,max_members) VALUES('o2','Waiting',1,0,0)`,
		`INSERT INTO org_domains(org_id,domain,verified,checked,check_error,created) VALUES('o1','medna.example.test',1,1,'',1)`,
		`INSERT INTO org_domains(org_id,domain,verified,checked,check_error,created) VALUES('o2','wait.example.test',0,1,'no DNS',1)`,
	} {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()

	var out bytes.Buffer
	if err := domainsList([]string{"-data", data, "-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct{ Domains []server.DomainEntry }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Domains) != 2 || got.Domains[0].Domain != "medna.example.test" || !got.Domains[0].Verified || got.Domains[1].Verified ||
		len(got.Domains[0].Hosts) != 11 || got.Domains[0].Hosts[0] != "drive.medna.example.test" || got.Domains[0].Organization != "Medna" {
		t.Fatalf("list: %s", out.String())
	}
	out.Reset()
	if err := domainsList([]string{"-data", data}, &out); err != nil || !strings.Contains(out.String(), "medna.example.test\tverified\tMedna\t") {
		t.Fatalf("plain list: %q %v", out.String(), err)
	}
	if err := domainsList([]string{"-data", data, "extra"}, &bytes.Buffer{}); err == nil {
		t.Fatal("extra argument accepted")
	}
	// With no database it is an error, and makes nothing.
	empty := filepath.Join(t.TempDir(), "nothing")
	if err := domainsList([]string{"-db", "", "-data", empty, "-json"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "postgres://") {
		t.Fatalf("no database: %v", err)
	}
	if _, err := os.Stat(empty); err == nil {
		t.Fatal("made a data folder")
	}

	// The script, with certbot and nginx faked.
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	dir := t.TempDir()
	listFile := filepath.Join(dir, "list.json")
	os.WriteFile(listFile, []byte(strings.TrimSpace(func() string {
		var b bytes.Buffer
		domainsList([]string{"-data", data, "-json"}, &b)
		return b.String()
	}())), 0o600)
	certbot := filepath.Join(dir, "certbot")
	os.WriteFile(certbot, []byte("#!/bin/sh\necho \"$@\" >> "+filepath.Join(dir, "certbot.log")+"\n"), 0o700)
	conf := filepath.Join(dir, "conf")
	os.Mkdir(conf, 0o700)
	script := filepath.Join("..", "..", "deploy", "proxy", "customer-certs.sh")
	run := func(env ...string) (string, error) {
		cmd := exec.Command("bash", script)
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "CERTBOT=" + certbot, "NGINX_CONF_DIR=" + conf,
			"NGINX_TEST=true", "NGINX_RELOAD=true", "ACME_WEBROOT=" + dir}, env...)
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	if out, err := run("VAULTDRIVE_DOMAINS_CMD=cat " + listFile); err != nil || !strings.Contains(out, "medna.example.test is served over HTTPS") {
		t.Fatalf("script: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(conf, "customer-medna-example-test.conf")); err != nil {
		t.Fatal("no server block written")
	}
	if _, err := os.Stat(filepath.Join(conf, "customer-wait-example-test.conf")); err == nil {
		t.Fatal("a block for an address that does not point here yet")
	}
	if log, _ := os.ReadFile(filepath.Join(dir, "certbot.log")); !strings.Contains(string(log), "-d drive.medna.example.test") {
		t.Fatalf("certbot: %s", log)
	}

	// A list it cannot read stops it with a message, and changes nothing.
	if out, err := run("VAULTDRIVE_DOMAINS_CMD=false"); err == nil || !strings.Contains(out, `customer-certs: false (VAULTDRIVE_DOMAINS_CMD) failed`) {
		t.Fatalf("failing command: %v %s", err, out)
	}
	if out, err := run("VAULTDRIVE_DOMAINS_CMD=echo {}"); err == nil || !strings.Contains(out, "could not read the list of web addresses") {
		t.Fatalf("bad list: %v %s", err, out)
	}
	// The operator API with the shared token, refused: said plainly.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"Error":"The shared admin token no longer works for the API"}`))
	}))
	defer api.Close()
	if out, err := run("VAULTDRIVE_ADMIN_URL="+api.URL, "VAULTDRIVE_ADMIN_TOKEN=shared-token-123456789012345"); err == nil ||
		!strings.Contains(out, "refused the list of web addresses (HTTP 401)") || strings.Contains(out, "shared-token-123") {
		t.Fatalf("refused API: %v %s", err, out)
	}
	// The token never goes over plain HTTP to another host.
	if out, err := run("VAULTDRIVE_ADMIN_URL=http://admin.example.test:8081", "VAULTDRIVE_ADMIN_TOKEN=shared-token-123456789012345"); err == nil ||
		!strings.Contains(out, "must be https://") {
		t.Fatalf("plain http: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(conf, "customer-medna-example-test.conf")); err != nil {
		t.Fatal("a failed run removed a block")
	}
}
