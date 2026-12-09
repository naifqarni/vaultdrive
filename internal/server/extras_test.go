package server_test

import (
	"encoding/base64"
	"testing"
)

func TestExtraDriveRoutes(t *testing.T) {
	c, v, root := setup(t)
	vp := "/drive/v2/volumes/" + v
	shareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)

	// remove-mine: a fresh empty folder of mine goes; a non-empty one stays.
	parent := c.folder(v, root, "parent")
	c.folder(v, parent, "child")
	alone := c.ok("POST", vp+"/folders", J{"ParentLinkID": root, "NodeKey": "k", "NodeHashKey": "hk", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "SignatureEmail": "alice@example.test", "Name": "enc:alone", "Hash": "hash:alone"})["Folder"].(J)["ID"].(string)
	rm := c.ok("POST", vp+"/remove-mine", J{"LinkIDs": []string{alone, parent}})["Responses"].([]any)
	if rm[0].(J)["Response"].(J)["Code"].(float64) != 1000 || rm[1].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatalf("remove-mine: %v", rm)
	}

	// Trash by volume, paged.
	c.ok("POST", vp+"/trash_multiple", J{"LinkIDs": []string{parent}})
	if got := c.ok("GET", vp+"/trash?Page=0&PageSize=10", nil)["TrashedLinkIDs"].([]any); len(got) == 0 || got[0] != parent {
		t.Fatalf("v2 trash: %v", got)
	}
	if got := c.ok("GET", vp+"/trash?Page=5&PageSize=10", nil)["TrashedLinkIDs"].([]any); len(got) != 0 {
		t.Fatalf("v2 trash past the end: %v", got)
	}

	// Thumbnails by revision.
	ckp := randBytes(64)
	block := randBytes(300)
	meta := J{"ParentLinkID": root, "Name": "enc:p", "NameHash": "hash:p", "NodePassphrase": "p", "NodePassphraseSignature": "s",
		"SignatureEmail": "alice@example.test", "NodeKey": "k", "MIMEType": "image/png", "ContentKeyPacket": base64.StdEncoding.EncodeToString(ckp),
		"ContentKeyPacketSignature": "cks", "ManifestSignature": "m", "ContentBlockEncSignature": "es",
		"ContentBlockVerificationToken": xor32(ckp[32:], block), "XAttr": "x"}
	status, res := c.small(vp+"/files/small", meta, map[string][]byte{"ContentBlock": block, "ThumbnailBlockType_1": randBytes(100)})
	if status != 200 {
		t.Fatalf("small upload: %d %v", status, res)
	}
	th := c.ok("POST", "/drive/volumes/"+v+"/revisions/thumbnails", J{"RevisionIDs": []string{res["RevisionID"].(string), "nope"}, "Type": 1})
	if len(th["Thumbnails"].([]any)) != 1 || len(th["Errors"].([]any)) != 1 {
		t.Fatalf("revision thumbnails: %v", th)
	}

	doc := c.ok("POST", vp+"/documents", J{"ParentLinkID": root, "Name": "enc:d", "Hash": "hash:d", "NodeKey": "k", "NodePassphrase": "p",
		"NodePassphraseSignature": "s", "ContentKeyPacket": base64.StdEncoding.EncodeToString(randBytes(64)), "ManifestSignature": "m", "DocumentType": 2})
	if doc["Document"].(J)["VolumeID"] != v {
		t.Fatalf("document: %v", doc)
	}
	if r := c.ok("POST", "/drive/v2/shares/"+shareID+"/security", J{"Hashes": []string{"a", "b"}})["Results"].([]any); len(r) != 2 {
		t.Fatalf("security: %v", r)
	}

	// Account features with fixed answers.
	if e := c.ok("GET", "/drive/entitlements", nil)["Entitlements"].(J); e["PublicCollaboration"] != true {
		t.Fatalf("entitlements: %v", e)
	}
	c.ok("GET", "/drive/health/hash-check?ClientUID=x", nil)
	c.ok("POST", "/drive/health/hash-check", J{"ClientUID": "x", "RefreshedItemCount": 0, "InspectedItemCount": 1, "FailedItemCount": 0, "State": 3})
	c.ok("GET", "/drive/v2/checklist/get-started", nil)
	c.ok("POST", "/drive/v2/checklist/get-started/seen-completed-list", nil)
	if o := c.ok("GET", "/drive/v2/onboarding", nil); o["IsFreshAccount"] != false || o["HasPendingInvitations"] != false {
		t.Fatalf("onboarding: %v", o)
	}
	c.ok("GET", "/drive/v2/onboarding/fresh-account", nil)
	c.ok("POST", "/drive/v2/onboarding/fresh-account", nil)
	report := J{"AbuseCategory": "spam", "ShareID": shareID, "SharePassphrase": "x", "BonaFide": true}
	c.ok("POST", "/drive/report/share", report)
	c.ok("POST", "/drive/report/url", J{"AbuseCategory": "spam", "ShareURL": "u", "Password": "x", "ResourcePassphrase": "y"})
	(&client{t: t, base: c.base}).ok("POST", "/drive/unauth/report/share", report)
	if got := c.ok("GET", "/drive/organization/volumes", nil)["Volumes"].([]any); len(got) != 0 {
		t.Fatal("organization volumes listed")
	}
	c.ok("GET", "/drive/organization/volumes/admin", nil)
	if status, _ := c.call("POST", "/drive/organization/volumes", J{"VolumeName": "x"}); status != 422 {
		t.Fatal("an organization volume was created")
	}

	// Sanitization: nothing is missing a hash key here; fixing an unknown node fails.
	if got := c.ok("GET", "/drive/sanitization/mhk", nil)["NodesWithMissingNodeHashKey"].([]any); len(got) != 0 {
		t.Fatalf("missing hash keys: %v", got)
	}
	if status, _ := c.call("POST", "/drive/sanitization/mhk", J{"NodesWithMissingNodeHashKey": []J{{"LinkID": root, "VolumeID": v, "PGPArmoredEncryptedNodeHashKey": "k"}}}); status != 422 {
		t.Fatal("overwrote an existing hash key")
	}
}
