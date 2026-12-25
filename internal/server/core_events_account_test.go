package server_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
)

// sameJSON reports whether a and b encode to the same JSON.
func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// v6Items returns a v6 list ([{ID, Action}]) as ID -> Action, and fails if
// an item carries anything else.
func v6Items(t *testing.T, page J, key string) map[string]float64 {
	t.Helper()
	list, _ := page[key].([]any)
	out := map[string]float64{}
	for _, it := range list {
		m := it.(J)
		if len(m) != 2 {
			t.Fatalf("v6 %s item %v: want only ID and Action", key, m)
		}
		out[m["ID"].(string)] = m["Action"].(float64)
	}
	return out
}

// TestCoreEventsSettingsAndAddresses checks that changes to a user's
// settings (2FA included), addresses and address keys reach their own core
// stream, in the v5 layout (the objects themselves, as GET /core/v4/settings
// and GET /core/v4/addresses show them) and in the v6 one (their IDs), and
// nobody else's.
func TestCoreEventsSettingsAndAddresses(t *testing.T) {
	alice, st := newAlice(t)
	if _, err := account.Create(st, account.Params{Name: "bob", Email: "bob@example.test", Password: []byte("password bob"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	bob := &client{t: t, base: alice.base}
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	aliceID := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string)
	cur := alice.ok("GET", "/core/v5/events/latest", nil)["EventID"].(string)
	bobCur := bob.ok("GET", "/core/v6/events/latest", nil)["EventID"].(string)

	// expect polls alice's stream in both layouts from the same cursor and
	// checks which kinds of change each names.
	expect := func(what string, settings bool, addrActions map[string]float64) J {
		t.Helper()
		v5, next := alice.coreEvents("v5", cur)
		v6, next6 := alice.coreEvents("v6", cur)
		if next6 != next {
			t.Fatalf("%s: v5 cursor %s, v6 cursor %s", what, next, next6)
		}
		if (v5["UserSettings"] != nil) != settings {
			t.Fatalf("%s: v5 UserSettings %v", what, v5["UserSettings"])
		}
		if settings {
			if !sameJSON(v5["UserSettings"], alice.ok("GET", "/core/v4/settings", nil)["UserSettings"]) {
				t.Fatalf("%s: v5 UserSettings differ from GET /core/v4/settings: %v", what, v5["UserSettings"])
			}
			if got := v6Items(t, v6, "UserSettings"); !reflect.DeepEqual(got, map[string]float64{aliceID: 2}) {
				t.Fatalf("%s: v6 UserSettings %v", what, v6["UserSettings"])
			}
		} else if v6["UserSettings"] != nil {
			t.Fatalf("%s: v6 UserSettings %v", what, v6["UserSettings"])
		}
		if got := v6Items(t, v6, "Addresses"); !reflect.DeepEqual(got, addrActions) {
			t.Fatalf("%s: v6 Addresses %v, want %v", what, v6["Addresses"], addrActions)
		}
		list, _ := v5["Addresses"].([]any)
		if len(list) != len(addrActions) {
			t.Fatalf("%s: v5 Addresses %v, want %v", what, v5["Addresses"], addrActions)
		}
		current := map[string]any{}
		for _, a := range alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any) {
			current[a.(J)["ID"].(string)] = a
		}
		for _, it := range list {
			e := it.(J)
			id := e["ID"].(string)
			if e["Action"].(float64) != addrActions[id] {
				t.Fatalf("%s: v5 address event %v, want action %v", what, e, addrActions[id])
			}
			if addrActions[id] == 0 {
				if e["Address"] != nil {
					t.Fatalf("%s: deleted address carries %v", what, e["Address"])
				}
			} else if !sameJSON(e["Address"], current[id]) {
				t.Fatalf("%s: v5 Address differs from GET /core/v4/addresses: %v", what, e["Address"])
			}
		}
		if v6["User"] != nil || v6["Organization"] != nil {
			t.Fatalf("%s: v6 carries v5 objects: %v", what, v6)
		}
		cur = next
		// Each change is announced once.
		if again, _ := alice.coreEvents("v5", cur); again["UserSettings"] != nil || again["Addresses"] != nil {
			t.Fatalf("%s announced twice: %v", what, again)
		}
		// Bob's stream never hears of alice's account.
		for _, ver := range []string{"v5", "v6"} {
			page, next := bob.coreEvents(ver, bobCur)
			if next != bobCur || page["UserSettings"] != nil || page["Addresses"] != nil || page["User"] != nil || page["Users"] != nil {
				t.Fatalf("%s reached bob's %s stream: %v", what, ver, page)
			}
		}
		return v5
	}
	none := map[string]float64{}

	expect("nothing", false, none)

	// A setting.
	alice.ok("PUT", "/core/v4/settings/locale", J{"Locale": "fr_FR"})
	if v5 := expect("locale", true, none); v5["UserSettings"].(J)["Locale"] != "fr_FR" {
		t.Fatalf("locale not in the event: %v", v5["UserSettings"])
	}

	// An address's settings.
	addr := alice.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	alice.ok("PUT", "/core/v4/addresses/"+addrID, J{"DisplayName": "Alice A."})
	if v5 := expect("display name", false, map[string]float64{addrID: 2}); v5["Addresses"].([]any)[0].(J)["Address"].(J)["DisplayName"] != "Alice A." {
		t.Fatalf("display name not in the event: %v", v5["Addresses"])
	}

	// A new address key: the event carries the address with both keys.
	userKey, err := alice.unlockUserKey("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	primaryID := addr["Keys"].([]any)[0].(J)["ID"].(string)
	primaryPub := addr["Keys"].([]any)[0].(J)["PublicKey"].(string)
	primaryKey := v3Key(t, unlockedAddressKeys(t, alice, userKR, addrID)[primaryID])
	second, err := crypto.GenerateKey("alice@example.test", "alice@example.test", "x25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	secondPub, _ := second.GetArmoredPublicKey()
	arm, token, sig := tokenFor(t, userKR, second)
	alice.ok("POST", "/core/v4/keys/address", merge(J{
		"AddressID": addrID, "PrivateKey": arm, "Token": token, "Signature": sig, "Primary": 0,
		"SignedKeyList": signedKeyListOf(t, []sklEntry{{primaryPub, 1, 3}, {secondPub, 0, 3}}, primaryKey),
	}, alice.proof("correct horse")))
	if v5 := expect("address key", false, map[string]float64{addrID: 2}); len(v5["Addresses"].([]any)[0].(J)["Address"].(J)["Keys"].([]any)) != 2 {
		t.Fatalf("new key not in the event: %v", v5["Addresses"])
	}

	// Two-factor authentication lives in its own tables (after the key above,
	// whose password proof would now need a second factor).
	enableTOTP(t, alice, totpStep())
	if v5 := expect("2FA", true, none); v5["UserSettings"].(J)["2FA"].(J)["Enabled"] != 1.0 {
		t.Fatalf("2FA not in the event: %v", v5["UserSettings"])
	}

	// Bob's changes stay on bob's stream (expect checks alice's is quiet
	// for bob; here the reverse).
	bob.ok("PUT", "/core/v4/settings/locale", J{"Locale": "de_DE"})
	if page, _ := alice.coreEvents("v5", cur); page["UserSettings"] != nil {
		t.Fatalf("bob's setting reached alice: %v", page)
	}
	if page, next := bob.coreEvents("v5", bobCur); page["UserSettings"].(J)["Locale"] != "de_DE" {
		t.Fatalf("bob's own setting: %v", page)
	} else {
		bobCur = next
	}

	// An address the user no longer has (here moved to bob) is named for
	// deletion on alice's stream, without its contents, and appears on
	// bob's with them.
	bobID := bob.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string)
	if _, err := st.DB.Exec(`UPDATE addresses SET user_id=? WHERE id=?`, bobID, addrID); err != nil {
		t.Fatal(err)
	}
	bobPage, bobNext := bob.coreEvents("v5", bobCur)
	moved, _ := bobPage["Addresses"].([]any)
	if len(moved) != 1 || moved[0].(J)["ID"] != addrID || moved[0].(J)["Action"] != 2.0 || moved[0].(J)["Address"] == nil {
		t.Fatalf("bob's stream after the move: %v", bobPage["Addresses"])
	}
	bobCur = bobNext
	expect("address removed", false, map[string]float64{addrID: 0})
}

// TestCoreEventsV6Layout checks the parts of the v6 layout that are not
// lists of changed objects: the cursor, More and Refresh, and that kinds v6
// carries on streams of its own leave the core answer alone.
func TestCoreEventsV6Layout(t *testing.T) {
	alice, st := newAlice(t)
	aliceID := alice.ok("GET", "/core/v4/users", nil)["User"].(J)["ID"].(string)
	latest := alice.ok("GET", "/core/v6/events/latest", nil)["EventID"].(string)
	if v5 := alice.ok("GET", "/core/v5/events/latest", nil)["EventID"]; v5 != latest {
		t.Fatalf("v6 latest %v, v5 latest %v", latest, v5)
	}

	// A cursor the server never issued: Refresh is the bitmask, as numbers
	// (the C# SDK reads More and Refresh as integers).
	for _, bad := range []string{"999999999", "nope"} {
		r := alice.ok("GET", "/core/v6/events/"+bad, nil)
		if r["Refresh"] != 255.0 || r["More"] != 0.0 || r["EventID"] == "" {
			t.Fatalf("v6 bad cursor %q: %v", bad, r)
		}
	}

	// Contacts, a share and the organization changed. v5 asks for a
	// contacts reload; v6 must not, since a true Refresh makes the Account
	// app reload the page, and contacts have their own v6 stream.
	for _, kind := range []int{4, 2, 3} {
		if _, err := st.DB.Exec(`INSERT INTO user_events(user_id,kind,target,created) VALUES(?,?,'',?)`, aliceID, kind, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	v5 := alice.ok("GET", "/core/v5/events/"+latest, nil)
	if v5["Refresh"] != 2.0 || v5["DriveShareRefresh"] == nil || v5["Organization"] == nil {
		t.Fatalf("v5 page: %v", v5)
	}
	v6, next := alice.coreEvents("v6", latest)
	if next == latest || v6["DriveShareRefresh"] != nil || v6["Organization"] != nil || v6["Labels"] != nil {
		t.Fatalf("v6 page: %v", v6)
	}
	orgs := v6Items(t, v6, "Organizations")
	if len(orgs) != 1 {
		t.Fatalf("v6 Organizations: %v", v6["Organizations"])
	}
	for id, action := range orgs {
		if id != v5["Organization"].(J)["ID"] || action != 2 {
			t.Fatalf("v6 Organizations %v, organization %v", orgs, v5["Organization"].(J)["ID"])
		}
	}

	// A full page says so with More: 1.
	for i := 0; i < 101; i++ {
		if _, err := st.DB.Exec(`INSERT INTO user_events(user_id,kind,target,created) VALUES(?,2,'',?)`, aliceID, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if r := alice.ok("GET", "/core/v6/events/"+next, nil); r["More"] != 1.0 || r["Refresh"] != 0.0 {
		t.Fatalf("v6 full page: More %v Refresh %v", r["More"], r["Refresh"])
	}
}

// TestCoreEventsSnapshotUpgrade checks a snapshot from before settings and
// addresses were compared: the first look records them without an event,
// so an upgrade does not announce every user's settings at once, and the
// next change is announced.
func TestCoreEventsSnapshotUpgrade(t *testing.T) {
	alice, st := newAlice(t)
	cur := alice.ok("GET", "/core/v4/events/latest", nil)["EventID"].(string)
	if _, err := st.DB.Exec(`UPDATE user_snapshots SET settings='', addresses=''`); err != nil {
		t.Fatal(err)
	}
	page, cur := alice.coreEvents("v5", cur)
	if page["UserSettings"] != nil || page["Addresses"] != nil || page["User"] != nil {
		t.Fatalf("first look announced: %v", page)
	}
	alice.ok("PUT", "/core/v4/settings/dateformat", J{"DateFormat": 2})
	if page, _ := alice.coreEvents("v5", cur); page["UserSettings"].(J)["DateFormat"] != 2.0 || page["User"] != nil {
		t.Fatalf("after the first look: %v", page)
	}
}
