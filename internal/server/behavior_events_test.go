package server_test

import (
	"fmt"
	"testing"
)

// v2Events fetches one page of v2 volume events.
func (c *client) v2Events(v, cursor string) J {
	c.t.Helper()
	return c.ok("GET", "/drive/v2/volumes/"+v+"/events/"+cursor, nil)
}

// v2Kinds maps each link in a v2 events page to its event types, in order.
func v2Kinds(res J) map[string][]float64 {
	out := map[string][]float64{}
	for _, e := range res["Events"].([]any) {
		e := e.(J)
		id := e["Link"].(J)["LinkID"].(string)
		out[id] = append(out[id], e["EventType"].(float64))
	}
	return out
}

// Rule 5.1: events/latest returns a non-empty opaque EventID on every family,
// including a brand-new volume with no events yet.
func TestBehavior5_1_LatestCursor(t *testing.T) {
	c, v, _ := setup(t)
	share := c.ok("GET", "/drive/volumes/"+v, nil)["Volume"].(J)["Share"].(J)["ShareID"].(string)
	for _, p := range []string{"/core/v4/events/latest", "/drive/volumes/" + v + "/events/latest", "/drive/shares/" + share + "/events/latest"} {
		res := c.ok("GET", p, nil)
		if id, ok := res["EventID"].(string); !ok || id == "" {
			t.Fatalf("%s: EventID %v", p, res)
		}
	}
}

// Rule 5.2: with nothing new, every family returns the same cursor that was
// asked for, with an empty Events list.
func TestBehavior5_2_SameCursorWhenIdle(t *testing.T) {
	c, v, _ := setup(t)
	cur := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	v2 := c.v2Events(v, cur)
	if v2["EventID"] != cur || len(v2["Events"].([]any)) != 0 || v2["More"] != false || v2["Refresh"] != false {
		t.Fatalf("idle v2 events: %v", v2)
	}
	legacy := c.ok("GET", "/drive/volumes/"+v+"/events/"+cur, nil)
	if legacy["EventID"] != cur || len(legacy["Events"].([]any)) != 0 || legacy["More"].(float64) != 0 || legacy["Refresh"].(float64) != 0 {
		t.Fatalf("idle legacy events: %v", legacy)
	}
	core := c.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	if res := c.ok("GET", "/core/v5/events/"+core, nil); res["EventID"] != core {
		t.Fatalf("idle core events: %v", res)
	}
}

// Rule 5.3: More pages are oldest first, the top-level EventID is the last
// event of the page, and following the cursor reaches More false without
// repeating or skipping events.
func TestBehavior5_3_MorePagesTerminate(t *testing.T) {
	c, v, root := setup(t)
	cur := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	const n = 520
	want := map[string]bool{}
	for i := 0; i < n; i++ {
		want[c.folder(v, root, fmt.Sprintf("f%03d", i))] = true
	}
	for _, legacy := range []bool{false, true} {
		seen := map[string]bool{}
		next, pages := cur, 0
		for {
			pages++
			if pages > 50 {
				t.Fatalf("legacy=%v: More never reached false", legacy)
			}
			var res J
			if legacy {
				res = c.ok("GET", "/drive/volumes/"+v+"/events/"+next, nil)
			} else {
				res = c.v2Events(v, next)
			}
			events := res["Events"].([]any)
			more := res["More"] == true || res["More"] == float64(1)
			if len(events) > 0 {
				last := events[len(events)-1].(J)["EventID"]
				if res["EventID"] != last {
					t.Fatalf("legacy=%v: top-level EventID %v is not the last event %v", legacy, res["EventID"], last)
				}
			}
			if more && res["EventID"] == next {
				t.Fatalf("legacy=%v: More with an unchanged cursor", legacy)
			}
			for _, e := range events {
				id := e.(J)["Link"].(J)["LinkID"].(string)
				if seen[id] {
					t.Fatalf("legacy=%v: event for %s repeated", legacy, id)
				}
				seen[id] = true
			}
			next = res["EventID"].(string)
			if !more {
				break
			}
		}
		if pages < 2 {
			t.Fatalf("legacy=%v: %d events fit one page; the test needs More", legacy, n)
		}
		for id := range want {
			if !seen[id] {
				t.Fatalf("legacy=%v: event for %s missing", legacy, id)
			}
		}
	}
}

// Rules 5.4 and 5.5: an unknown cursor answers Refresh with a usable cursor
// on v2 and core events, and 422/2061 on the legacy volume route; never 2501
// on a live volume.
func TestBehavior5_4_5_UnknownCursor(t *testing.T) {
	c, v, root := setup(t)
	res := c.v2Events(v, "not-a-cursor")
	if res["Refresh"] != true || res["EventID"] == "" || res["EventID"] == "not-a-cursor" {
		t.Fatalf("v2 unknown cursor: %v", res)
	}
	// The returned cursor works and picks up later changes.
	f := c.folder(v, root, "after")
	if got := v2Kinds(c.v2Events(v, res["EventID"].(string))); len(got[f]) == 0 {
		t.Fatalf("cursor from Refresh did not resume: %v", got)
	}
	status, legacy := c.call("GET", "/drive/volumes/"+v+"/events/not-a-cursor", nil)
	if status != 422 || code(legacy) == 2501 {
		t.Fatalf("legacy unknown cursor: %d %v", status, legacy)
	}
	if code(legacy) != 2061 {
		t.Fatalf("legacy unknown cursor code: %v", legacy)
	}
	core := c.ok("GET", "/core/v5/events/not-a-cursor", nil)
	if core["Refresh"].(float64) == 0 || core["EventID"] == "" {
		t.Fatalf("core unknown cursor: %v", core)
	}
}

// Rules 5.6 and 5.9: create is 1, content update is 2, rename, move, trash
// and restore are 3, and only permanent deletion is 0. Trash shows as
// IsTrashed on v2 and Link.State 2 on legacy events.
func TestBehavior5_6_9_EventTypes(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	cur := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	step := func(what string) (J, J) {
		t.Helper()
		v2 := c.v2Events(v, cur)
		legacy := c.ok("GET", "/drive/volumes/"+v+"/events/"+cur, nil)
		cur = v2["EventID"].(string)
		return v2, legacy
	}
	lastType := func(res J, id string) float64 {
		t.Helper()
		k := v2Kinds(res)[id]
		if len(k) == 0 {
			t.Fatalf("no event for %s: %v", id, res)
		}
		return k[len(k)-1]
	}
	legacyLink := func(res J, id string) J {
		t.Helper()
		var found J
		for _, e := range res["Events"].([]any) {
			if l := e.(J)["Link"].(J); l["LinkID"] == id {
				found = e.(J)
			}
		}
		if found == nil {
			t.Fatalf("no legacy event for %s: %v", id, res)
		}
		return found
	}

	a := c.folder(v, root, "a")
	dst := c.folder(v, root, "dst")
	if v2, _ := step("create"); lastType(v2, a) != 1 || lastType(v2, dst) != 1 {
		t.Fatalf("create: %v", v2Kinds(v2))
	}
	fileID, revID, _ := c.smallFile(v, root, "doc.txt")
	step("file create")
	// A new revision is a content update.
	newRev := c.ok("POST", vp+"/files/"+fileID+"/revisions", J{"CurrentRevisionID": revID})["Revision"].(J)["ID"].(string)
	c.commitRevision(v, fileID, newRev)
	if v2, _ := step("new revision"); lastType(v2, fileID) != 2 {
		t.Fatalf("new revision: %v", v2Kinds(v2))
	}
	c.ok("PUT", vp+"/links/"+a+"/rename", J{"Name": "enc:a2", "Hash": "hash:a2", "OriginalHash": "hash:a", "NameSignatureEmail": "alice@example.test"})
	if v2, _ := step("rename"); lastType(v2, a) != 3 {
		t.Fatalf("rename: %v", v2Kinds(v2))
	}
	c.ok("PUT", vp+"/links/"+a+"/move", J{"ParentLinkID": dst, "NodePassphrase": "p", "Name": "enc:a3", "Hash": "hash:a3", "OriginalHash": "hash:a2"})
	if v2, _ := step("move"); lastType(v2, a) != 3 {
		t.Fatalf("move: %v", v2Kinds(v2))
	}
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{a}})
	v2, legacy := step("trash")
	if lastType(v2, a) != 3 {
		t.Fatalf("trash type: %v", v2Kinds(v2))
	}
	for _, e := range v2["Events"].([]any) {
		if l := e.(J)["Link"].(J); l["LinkID"] == a && l["IsTrashed"] != true {
			t.Fatalf("trash event without IsTrashed: %v", e)
		}
	}
	if e := legacyLink(legacy, a); e["EventType"].(float64) != 3 || e["Link"].(J)["State"].(float64) != 2 {
		t.Fatalf("legacy trash event: %v", e)
	}
	c.ok("PUT", vp+"/trash/restore_multiple", J{"LinkIDs": []string{a}})
	if v2, _ := step("restore"); lastType(v2, a) != 3 {
		t.Fatalf("restore: %v", v2Kinds(v2))
	}
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{a}})
	step("trash again")
	c.ok("POST", vp+"/trash/delete_multiple", J{"LinkIDs": []string{a}})
	v2, legacy = step("delete")
	if lastType(v2, a) != 0 {
		t.Fatalf("permanent delete: %v", v2Kinds(v2))
	}
	if e := legacyLink(legacy, a); e["EventType"].(float64) != 0 {
		t.Fatalf("legacy delete event: %v", e)
	}
	// Every type seen is one of the four the clients know.
	for _, e := range legacy["Events"].([]any) {
		if ty := e.(J)["EventType"].(float64); ty < 0 || ty > 3 {
			t.Fatalf("unknown event type %v", ty)
		}
	}
}

// Rule 5.10: a session sees its own writes in its event stream.
func TestBehavior5_10_OwnWritesVisible(t *testing.T) {
	c, v, root := setup(t)
	cur := c.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	f := c.folder(v, root, "mine")
	if got := v2Kinds(c.v2Events(v, cur)); len(got[f]) == 0 {
		t.Fatalf("own write missing from v2 events: %v", got)
	}
	found := false
	for _, e := range c.ok("GET", "/drive/volumes/"+v+"/events/"+cur, nil)["Events"].([]any) {
		found = found || e.(J)["Link"].(J)["LinkID"] == f
	}
	if !found {
		t.Fatal("own write missing from legacy events")
	}
}

// Rule 5.13: 2501 on volume events only when access is really gone. A
// stranger gets 2501 (or 2011), the owner never does.
func TestBehavior5_13_ErrorsOnlyWhenAccessGone(t *testing.T) {
	alice, bob := twoUsers(t)
	v, _ := alice.bootstrap()
	bob.bootstrap()
	cur := alice.ok("GET", "/drive/volumes/"+v+"/events/latest", nil)["EventID"].(string)
	alice.v2Events(v, cur)
	for _, p := range []string{"/drive/v2/volumes/" + v + "/events/" + cur, "/drive/volumes/" + v + "/events/" + cur, "/drive/volumes/" + v + "/events/latest"} {
		status, res := bob.call("GET", p, nil)
		if status != 422 || (code(res) != 2501 && code(res) != 2011) {
			t.Fatalf("stranger on %s: %d %v", p, status, res)
		}
	}
}
