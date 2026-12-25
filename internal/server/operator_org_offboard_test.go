package server_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// offboardFixture is an organization "Acme" (org1) with an owner and a
// member, each with a file, and an outsider with a file of their own.
type offboardFixture struct {
	t      *testing.T
	c      *client
	st     *store.Store
	srv    *server.Server
	a      *adminClient
	mailer *flakyMailer
	ids    map[string]string
	blocks map[string][]byte // name -> block data uploaded
	now    time.Time
	mu     sync.Mutex
}

func (f *offboardFixture) clock() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
func (f *offboardFixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *offboardFixture) count(q string, args ...any) (n int) {
	f.t.Helper()
	if err := f.st.SystemQ("test").QueryRow(q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func newOffboardFixture(t *testing.T) *offboardFixture {
	f := &offboardFixture{t: t, ids: map[string]string{}, blocks: map[string][]byte{}, mailer: &flakyMailer{}, now: time.Now()}
	f.c, f.st, f.srv, f.a = newAdminServer(t, server.Config{Mailer: f.mailer, Now: f.clock})
	for _, name := range []string{"owner", "member", "outsider"} {
		if _, err := account.Create(f.st, account.Params{Name: name, Email: name + "@acme.test", Password: []byte("password"), MaxSpace: 1 << 30}); err != nil {
			t.Fatal(err)
		}
		var id string
		f.st.SystemQ("test").QueryRow(`SELECT id FROM users WHERE name=?`, name).Scan(&id)
		f.ids[name] = id
	}
	for _, q := range []string{
		`INSERT INTO organizations(id,name,created) VALUES('org1','Acme',100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES('m1','org1','` + f.ids["owner"] + `',2,0,1,100)`,
		`INSERT INTO org_members(id,org_id,user_id,role,private,owner,created) VALUES('m2','org1','` + f.ids["member"] + `',1,0,0,100)`,
	} {
		if _, err := f.st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"member", "outsider"} {
		if status, res := f.c.login(name, "password"); status != 200 {
			t.Fatalf("sign-in %s: %d %v", name, status, res)
		}
		v, root := f.c.bootstrap()
		link, rev, code := f.c.createDraftFile(v, root, name+".txt", "uid-"+name)
		data := randBytes(3000)
		f.c.uploadRevisionBlocks(v, link, rev, code, [][]byte{data})
		f.blocks[name] = data
	}
	return f
}

// download fetches path from the admin panel with the operator's cookie.
func (a *adminClient) download(path string) (int, http.Header, []byte) {
	a.t.Helper()
	resp, err := a.hc.Get(a.base + path)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, b
}

func untar(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = b
	}
	return out
}

func jsonLines(t *testing.T, b []byte) []J {
	t.Helper()
	var out []J
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var row J
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		out = append(out, row)
	}
	return out
}

// The export holds the organization's rows and encrypted blocks, nobody
// else's, and none of the server's credentials, with a manifest that
// checks every file.
func TestAdminOrganizationExport(t *testing.T) {
	f := newOffboardFixture(t)
	a := f.a

	status, h, data := a.download("/api/organizations/org1/export")
	if status != 200 || h.Get("Content-Type") != "application/gzip" || !strings.Contains(h.Get("Content-Disposition"), "organization-org1-") {
		t.Fatalf("export: %d %v %s", status, h, data)
	}
	files := untar(t, data)
	for _, want := range []string{"README.txt", "manifest.json", "tables/users.jsonl", "tables/organizations.jsonl",
		"tables/org_members.jsonl", "tables/volumes.jsonl", "tables/links.jsonl", "tables/blocks.jsonl", "tables/user_keys.jsonl"} {
		if _, ok := files[want]; !ok {
			t.Errorf("export has no %s", want)
		}
	}
	for name := range files {
		for _, skip := range []string{"tables/sessions.", "tables/session_", "tables/totp", "tables/operator_", "tables/mail_outbox"} {
			if strings.HasPrefix(name, skip) {
				t.Errorf("export holds %s", name)
			}
		}
	}

	// Users: the organization's two, not the outsider.
	names := map[string]bool{}
	for _, u := range jsonLines(t, files["tables/users.jsonl"]) {
		names[u["name"].(string)] = true
	}
	if !names["owner"] || !names["member"] || names["outsider"] || len(names) != 2 {
		t.Fatalf("users in the export: %v", names)
	}
	if !strings.Contains(string(files["tables/organizations.jsonl"]), `"Acme"`) {
		t.Fatalf("organizations: %s", files["tables/organizations.jsonl"])
	}

	// Blocks: the member's, byte for byte; the outsider's is not there.
	blocks := jsonLines(t, files["tables/blocks.jsonl"])
	if len(blocks) != 1 {
		t.Fatalf("block rows: %v", blocks)
	}
	got := files["blocks/"+blocks[0]["id"].(string)]
	if !bytes.Equal(got, f.blocks["member"]) {
		t.Fatalf("exported block: %d bytes, want the member's %d", len(got), len(f.blocks["member"]))
	}
	for name, b := range files {
		if strings.HasPrefix(name, "blocks/") && bytes.Equal(b, f.blocks["outsider"]) {
			t.Fatal("the outsider's block is in the export")
		}
	}

	// The manifest lists every other file with its size and hash.
	var m struct {
		Format, OrganizationID, OrganizationName string
		Tables                                   map[string]int
		Blocks                                   int
		Files                                    []struct {
			Path   string
			Size   int64
			SHA256 string
		}
	}
	if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	if m.Format != "vaultdrive-organization-export" || m.OrganizationID != "org1" || m.OrganizationName != "Acme" || m.Blocks != 1 || m.Tables["users"] != 2 {
		t.Fatalf("manifest: %+v", m)
	}
	if len(m.Files) != len(files)-1 {
		t.Fatalf("manifest lists %d files, the export has %d besides it", len(m.Files), len(files)-1)
	}
	for _, e := range m.Files {
		sum := sha256.Sum256(files[e.Path])
		if int64(len(files[e.Path])) != e.Size || hex.EncodeToString(sum[:]) != e.SHA256 {
			t.Fatalf("manifest entry %s does not match the file", e.Path)
		}
	}

	if n := f.count(`SELECT COUNT(*) FROM audit_events WHERE action='operator.org_export' AND tenant_id='org1'`); n != 1 {
		t.Fatalf("export audit rows: %d", n)
	}
	if status, _, _ := a.download("/api/organizations/nope/export"); status != http.StatusNotFound {
		t.Fatalf("export of an unknown organization: %d", status)
	}
	resp, err := http.Get(a.base + "/api/organizations/org1/export")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("export without signing in: %d", resp.StatusCode)
	}
}

// Deleting is scheduled: the organization is suspended for its grace
// period, its owner is told, the operator can cancel, and once the period
// is over the garbage collector's run deletes it for good.
func TestAdminOrganizationScheduledDelete(t *testing.T) {
	f := newOffboardFixture(t)
	a, c := f.a, f.c
	const path = "/api/organizations/org1/deletion"

	a.want(http.StatusBadRequest, "POST", path, J{"Confirm": "acme"})
	a.want(http.StatusBadRequest, "POST", path, J{"Confirm": "Acme", "GraceDays": 0})
	a.want(http.StatusBadRequest, "POST", path, J{"Confirm": "Acme", "GraceDays": 91})
	a.want(http.StatusNotFound, "POST", "/api/organizations/nope/deletion", J{"Confirm": "x"})

	res := a.ok("POST", path, J{"Confirm": "Acme", "GraceDays": 3})
	want := f.clock().Add(72 * time.Hour).Unix()
	if res["DeleteTime"] != float64(want) {
		t.Fatalf("delete time %v, want %d", res["DeleteTime"], want)
	}
	a.want(http.StatusConflict, "POST", path, J{"Confirm": "Acme"})
	if status, _ := c.login("member", "password"); status == 200 {
		t.Fatal("a member of an organization being deleted signed in")
	}
	o := a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)
	if o["DeleteTime"] != float64(want) || o["DeleteBy"] != "root" || o["Suspended"] != true {
		t.Fatalf("organization while scheduled: %v", o)
	}
	// The owner hears of it by email.
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.srv.SendQueuedMail(context.Background())
		f.mailer.mu.Lock()
		var got *sentMail
		for i := range f.mailer.sent {
			if f.mailer.sent[i].to == "owner@acme.test" {
				got = &f.mailer.sent[i]
			}
		}
		f.mailer.mu.Unlock()
		if got != nil {
			if !strings.Contains(got.subject, "Acme") || !strings.Contains(got.body, "deleted") {
				t.Fatalf("owner's email: %+v", *got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the owner was not emailed")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Cancel: the organization is back as it was.
	a.ok("DELETE", path, nil)
	a.want(http.StatusNotFound, "DELETE", path, nil)
	if status, res := c.login("member", "password"); status != 200 {
		t.Fatalf("sign-in after cancelling: %d %v", status, res)
	}
	o = a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)
	if o["DeleteTime"] != float64(0) || o["Suspended"] != false {
		t.Fatalf("organization after cancelling: %v", o)
	}

	// An organization suspended before stays suspended when cancelled.
	a.ok("POST", "/api/organizations/org1/suspend", nil)
	a.ok("POST", path, J{"Confirm": "Acme"})
	a.ok("DELETE", path, nil)
	if o := a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J); o["Suspended"] != true {
		t.Fatalf("cancelling unsuspended an organization suspended before: %v", o)
	}
	a.ok("POST", "/api/organizations/org1/unsuspend", nil)

	// Scheduled again for a day: nothing happens before it ends.
	a.ok("POST", path, J{"Confirm": "Acme", "GraceDays": 1})
	if n, err := f.srv.DeleteDueOrganizations(context.Background()); err != nil || n != 0 {
		t.Fatalf("deleted before the grace period ended: %d %v", n, err)
	}
	f.advance(25 * time.Hour)
	if n, err := f.srv.DeleteDueOrganizations(context.Background()); err != nil || n != 1 {
		t.Fatalf("deleted after the grace period: %d %v", n, err)
	}
	if n := f.count(`SELECT (SELECT COUNT(*) FROM organizations WHERE id='org1') + (SELECT COUNT(*) FROM org_members WHERE org_id='org1')
		+ (SELECT COUNT(*) FROM users WHERE name IN ('owner','member')) + (SELECT COUNT(*) FROM volumes WHERE user_id IN (?,?))`, f.ids["owner"], f.ids["member"]); n != 0 {
		t.Fatalf("rows left after the scheduled deletion: %d", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM users WHERE name='outsider'`); n != 1 {
		t.Fatal("the scheduled deletion deleted an account outside the organization")
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_events WHERE action IN ('operator.org_delete_scheduled','operator.org_delete_cancelled','operator.org_delete')`); n != 6 {
		t.Fatalf("audit rows: %d", n)
	}
}

// A legal hold refuses the schedule, and one placed during the grace
// period stops the deletion; the operator sees why.
func TestAdminOrganizationDeleteLegalHold(t *testing.T) {
	f := newOffboardFixture(t)
	a := f.a
	const path = "/api/organizations/org1/deletion"
	hold := func(on bool) {
		t.Helper()
		q := `INSERT INTO legal_holds(id,org_id,name,created) VALUES('h1','org1','matter',1)`
		if !on {
			q = `UPDATE legal_holds SET released=1 WHERE id='h1'`
		}
		if _, err := f.st.SystemQ("test").Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	hold(true)
	a.want(http.StatusConflict, "POST", path, J{"Confirm": "Acme"})
	a.want(http.StatusConflict, "DELETE", "/api/organizations/org1?confirm=Acme", nil)
	hold(false)

	a.ok("POST", path, J{"Confirm": "Acme", "GraceDays": 1})
	if _, err := f.st.SystemQ("test").Exec(`UPDATE legal_holds SET released=0 WHERE id='h1'`); err != nil {
		t.Fatal(err)
	}
	f.advance(25 * time.Hour)
	if n, err := f.srv.DeleteDueOrganizations(context.Background()); err != nil || n != 0 {
		t.Fatalf("deleted under a legal hold: %d %v", n, err)
	}
	o := a.ok("GET", "/api/organizations", nil)["Organizations"].([]any)[0].(J)
	if o["DeleteError"] == "" || o["DeleteTime"] == float64(0) {
		t.Fatalf("organization after a refused deletion: %v", o)
	}
	if n := f.count(`SELECT COUNT(*) FROM users WHERE name IN ('owner','member')`); n != 2 {
		t.Fatalf("accounts left under the hold: %d", n)
	}
}

// Every table is exported, left out on purpose, or holds nothing of one
// organization's: a new table cannot be forgotten by the export.
func TestOrgExportCoversEveryTable(t *testing.T) {
	_, st, _ := newServerWith(t, server.Config{})
	if st.Dialect != "sqlite" {
		t.Skip("reads the schema through SQLite pragmas")
	}
	rows, err := st.SystemQ("test").Query(`SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type='table' AND m.name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string][]string{}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		tables[table] = append(tables[table], col)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var missing []string
	for table, cols := range tables {
		if !server.OrgExportCovered(table, cols) {
			missing = append(missing, table)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("tables neither exported, skipped nor listed as not the organization's (operator_org_offboard.go): %v", missing)
	}
}

// An organization's export holds none of its members' recovery contacts:
// a row has both the key copies and the token that unlocks them.
func TestOrgExportSkipsRecoveryContacts(t *testing.T) {
	f := newOffboardFixture(t)
	if _, err := f.st.SystemQ("test").Exec(`INSERT INTO delegated_accesses(id, source_user_id, source_address_id, signature_key_id,
		target_user_id, target_address_id, target_email, types, state, user_key_token, user_keys, created, updated)
		VALUES('da1',?,'addr','key',?,'addr2','member@acme.test',2,1,'TOKEN-TO-CONTACT','[{"UserKeyID":"k","PrivateKey":"LOCKED-COPY"}]',1,1)`,
		f.ids["owner"], f.ids["member"]); err != nil {
		t.Fatal(err)
	}
	status, _, data := f.a.download("/api/organizations/org1/export")
	if status != 200 {
		t.Fatalf("export: %d %s", status, data)
	}
	for name, b := range untar(t, data) {
		if strings.Contains(name, "delegated_accesses") || bytes.Contains(b, []byte("TOKEN-TO-CONTACT")) || bytes.Contains(b, []byte("LOCKED-COPY")) {
			t.Fatalf("export holds a recovery contact in %s", name)
		}
	}
}
