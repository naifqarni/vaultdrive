package server_test

import "testing"

// TestAndroidAccountRoutes covers the account routes the Android app's core
// modules call: address details, labels, contacts, key transparency,
// payments, organizations and device sign-in.
func TestAndroidAccountRoutes(t *testing.T) {
	c, _, _ := setup(t)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)

	c.ok("PUT", "/core/v4/addresses/"+addrID, J{"DisplayName": "Alice A.", "Signature": "-- alice"})
	if a := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J); a["DisplayName"] != "Alice A." || a["Signature"] != "-- alice" {
		t.Fatalf("address after update: %v", a)
	}
	if status, _ := c.call("PUT", "/core/v4/addresses/nope", J{"DisplayName": "x"}); status != 422 {
		t.Fatal("updated an unknown address")
	}
	c.ok("GET", "/core/v4/keys/signedkeylist?Email=alice@example.test&EpochID=1", nil)
	userKey := c.ok("GET", "/core/v4/users", nil)["User"].(J)["Keys"].([]any)[0].(J)["ID"].(string)
	if status, _ := c.call("PUT", "/core/v4/keys/user/"+userKey, J{"PrivateKey": "k", "AddressKeyFingerprints": []string{}, "SignedKeyLists": J{}}); status != 422 {
		t.Fatal("reactivated an active key")
	}

	// Web user invitations (organizations have one member here).
	if inv := c.ok("GET", "/core/v4/users/invitations", nil)["UserInvitations"].([]any); len(inv) != 0 {
		t.Fatalf("user invitations: %v", inv)
	}
	for _, r := range [][2]string{{"GET", "/core/v4/users/invitations/x"}, {"POST", "/core/v4/users/invitations/x/accept"}, {"POST", "/core/v4/users/invitations/x/reject"}} {
		if status, _ := c.call(r[0], r[1], nil); status != 422 {
			t.Fatalf("%s %s: %d", r[0], r[1], status)
		}
	}

	// Labels.
	l := c.ok("POST", "/core/v4/labels", J{"Name": "Work", "Type": 1, "Color": "#ff0000"})["Label"].(J)
	if status, _ := c.call("POST", "/core/v4/labels", J{"Name": "Work", "Type": 1, "Color": "#00ff00"}); status != 422 {
		t.Fatal("duplicate label created")
	}
	c.ok("PUT", "/core/v4/labels/"+l["ID"].(string), J{"Name": "Work 2", "Color": "#00ff00"})
	if got := c.ok("GET", "/core/v4/labels?Type=1", nil)["Labels"].([]any); len(got) != 1 || got[0].(J)["Name"] != "Work 2" {
		t.Fatalf("labels: %v", got)
	}
	c.ok("DELETE", "/core/v4/labels/"+l["ID"].(string), nil)
	if got := c.ok("GET", "/core/v4/labels", nil)["Labels"].([]any); len(got) != 0 {
		t.Fatalf("labels after delete: %v", got)
	}

	// Contacts: the name and emails come from the clear vCard.
	card := J{"Type": 2, "Data": "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:Bob Example\r\nitem1.EMAIL;TYPE=work:bob@example.test\r\nEND:VCARD", "Signature": "sig"}
	enc := J{"Type": 3, "Data": "-----BEGIN PGP MESSAGE-----", "Signature": "sig"}
	res := c.ok("POST", "/contacts/v4/contacts", J{"Contacts": []J{{"Cards": []J{card, enc}}, {"Cards": []J{}}}, "Overwrite": 0, "Labels": 0})["Responses"].([]any)
	if res[0].(J)["Response"].(J)["Code"].(float64) != 1000 || res[1].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatalf("create contacts: %v", res)
	}
	contact := res[0].(J)["Response"].(J)["Contact"].(J)
	id := contact["ID"].(string)
	if contact["Name"] != "Bob Example" || len(contact["ContactEmails"].([]any)) != 1 {
		t.Fatalf("contact: %v", contact)
	}
	if got := c.ok("GET", "/contacts/v4/contacts", nil); got["Total"].(float64) != 1 {
		t.Fatalf("contacts: %v", got)
	}
	if got := c.ok("GET", "/contacts/v4/contacts/emails?Page=0&PageSize=50", nil)["ContactEmails"].([]any); len(got) != 1 || got[0].(J)["Email"] != "bob@example.test" {
		t.Fatalf("contact emails: %v", got)
	}
	if cards := c.ok("GET", "/contacts/v4/contacts/"+id, nil)["Contact"].(J)["Cards"].([]any); len(cards) != 2 {
		t.Fatalf("contact cards: %v", cards)
	}
	card["Data"] = "BEGIN:VCARD\r\nFN:Bob\r\nEMAIL:bob@example.test\r\nEMAIL:bob2@example.test\r\nEND:VCARD"
	if up := c.ok("PUT", "/contacts/v4/contacts/"+id, J{"Cards": []J{card}})["Contact"].(J); up["Name"] != "Bob" || len(up["ContactEmails"].([]any)) != 2 {
		t.Fatalf("updated contact: %v", up)
	}
	del := c.ok("PUT", "/contacts/v4/contacts/delete", J{"IDs": []string{id, "nope"}})["Responses"].([]any)
	if del[0].(J)["Response"].(J)["Code"].(float64) != 1000 || del[1].(J)["Response"].(J)["Code"].(float64) == 1000 {
		t.Fatalf("delete contacts: %v", del)
	}

	// Key transparency: no epochs; the verified epoch round-trips.
	if got := c.ok("GET", "/kt/v1/epochs", nil)["Epochs"].([]any); len(got) != 0 {
		t.Fatalf("epochs: %v", got)
	}
	if status, _ := c.call("GET", "/kt/v1/epochs/1", nil); status != 422 {
		t.Fatal("an epoch was returned")
	}
	if status, _ := c.call("GET", "/kt/v1/epochs/1/proof/alice@example.test", nil); status != 422 {
		t.Fatal("a proof was returned")
	}
	c.ok("PUT", "/kt/v1/verifiedepoch/"+addrID, J{"Data": "d", "Signature": "s"})
	if e := c.ok("GET", "/kt/v1/verifiedepoch/"+addrID, nil); e["Data"] != "d" {
		t.Fatalf("verified epoch: %v", e)
	}

	// Payments are switched off.
	if st := c.ok("GET", "/payments/v4/status/google", nil); st["Card"].(float64) != 0 {
		t.Fatalf("payment status: %v", st)
	}
	if st := c.ok("GET", "/payments/v5/status/google", nil); st["VendorStates"] == nil {
		t.Fatalf("payment status v5: %v", st)
	}
	for _, v := range []string{"v4", "v5"} {
		c.ok("GET", "/payments/"+v+"/methods", nil)
		for _, p := range []string{"/subscription", "/subscription/check", "/tokens"} {
			if status, _ := c.call("POST", "/payments/"+v+p, J{"Cycle": 1}); status != 422 {
				t.Fatalf("POST /payments/%s%s accepted", v, p)
			}
		}
		if status, _ := c.call("GET", "/payments/"+v+"/tokens/t", nil); status != 422 {
			t.Fatal("a payment token was found")
		}
	}
	if status, res := c.call("GET", "/payments/v4/subscription", nil); status != 422 || res["Code"].(float64) != 22110 {
		t.Fatalf("v4 subscription: %d %v", status, res)
	}
	c.ok("GET", "/payments/v5/subscription", nil)
	if st := c.ok("GET", "/payments/v6/status/apple", nil)["PaymentMethods"].(J)["InApp"].(J); st["State"].(float64) != 0 {
		t.Fatalf("v6 status: %v", st)
	}
	if status, _ := c.call("PUT", "/payments/v5/subscription/renew", J{}); status != 422 {
		t.Fatal("subscription renewed")
	}
	if status, _ := c.call("GET", "/payments/v5/resources/icons/x.svg", nil); status != 422 {
		t.Fatal("a plan icon was served")
	}
	if p := c.ok("GET", "/payments/v4/plans/default", nil)["Plans"].(J); p["Name"] != "free" {
		t.Fatalf("default plan: %v", p)
	}
	c.ok("GET", "/payments/v4/subscription/latest", nil)
	c.ok("GET", "/contacts/v4/emails", nil)
	if status, _ := c.call("GET", "/core/v4/users/delete", nil); status != 422 {
		t.Fatal("account deletion pre-check passed")
	}
	if status, _ := c.call("GET", "/core/v4/captcha?Token=x", nil); status != 200 {
		t.Fatal("captcha page missing")
	}
	c.ok("GET", "/payments/v5/plans", nil)

	// A plain account's organization; no org keys, logo or pending devices.
	if o := c.ok("GET", "/core/v4/organizations", nil)["Organization"].(J); o["HasKeys"].(float64) != 0 || o["MaxMembers"].(float64) != 1 {
		t.Fatalf("organization: %v", o)
	}
	c.ok("GET", "/core/v4/organizations/settings", nil)
	for _, p := range []string{"/core/v4/organizations/keys", "/core/v4/organizations/keys/signature", "/core/v4/organizations/logo/x", "/core/v4/members/me/unprivatize"} {
		if status, _ := c.call("GET", p, nil); status != 422 {
			t.Fatalf("GET %s succeeded", p)
		}
	}
	c.ok("GET", "/core/v4/members/devices/pending", nil)
	c.ok("DELETE", "/core/v4/pushes/x", nil)
	for _, p := range []string{"POST /auth/v4/devices", "POST /auth/v4/devices/d", "POST /auth/v4/devices/d/associate", "PUT /auth/v4/devices/d/admin",
		"PUT /auth/v4/devices/d/reject", "DELETE /auth/v4/devices/d"} {
		m, path, _ := cut(p)
		if status, _ := c.call(m, path, J{}); status != 422 {
			t.Fatalf("%s succeeded", p)
		}
	}
	if status, _ := (&client{t: t, base: c.base}).call("POST", "/vpn/v1/business/mdm-login", J{"MdmToken": "x", "Group": "g"}); status != 422 {
		t.Fatal("MDM login succeeded")
	}
}

func cut(s string) (string, string, bool) {
	for i := range s {
		if s[i] == ' ' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}
