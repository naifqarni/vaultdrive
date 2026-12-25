package server_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// The cross-organization sweep over every route (docs/isolation.md).
//
// TestCrossTenantIsolation sweeps the routes between two accounts with
// files; TestCrossOrganizationIsolation, between two organizations with
// member and device IDs. This one puts the two together and adds what the
// others leave out: Acme is a real organization with an administrator and a
// member, personal files shared inside it, a shared drive, a public link, a
// document with comments and a commit, a calendar, a synced computer, a
// guest and keys. The administrator of another organization calls every
// authenticated route the server registers with Acme's IDs in its path, and
// must neither succeed nor get an answer that differs from the one for IDs
// that exist nowhere.
//
// Every path parameter of every route is either filled from Acme's objects
// or listed in sweepUncovered with the reason: a new route with a new kind
// of ID fails this test until it has a fixture or a reason.

// sweepUncovered lists the path parameters no fixture fills, and why that
// is safe.
var sweepUncovered = map[string]string{
	"token":        "public-link and sign-in tokens are the credential themselves; public links have their own tests (public_test.go)",
	"selector":     "session fork selectors are random secrets handed to one client (TestSessionForks)",
	"code":         "session fork codes, as selectors",
	"deviceId":     "sign-in devices waiting for an administrator: TestCrossOrganizationIsolation",
	"credentialID": "the caller's own security keys, looked up by user (account_2fa_fido2.go)",
	"epochID":      "key transparency epochs are public, the same for everyone",
	"email":        "key transparency proofs are for public keys, which are public",
	"logoId":       "the logo of the caller's own organization only (org_organizations.go)",
	"appVendor":    "payment provider name, not tenant data",
	"iconName":     "payment icons, not tenant data",
	"projectID":    "crash report sink",
	"bookingUID":   "calendar booking pages are not offered: every booking route answers that the page does not exist (calendar_core.go)",
	"username":     "password reset by email: the username and the emailed code together are the credential, and the same answer is given for a wrong code or an unknown username (TestPasswordResetCodeTries)",
	"slotID":       "a slot of a booking page, which is not offered (calendar_core.go)",
	"holdID":       "legal holds are found within the caller's own organization only (org_holds.go)",
	"name":         "storage tiers are found by name within the caller's own organization only (org_storage_tiers.go)",
}

func TestCrossOrganizationSweep(t *testing.T) {
	// The sweep sends more requests than one session may per minute.
	alice, carol, mallory, st, acme := newAcme(t, server.Config{SessionRateLimit: -1, TenantRateLimit: -1, AnonRateLimit: -1})
	giveOrgKey(t, alice, "correct horse", "Acme")
	giveOrgKey(t, mallory, "correct horse", "Rival")
	var rival string
	st.SystemQ("test").QueryRow(`SELECT tenant_id FROM users WHERE name='dave'`).Scan(&rival)
	if rival == "" || rival == acme {
		t.Fatalf("organizations: %q %q", acme, rival)
	}

	// Acme's objects: alice's files shared with carol, a public link.
	v, folder, shareID, shareMember := shareFolderWith(t, alice, carol, "carol@example.test", 6)
	fileID, revID, vcode := alice.createDraftFile(v, folder, "secret.txt", "")
	alice.uploadRevisionBlocks(v, fileID, revID, vcode, [][]byte{randBytes(2000)})
	alice.commitRevision(v, fileID, revID)
	_, urlID := alice.publicURL(shareID, "pw", 0)
	pending := alice.folder(v, folder, "pending")
	invitationID := alice.invite(alice.newShare(v, pending), "carol@example.test", 4)
	eventID := fmt.Sprint(alice.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"])

	// A document with a commit, a comment thread and a reply.
	doc := alice.createDoc(v, folder, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc
	du, _ := newUpdate("alice@example.test")
	status, body := alice.raw("POST", dp+"/seed-initial-commit", (&rts.Commit{Updates: [][]byte{du}, Version: 1}).Marshal(), nil)
	var seeded J
	json.Unmarshal(body, &seeded)
	commitID, _ := seeded["CommitID"].(string)
	if status != 200 || commitID == "" {
		t.Fatalf("seed: %d %s", status, body)
	}
	thread := alice.ok("POST", dp+"/threads", J{"Mark": "mark-1", "Type": 1,
		"Comment": J{"Type": 1, "Content": "enc:first", "AuthorEmail": "alice@example.test"}})["CommentThread"].(J)
	threadID := thread["CommentThreadID"].(string)
	commentID := thread["Comments"].([]any)[0].(J)["CommentID"].(string)

	// A shared drive, a calendar, a synced computer, a guest.
	drive := alice.ok("POST", "/drive/organization/volumes", orgVolumeBody(alice, "Projects", 2000))["Volume"].(J)
	driveVol, driveShare := drive["VolumeID"].(string), drive["Share"].(J)["ShareID"].(string)
	driveRoot := drive["Share"].(J)["LinkID"].(string)
	calendarID, calendarMember := alice.newCalendar("Board")
	uid := "sweep-1@proton.me"
	meeting := alice.created(calendarID, calendarMember, invite(newEventSigner(t), []string{"UID:" + uid,
		"DTSTAMP:20261201T100000Z", "DTSTART:20270104T090000Z", "DTEND:20270104T100000Z",
		"ORGANIZER:mailto:alice@example.test", "SEQUENCE:0"}, []string{"carol@example.test"}, nil))
	calEventID := meeting["ID"].(string)
	attendeeID := listOf(meeting["AttendeesInfo"].(J), "Attendees")[0].(J)["ID"].(string)
	device := alice.ok("POST", "/drive/devices", deviceBody(alice, 1))["Device"].(J)
	guest, err := account.Create(st, account.Params{Name: "guest:" + acme + ":gus@outside.test", Email: "guest:" + acme + ":gus@outside.test",
		Password: []byte("correct horse"), MaxSpace: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SystemQ("test").Exec(`UPDATE users SET guest_of=? WHERE id=?`, acme, guest); err != nil {
		t.Fatal(err)
	}

	// Keys and members.
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addressID, addressKey := addr["ID"].(string), addr["Keys"].([]any)[0].(J)["ID"].(string)
	user := alice.ok("GET", "/core/v4/users", nil)["User"].(J)
	userKey := user["Keys"].([]any)[0].(J)["ID"].(string)
	aliceMember := alice.ok("GET", "/core/v4/members/me", nil)["Member"].(J)["ID"].(string)
	// Carol is alice's recovery contact.
	contact, _ := rcPayload(t, alice, "correct horse", "carol@example.test", "carol@example.test")
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	accessID := alice.ok("POST", "/account/v1/access", contact)["DelegatedAccess"].(J)["DelegatedAccessID"].(string)

	// Each parameter takes each of its values in turn.
	ids := map[string][]string{
		"volumeID":     {v, driveVol},
		"shareID":      {shareID, driveShare},
		"linkID":       {fileID, doc, driveRoot},
		"parentID":     {folder},
		"parentLinkID": {folder},
		"revisionID":   {revID},
		"invitationID": {invitationID},
		"urlID":        {urlID},
		"uid":          {alice.uid},
		"addressID":    {addressID},
		"keyID":        {addressKey},
		"userKeyId":    {userKey},
		"id":           {fileID, aliceMember, "m-carol", calendarMember, invitationID, accessID},
		"memberID":     {shareMember, "m-carol"},
		"userID":       {user["ID"].(string)},
		"eventID":      {eventID, calEventID},
		"attendeeID":   {attendeeID},
		"commitID":     {commitID},
		"threadID":     {threadID},
		"commentID":    {commentID},
		"action":       {"accept"},
		"calendarID":   {calendarID},
		"deviceID":     {device["DeviceID"].(string)},
		"guestID":      {guest},
		"emailAddress": {"alice@example.test", "carol@example.test"},
	}

	param := regexp.MustCompile(`\{([^}]+)\}`)
	// Routes are the same on every server; take them from a fresh one.
	_, _, srv := newServerWith(t, server.Config{})
	routes := append([]string(nil), srv.Routes()...)
	// Every parameter is covered or has a reason.
	var unknown []string
	seen := map[string]bool{}
	for _, r := range routes {
		_, path, _ := strings.Cut(r, " ")
		for _, m := range param.FindAllStringSubmatch(path, -1) {
			name := m[1]
			if _, ok := ids[name]; ok || seen[name] {
				continue
			}
			seen[name] = true
			if _, ok := sweepUncovered[name]; !ok {
				unknown = append(unknown, fmt.Sprintf("{%s} in %s", name, r))
			}
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		t.Errorf("path parameters with no fixture and no reason in sweepUncovered:\n  %s", strings.Join(unknown, "\n  "))
	}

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
		status, res := mallory.call(method, path, body)
		return result{status, res["Code"]}
	}
	// Reads first, so that a write that wrongly succeeds cannot hide a read.
	sort.SliceStable(routes, func(i, j int) bool {
		return strings.HasPrefix(routes[i], "GET ") && !strings.HasPrefix(routes[j], "GET ")
	})
	var leaks, oracles []string
	tested := 0
	for _, r := range routes {
		method, path, _ := strings.Cut(r, " ")
		if _, ok := isolationNotTenantData[r]; ok || !param.MatchString(path) || isolationPublic.MatchString(r) {
			continue
		}
		done := map[string]bool{}
		for pass := 0; ; pass++ {
			uses, more := false, false
			foreign := param.ReplaceAllStringFunc(path, func(m string) string {
				name := m[1 : len(m)-1]
				vals, ok := ids[name]
				if !ok {
					return missing(name)
				}
				uses = true
				if pass+1 < len(vals) {
					more = true
				}
				return vals[min(pass, len(vals)-1)]
			})
			if !uses || done[foreign] {
				if !more {
					break
				}
				continue
			}
			done[foreign] = true
			ghost := param.ReplaceAllStringFunc(path, func(m string) string { return missing(m[1 : len(m)-1]) })
			got := call(method, foreign)
			tested++
			if code, _ := got.code.(float64); got.status == 200 && (code == 1000 || code == 1001) {
				leaks = append(leaks, fmt.Sprintf("%s as %s -> %d %v", r, foreign, got.status, got.code))
			} else if want := call(method, ghost); got != want {
				if _, ok := isolationOracleAllowed[r]; !ok {
					oracles = append(oracles, fmt.Sprintf("%s as %s: foreign %d/%v, missing %d/%v", r, foreign, got.status, got.code, want.status, want.code))
				}
			}
			if !more {
				break
			}
		}
	}
	t.Logf("cross-organization sweep: %d calls over %d routes", tested, len(routes))
	if tested < 400 {
		t.Errorf("only %d calls; the sweep is not reaching the routes", tested)
	}
	if len(leaks) > 0 {
		t.Errorf("%d calls answered another organization's IDs with success:\n  %s", len(leaks), strings.Join(leaks, "\n  "))
	}
	if len(oracles) > 0 {
		t.Errorf("%d calls tell another organization's object from a missing one:\n  %s", len(oracles), strings.Join(oracles, "\n  "))
	}

	// Acme is intact.
	alice.ok("GET", "/drive/shares/"+shareID, nil)
	alice.ok("GET", "/drive/shares/"+driveShare, nil)
	alice.ok("GET", "/calendar/v1/"+calendarID, nil)
	carol.ok("GET", "/drive/shares/"+shareID, nil)
	if got := alice.children(v, folder); len(got) != 3 {
		t.Errorf("alice's folder after the sweep: %d children", len(got))
	}
}
