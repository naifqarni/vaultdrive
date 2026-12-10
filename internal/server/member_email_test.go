package server_test

import (
	"testing"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// Admins name new users by any email address, such as a work address: the
// plan has external members and no mail domain, which makes the Account app
// ask for an "Email" rather than a new address on the server's domain.
func TestMemberWithEmail(t *testing.T) {
	alice, _ := newAlice(t)
	org := entitlementNames(t, alice.ok("GET", "/core/v5/entitlements", nil)["OrganizationEntitlements"])
	if _, ok := org["external-managed-members"]; !ok {
		t.Fatalf("no external-managed-members: %v", org)
	}
	if _, ok := org["custom-domain-addresses"]; ok {
		t.Fatalf("custom-domain-addresses would ask for an address on the domain: %v", org)
	}

	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	alice.ok("POST", "/core/v4/members/addresses/available", J{"Local": "Ali.Hassan+drive", "Domain": "Company.Example"})
	for _, bad := range []J{
		{"Local": "ali hassan", "Domain": "company.example"},
		{"Local": ".ali", "Domain": "company.example"},
		{"Local": "ali", "Domain": "company"},
		{"Local": "ali", "Domain": "-company.example"},
		{"Local": "", "Domain": "company.example"},
	} {
		alice.refused("POST", "/core/v4/members/addresses/available", bad, 422, 2001)
	}

	m := alice.ok("POST", "/core/v4/members", J{"Name": "Ali", "Private": 0, "MaxSpace": 1 << 20, "Auth": verifierFor(t, alice, "ali password")})["Member"].(J)
	id := m["ID"].(string)
	addr := alice.ok("POST", "/core/v4/members/"+id+"/addresses", J{"Local": "Ali.Hassan", "Domain": "Company.Example"})["Address"].(J)
	// An external address, as Proton calls a user's own email: not on a
	// domain of the organization, and not "orphan" either.
	if addr["Email"] != "ali.hassan@company.example" || addr["Type"].(float64) != 5 || addr["DomainID"] != nil {
		t.Fatalf("member address: %v", addr)
	}
	if l := alice.ok("GET", "/core/v4/members/"+id+"/addresses", nil)["Addresses"].([]any); len(l) != 1 || l[0].(J)["Type"].(float64) != 5 {
		t.Fatalf("member addresses: %v", l)
	}
	alice.refused("POST", "/core/v4/members/addresses/available", J{"Local": "ali.hassan", "Domain": "company.example"}, 409, 12107)
	alice.refused("POST", "/core/v4/members/"+id+"/addresses", J{"Local": "ALI.hassan", "Domain": "company.example"}, 409, 12107)

	// The user signs in with that email.
	ali := alice.as("", "")
	if status, res := ali.login("Ali.Hassan@company.example", "ali password"); status != 200 {
		t.Fatalf("sign in by email: %v", res)
	}
	if u := ali.ok("GET", "/core/v4/users", nil)["User"].(J); u["Name"] != "ali.hassan@company.example" {
		t.Fatalf("user: %v", u)
	}
}

// With -member-addresses domain, users get a new address on the server's
// domain instead, and admins may make them private.
func TestMemberAddressesOnDomain(t *testing.T) {
	alice, _ := newAliceWith(t, server.Config{MemberAddresses: server.MemberAddressesDomain})
	org := entitlementNames(t, alice.ok("GET", "/core/v5/entitlements", nil)["OrganizationEntitlements"])
	if _, ok := org["external-managed-members"]; ok {
		t.Fatalf("external-managed-members: %v", org)
	}
	if _, ok := org["custom-domain-addresses"]; !ok {
		t.Fatalf("no custom-domain-addresses: %v", org)
	}
	alice.ok("PUT", "/core/v4/users/unlock", alice.proof("correct horse"))
	dom := alice.ok("GET", "/core/v4/domains/available", nil)["Domains"].([]any)[0].(string)
	alice.ok("POST", "/core/v4/members/addresses/available", J{"Local": "ali", "Domain": dom})
	alice.refused("POST", "/core/v4/members/addresses/available", J{"Local": "ali", "Domain": "company.example"}, 422, 2001)
}
