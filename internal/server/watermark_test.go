package server_test

import (
	"strings"
	"testing"
)

// wmEffective reads the watermark that applies to a link for the caller.
func wmEffective(c *client, v, link string) (policy, viewer J, source string, exempt bool) {
	c.t.Helper()
	res := c.ok("GET", "/drive/v2/volumes/"+v+"/links/"+link+"/watermark", nil)
	w := res["Watermark"].(J)
	return w["Policy"].(J), res["Viewer"].(J), w["Source"].(string), w["Exempt"].(bool)
}

func wmPolicy(extra J) J {
	p := J{"Enabled": true, "Template": "{email} · {date} {time}", "Opacity": 0.2, "FontSize": 18, "Angle": -30,
		"Color": "#336699", "Spacing": 1.5, "Apply": J{"Preview": true, "Download": true, "Print": false}}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// orgEventTypes lists the audit log's entries of some types, newest first.
func orgEventsOf(c *client, types ...string) []J {
	c.t.Helper()
	q := ""
	for _, t := range types {
		q += "&EventTypes[]=" + t
	}
	var out []J
	for _, it := range c.ok("GET", "/account/organization/events/organization?Page=0"+q, nil)["Items"].([]any) {
		out = append(out, it.(J))
	}
	return out
}

// Watermark policies (watermark.go, docs/watermark.md): an organization's
// administrators set one for everything the organization holds, whoever
// manages a share may set the share's own or turn it off unless the
// organization locked it, and readers get the policy that applies with the
// values only the server knows. Views and downloads the clients report go
// to the audit log of the organization that owns the file.
func TestWatermarkPolicies(t *testing.T) {
	alice, _, carol, mallory, _, _ := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	carol.bootstrap()
	mallory.bootstrap()
	folder := alice.folder(v, root, "reports")
	sub := alice.folder(v, folder, "q3")
	file, _, _ := alice.smallFile(v, sub, "q3.pdf")
	outside, _, _ := alice.smallFile(v, root, "private.txt")
	shareID := alice.newShare(v, folder)
	inv := alice.invite(shareID, "carol@example.test", 4)
	carol.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})

	// Nothing set: no watermark.
	if p, _, source, _ := wmEffective(carol, v, file); p["Enabled"] != false || source != "none" {
		t.Fatalf("no policy: %v %s", p, source)
	}

	// The organization's policy, set by an administrator only.
	if got := alice.ok("GET", "/drive/v2/organization/watermark", nil); got["Policy"].(J)["Enabled"] != false ||
		got["Default"].(J)["Template"] == "" {
		t.Fatalf("organization policy before any: %v", got)
	}
	carol.refused("GET", "/drive/v2/organization/watermark", nil, 403, 2011)
	carol.refused("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(nil)}, 403, 2011)
	for _, bad := range []J{{"Color": "red"}, {"Opacity": 0.0}, {"FontSize": 200}, {"Angle": 120}, {"Spacing": 9.0},
		{"Template": " "}, {"Template": strings.Repeat("x", 201)}, {"Template": "a\nb\nc\nd"}, {"Template": "a\x07b"}} {
		alice.refused("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(bad)}, 422, 2001)
	}
	alice.ok("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(nil)})
	p, viewer, source, exempt := wmEffective(carol, v, file)
	if p["Enabled"] != true || source != "org" || exempt || p["Template"] != "{email} · {date} {time}" || p["Color"] != "#336699" ||
		p["Version"] != float64(1) || p["Apply"].(J)["Print"] != false || p["Locked"] != false {
		t.Fatalf("organization policy for a member: %s %v", source, p)
	}
	if viewer["Email"] != "carol@example.test" || viewer["DisplayName"] != "carol" || viewer["Anonymous"] != false ||
		viewer["IP"] == "" || viewer["Time"].(float64) <= 0 {
		t.Fatalf("viewer: %v", viewer)
	}
	// The owner of the drive is exempt unless the policy includes them.
	if p, _, _, exempt := wmEffective(alice, v, file); p["Enabled"] != false || !exempt {
		t.Fatalf("owner: %v exempt %v", p, exempt)
	}
	// ...but is shown a sample of what others see.
	if res := alice.ok("GET", "/drive/v2/volumes/"+v+"/links/"+file+"/watermark", nil); res["Watermark"].(J)["OwnerSample"].(J)["Enabled"] != true {
		t.Fatalf("owner sample: %v", res)
	}
	if res := carol.ok("GET", "/drive/v2/volumes/"+v+"/links/"+file+"/watermark", nil); res["Watermark"].(J)["OwnerSample"] != nil {
		t.Fatalf("a viewer gets an owner sample: %v", res)
	}
	alice.ok("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(J{"IncludeOwner": true})})
	if p, _, _, exempt := wmEffective(alice, v, outside); p["Enabled"] != true || exempt {
		t.Fatalf("owner included: %v", p)
	}

	// A share's own policy applies at and below the shared folder.
	mallory.refused("GET", "/drive/v2/volumes/"+v+"/links/"+file+"/watermark", nil, 422, 2501)
	carol.refused("GET", "/drive/v2/volumes/"+v+"/links/"+outside+"/watermark", nil, 422, 2501)
	if st, _ := carol.call("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "off"}); st == 200 {
		t.Fatal("a viewer changed the share's watermark")
	}
	if st, _ := mallory.call("GET", "/drive/v2/shares/"+shareID+"/watermark", nil); st == 200 {
		t.Fatal("a stranger read the share's watermark")
	}
	alice.refused("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "sometimes"}, 422, 2001)
	alice.refused("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "custom", "Policy": wmPolicy(J{"Color": "#12"})}, 422, 2001)
	got := alice.ok("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "custom", "Policy": wmPolicy(J{"Template": "Confidential · {name}", "Locked": true})})
	if got["Mode"] != "custom" || got["Policy"].(J)["Template"] != "Confidential · {name}" || got["Policy"].(J)["Locked"] != false ||
		got["Organization"].(J)["Enabled"] != true || got["Locked"] != false || got["Effective"].(J)["Source"] != "share" {
		t.Fatalf("share setting: %v", got)
	}
	if p, _, source, _ := wmEffective(carol, v, file); source != "share" || p["Template"] != "Confidential · {name}" {
		t.Fatalf("share policy below the folder: %s %v", source, p)
	}
	if p, _, source, _ := wmEffective(alice, v, outside); source != "org" || p["Template"] != "{email} · {date} {time}" {
		t.Fatalf("outside the share: %s %v", source, p)
	}
	// Off: nothing below the share, though the organization has a policy.
	alice.ok("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "off"})
	if p, _, source, _ := wmEffective(carol, v, file); source != "share" || p["Enabled"] != false {
		t.Fatalf("share off: %s %v", source, p)
	}
	// Locked by the organization: shares follow it and cannot change it.
	alice.ok("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(J{"Locked": true})})
	if p, _, source, _ := wmEffective(carol, v, file); source != "org" || p["Enabled"] != true || p["Locked"] != false {
		t.Fatalf("locked organization policy: %s %v", source, p)
	}
	alice.refused("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "custom", "Policy": wmPolicy(nil)}, 422, 2011)
	if got := alice.ok("GET", "/drive/v2/shares/"+shareID+"/watermark", nil); got["Locked"] != true || got["Mode"] != "off" {
		t.Fatalf("share setting under a locked policy: %v", got)
	}
	// The same settings through the shared item, for clients that do not know share IDs.
	settings := "/drive/v2/volumes/" + v + "/links/" + folder + "/watermark/settings"
	if got := alice.ok("GET", settings, nil); got["Locked"] != true || got["Mode"] != "off" {
		t.Fatalf("settings through the item: %v", got)
	}
	alice.refused("GET", "/drive/v2/volumes/"+v+"/links/"+sub+"/watermark/settings", nil, 422, 2501) // not shared
	if st, _ := carol.call("PUT", settings, J{"Mode": "inherit"}); st == 200 {
		t.Fatal("a viewer changed the share's watermark through the item")
	}
	alice.ok("PUT", settings, J{"Mode": "inherit"})
	if got := alice.ok("GET", "/drive/v2/shares/"+shareID+"/watermark", nil); got["Mode"] != "inherit" {
		t.Fatalf("share back to inherit: %v", got)
	}

	// Views, downloads and prints go to the owning organization's audit log,
	// once a minute for the same thing.
	ev := "/drive/v2/volumes/" + v + "/links/" + file + "/watermark/events"
	carol.ok("POST", ev, J{"Action": "view", "Watermarked": true})
	carol.ok("POST", ev, J{"Action": "view", "Watermarked": true})
	carol.ok("POST", ev, J{"Action": "download", "Watermarked": true})
	carol.ok("POST", ev, J{"Action": "print"})
	carol.refused("POST", ev, J{"Action": "copy"}, 422, 2001)
	mallory.refused("POST", ev, J{"Action": "view"}, 422, 2501)
	views := orgEventsOf(alice, "drive.file_view")
	if len(views) != 1 || views[0]["User"] != "carol@example.test" || views[0]["EventTypeName"] != "File viewed" ||
		!strings.Contains(views[0]["EventDetail"].(string), "link="+file) || !strings.Contains(views[0]["EventDetail"].(string), "watermarked=1") {
		t.Fatalf("views in the audit log: %v", views)
	}
	if n := len(orgEventsOf(alice, "drive.file_download", "drive.file_print")); n != 2 {
		t.Fatalf("downloads and prints in the audit log: %d", n)
	}
	if n := len(orgEventsOf(alice, "drive.watermark_change", "organization.watermark_change")); n < 5 {
		t.Fatalf("watermark changes in the audit log: %d", n)
	}

	// Visitors of a public link get the policy too, anonymously.
	token, _ := alice.publicURL(shareID, "pw", 0)
	anon := alice.as("", "")
	res := anon.ok("GET", "/drive/urls/"+token+"/watermark", nil)
	if w := res["Watermark"].(J); w["Source"] != "org" || w["Policy"].(J)["Enabled"] != true ||
		res["Viewer"].(J)["Anonymous"] != true || res["Viewer"].(J)["Email"] != "" {
		t.Fatalf("public link watermark: %v", res)
	}
	anon.ok("GET", "/drive/urls/"+token+"/watermark?LinkID="+file, nil)
	anon.refused("GET", "/drive/urls/"+token+"/watermark?LinkID="+outside, nil, 422, 2501)
	anon.refused("GET", "/drive/urls/NOPE000000/watermark", nil, 422, 2501)
	anon.ok("POST", "/drive/urls/"+token+"/watermark/events", J{"Action": "download", "LinkID": file, "Watermarked": true})
	anon.refused("POST", "/drive/urls/"+token+"/watermark/events", J{"Action": "download", "LinkID": outside}, 422, 2501)
	anon.refused("POST", "/drive/urls/"+token+"/watermark/events", J{"Action": "upload"}, 422, 2001)
	var public []J
	for _, e := range orgEventsOf(alice, "drive.file_download") {
		if strings.Contains(e["EventDetail"].(string), "url=") {
			public = append(public, e)
		}
	}
	if len(public) != 1 || public[0]["User"] != "" {
		t.Fatalf("public download in the audit log: %v", public)
	}

	// Stopping sharing forgets the share's policy.
	alice.ok("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(J{"Enabled": false})})
	alice.ok("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "custom", "Policy": wmPolicy(nil)})
	alice.ok("DELETE", "/drive/shares/"+shareID+"?Force=1", nil)
	if p, _, source, _ := wmEffective(alice, v, file); source != "org" || p["Enabled"] != false {
		t.Fatalf("after unsharing: %s %v", source, p)
	}
}

// A shared drive belongs to its organization, not to the administrator who
// made it: the owner exemption must not leave that administrator out of the
// organization's watermark on the whole drive (the volume's user_id is only
// who holds it). And a change of a share's watermark by someone from outside
// the organization who manages the share lands in the owning organization's
// audit log, not only in the outsider's own.
func TestWatermarkSharedDriveAndOutsideManager(t *testing.T) {
	alice, bob, _, mallory, _, orgID := newOrgWithMembers(t)
	v, root := alice.bootstrap()
	bob.bootstrap()
	mallory.bootstrap()
	alice.ok("PUT", "/drive/v2/organization/watermark", J{"Policy": wmPolicy(nil)})

	// The holder of a shared drive is watermarked there like everyone else,
	// and still left out on their own drive.
	vol := alice.ok("POST", "/drive/organization/volumes", merge(orgVolumeBody(alice, "Projects", 2000), J{"OrganizationID": orgID}))["Volume"].(J)
	drive, driveRoot := vol["VolumeID"].(string), vol["Share"].(J)["LinkID"].(string)
	if p, _, source, exempt := wmEffective(alice, drive, driveRoot); p["Enabled"] != true || exempt || source != "org" {
		t.Fatalf("holder of a shared drive: %s %v exempt %v", source, p, exempt)
	}
	own, _, _ := alice.smallFile(v, root, "mine.txt")
	if p, _, _, exempt := wmEffective(alice, v, own); p["Enabled"] != false || !exempt {
		t.Fatalf("owner on their own drive: %v exempt %v", p, exempt)
	}

	// Someone outside the organization who manages a share turns its watermark off.
	folder := alice.folder(v, root, "with partner")
	shareID := alice.newShare(v, folder)
	inv := alice.invite(shareID, "mallory@example.test", 22)
	mallory.ok("POST", "/drive/v2/shares/invitations/"+inv+"/accept", J{"SessionKeySignature": "sks"})
	mallory.ok("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "off"})
	var found bool
	for _, e := range orgEventsOf(alice, "drive.watermark_change") {
		if e["User"] == "mallory@example.test" && strings.Contains(e["EventDetail"].(string), shareID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("an outsider's change is not in the organization's audit log: %v", orgEventsOf(alice, "drive.watermark_change"))
	}
	// A member's change is recorded once, by the route's own audit.
	alice.ok("PUT", "/drive/v2/shares/"+shareID+"/watermark", J{"Mode": "inherit"})
	n := 0
	for _, e := range orgEventsOf(alice, "drive.watermark_change") {
		if e["User"] == "alice@example.test" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("a member's change recorded %d times", n)
	}
}
