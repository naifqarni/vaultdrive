package server_test

import "testing"

// The iOS app stores a share's Memberships and refuses a main share with
// none ("Main share has no members"), so the owner gets their own membership.
func TestShareOwnerMembership(t *testing.T) {
	c, _, root := setup(t)
	shareID := c.ok("GET", "/drive/v2/shares/my-files", nil)["Share"].(J)["ShareID"].(string)
	sh := c.ok("GET", "/drive/shares/"+shareID, nil)
	ms := sh["Memberships"].([]any)
	if len(ms) != 1 {
		t.Fatalf("owner share memberships: %v", sh["Memberships"])
	}
	m := ms[0].(J)
	if m["MemberID"] != "owner-"+shareID || m["ShareID"] != shareID || m["AddressID"] != sh["AddressID"] ||
		m["AddressKeyID"] != sh["AddressKeyID"] || m["Permissions"] != float64(22) || m["State"] != 1.0 || m["Inviter"] != sh["Creator"] {
		t.Fatalf("owner membership: %v (share %v)", m, sh)
	}
	for _, k := range []string{"CreateTime", "ModifyTime"} {
		if m[k] == nil {
			t.Errorf("owner membership %s is null", k)
		}
	}
	if sh["LinkID"] != root {
		t.Fatalf("share root %v, want %s", sh["LinkID"], root)
	}
}

