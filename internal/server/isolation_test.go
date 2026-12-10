package server_test

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// Cross-tenant isolation (docs/architecture.md, section 3a).
//
// Alice and Bob are separate tenants. Alice builds a tree with a committed
// file, a share, an invitation and a public link. Then Bob calls every route
// the server registers, with Alice's IDs in every path parameter, and must
// not get a success. Each answer is also compared with the answer to the same
// call with IDs that exist nowhere: a different answer would tell Bob that
// Alice's object exists (an existence oracle).
//
// Requests are sent with an empty JSON body, so a write route may refuse on
// validation before it checks access; the GET routes, which are where data
// would leak, need no body. Routes for public links are public by design (the
// token in the URL is the credential) and are skipped.

// isolationPublic matches routes that anyone holding the URL may call.
var isolationPublic = regexp.MustCompile(`^(GET|POST|PUT|DELETE) /drive/(urls/\{token\}|unauth/)|^GET /core/v4/keys|^GET /auth/v4/sessions/forks/\{selector\}$`)

// isolationNotTenantData lists routes whose path parameter does not name
// another tenant's object, so success says nothing about isolation.
var isolationNotTenantData = map[string]string{
	"GET /core/v4/features/{code}":                          "feature flags of the caller",
	"PUT /core/v4/features/{code}/value":                    "feature flags of the caller",
	"GET /core/v4/events/{id}":                              "event cursor of the caller's own log",
	"GET /core/v5/events/{id}":                              "event cursor of the caller's own log",
	"GET /core/v6/events/{id}":                              "event cursor of the caller's own log",
	"GET /payments/v4/status/{appVendor}":                   "payment provider name",
	"GET /payments/v5/status/{appVendor}":                   "payment provider name",
	"GET /payments/v6/status/{appVendor}":                   "payment provider name",
	"DELETE /core/v4/pushes/{id}":                           "the caller's own push notifications; deleting an unknown one is a no-op",
	"POST /core/v4/reports/sentry/api/{projectID}/envelope": "crash report sink",
	"POST /drive/v2/shares/{shareID}/security":              "stateless malware-scan stub: echoes the hashes sent, reads nothing",
}

// isolationOracleAllowed lists routes whose answer for an existing foreign
// object differs from that for a missing one, with the reason it is
// acceptable. Keep it empty if possible: each entry is a known existence
// oracle.
var isolationOracleAllowed = map[string]string{}

func TestCrossTenantIsolation(t *testing.T) {
	alice, st, srv := newServerWith(t, server.Config{})
	bob := alice.as("", "")
	for _, u := range []struct {
		c    *client
		name string
	}{{alice, "alice"}, {bob, "bob"}} {
		if _, err := account.Create(st, account.Params{Name: u.name, Email: u.name + "@example.test", Password: []byte("password " + u.name), MaxSpace: 64 << 20}); err != nil {
			t.Fatal(err)
		}
		if status, res := u.c.login(u.name, "password "+u.name); status != 200 {
			t.Fatalf("login: %v", res)
		}
	}
	bob.bootstrap()
	// Carol, a third tenant, is who Alice invites.
	if _, err := account.Create(st, account.Params{Name: "carol", Email: "carol@example.test", Password: []byte("password carol"), MaxSpace: 1 << 20}); err != nil {
		t.Fatal(err)
	}

	// Alice's objects.
	v, root := alice.bootstrap()
	folder := alice.folder(v, root, "private")
	fileID, revID, vcode := alice.createDraftFile(v, folder, "secret.txt", "")
	alice.uploadRevisionBlocks(v, fileID, revID, vcode, [][]byte{randBytes(2000)})
	alice.commitRevision(v, fileID, revID)
	shareID := alice.newShare(v, folder)
	invitationID := alice.invite(shareID, "carol@example.test", 4)
	_, urlID := alice.publicURL(shareID, "pw", 0)
	addressID := alice.primaryAddressID()

	ids := map[string]string{
		"volumeID": v, "shareID": shareID, "linkID": fileID, "parentID": folder, "parentLinkID": folder,
		"revisionID": revID, "invitationID": invitationID, "urlID": urlID, "uid": alice.uid,
		"addressID": addressID, "id": fileID,
	}
	param := regexp.MustCompile(`\{([^}]+)\}`)
	missing := func(name string) string { return "missing-" + name + "-0000000000000000" }

	type result struct {
		status int
		code   any
	}
	call := func(method, path string) result {
		var body any
		if method != "GET" && method != "DELETE" {
			body = J{}
		}
		status, res := bob.call(method, path, body)
		return result{status, res["Code"]}
	}

	routes := append([]string(nil), srv.Routes()...)
	// Reads first, so that a write that wrongly succeeds cannot hide a read.
	sort.SliceStable(routes, func(i, j int) bool {
		return strings.HasPrefix(routes[i], "GET ") && !strings.HasPrefix(routes[j], "GET ")
	})
	var leaks, oracles []string
	tested, skipped := 0, 0
	for _, r := range routes {
		method, path, _ := strings.Cut(r, " ")
		if _, ok := isolationNotTenantData[r]; ok || !param.MatchString(path) || isolationPublic.MatchString(r) {
			continue
		}
		known := true
		foreign := param.ReplaceAllStringFunc(path, func(m string) string {
			name := m[1 : len(m)-1]
			if id, ok := ids[name]; ok {
				return id
			}
			known = false
			return missing(name)
		})
		if !known {
			// No fixture names this parameter; the route still runs
			// with an unknown ID, which must not succeed either.
			skipped++
		}
		ghost := param.ReplaceAllStringFunc(path, func(m string) string { return missing(m[1 : len(m)-1]) })
		got := call(method, foreign)
		tested++
		if code, _ := got.code.(float64); got.status == 200 && (code == 1000 || code == 1001) {
			leaks = append(leaks, fmt.Sprintf("%s -> %d %v", r, got.status, got.code))
			continue
		}
		if !known {
			continue
		}
		if want := call(method, ghost); got != want {
			if _, ok := isolationOracleAllowed[r]; !ok {
				oracles = append(oracles, fmt.Sprintf("%s: foreign %d/%v, missing %d/%v", r, got.status, got.code, want.status, want.code))
			}
		}
	}
	// Control: the same reads as Alice succeed, so the IDs above are real
	// and Bob's refusals come from the access checks.
	own := 0
	for _, r := range routes {
		method, path, _ := strings.Cut(r, " ")
		if method != "GET" || !param.MatchString(path) || isolationPublic.MatchString(r) {
			continue
		}
		known := true
		p := param.ReplaceAllStringFunc(path, func(m string) string {
			id, ok := ids[m[1:len(m)-1]]
			known = known && ok
			return id
		})
		if !known {
			continue
		}
		if status, res := alice.call("GET", p, nil); status == 200 && res["Code"] == float64(1000) {
			own++
		}
	}
	if own < 20 {
		t.Errorf("only %d reads succeed for the owner; the fixture IDs are wrong", own)
	}
	t.Logf("cross-tenant: %d of the same reads succeed for the owner", own)
	t.Logf("cross-tenant: %d routes called as another tenant, %d with a parameter no fixture covers", tested, skipped)
	if len(leaks) > 0 {
		t.Errorf("%d routes answered another tenant's IDs with success:\n  %s", len(leaks), strings.Join(leaks, "\n  "))
	}
	if len(oracles) > 0 {
		t.Errorf("%d routes tell a foreign object from a missing one:\n  %s", len(oracles), strings.Join(oracles, "\n  "))
	}

	// Alice's data is intact after Bob's attempts.
	alice.ok("GET", "/drive/shares/"+shareID, nil)
	if got := alice.children(v, folder); len(got) != 1 {
		t.Errorf("alice's folder after bob's attempts: %v", got)
	}
}
