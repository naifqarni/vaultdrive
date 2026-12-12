package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/kt"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// ktProof is a proof from the proof route, checked the way the web client
// checks it (verifyProofs.ts): the VRF proof against the server's VRF key,
// then the path up to the epoch's tree hash.
type ktProof struct {
	t      *testing.T
	pub    []byte
	email  string
	rev    int
	proof  J
	output []byte
}

func (p ktProof) neighbors() [kt.Depth]*[kt.KeyLen]byte {
	var n [kt.Depth]*[kt.KeyLen]byte
	list := p.proof["Neighbors"].([]any)
	if len(list) != kt.Depth {
		p.t.Fatalf("%d neighbors", len(list))
	}
	for i, v := range list {
		if v == nil {
			continue
		}
		b, err := hex.DecodeString(v.(string))
		if err != nil || len(b) != kt.KeyLen {
			p.t.Fatalf("neighbor %d: %v", i, v)
		}
		n[i] = (*[kt.KeyLen]byte)(b)
	}
	return n
}

func ktGetProof(t *testing.T, c *client, pub []byte, epoch int, email string, rev int) ktProof {
	t.Helper()
	proof := c.ok("GET", fmt.Sprintf("/kt/v1/epochs/%d/proof?Identifier=%s&Revision=%d", epoch, url.QueryEscape(email), rev), nil)["Proof"].(J)
	verifier, _ := hex.DecodeString(proof["Verifier"].(string))
	out, err := kt.Verify(pub, []byte(kt.CanonicalEmail(email)), verifier)
	if err != nil {
		t.Fatalf("VRF proof for %s: %v", email, err)
	}
	return ktProof{t, pub, email, rev, proof, out}
}

func treeHash(t *testing.T, e J) [kt.KeyLen]byte {
	b, err := hex.DecodeString(e["TreeHash"].(string))
	if err != nil || len(b) != kt.KeyLen {
		t.Fatalf("tree hash %v", e["TreeHash"])
	}
	return [kt.KeyLen]byte(b)
}

// exists checks an existence proof of a list with its data and MinEpochID.
func (p ktProof) exists(epoch J, data string, minEpoch int) {
	p.t.Helper()
	if p.proof["Type"] != 1.0 {
		p.t.Fatalf("revision %d: proof type %v, want existence", p.rev, p.proof["Type"])
	}
	leaf := kt.LeafValue([]byte(data), uint32(minEpoch))
	if !kt.VerifyNeighbors(p.neighbors(), treeHash(p.t, epoch), kt.LeafKey(p.output, uint32(p.rev)), leaf, false) {
		p.t.Fatalf("revision %d: existence proof does not reach the tree hash", p.rev)
	}
}

// absent checks an absence proof; all says no revision of the address is in
// the tree (verifyProofOfAbsenceForAllRevision).
func (p ktProof) absent(epoch J, all bool) {
	p.t.Helper()
	if p.proof["Type"] != 0.0 {
		p.t.Fatalf("revision %d: proof type %v, want absence", p.rev, p.proof["Type"])
	}
	n := p.neighbors()
	if !kt.VerifyNeighbors(n, treeHash(p.t, epoch), kt.LeafKey(p.output, uint32(p.rev)), [kt.KeyLen]byte{}, true) {
		p.t.Fatalf("revision %d: absence proof does not reach the tree hash", p.rev)
	}
	if all {
		for i := 224; i < kt.Depth; i++ {
			if n[i] != nil {
				p.t.Fatalf("revision %d: the address has revisions in the tree", p.rev)
			}
		}
	}
}

func checkChain(t *testing.T, e J, prev string) {
	t.Helper()
	p, _ := hex.DecodeString(prev)
	tree := treeHash(t, e)
	chain := sha256.Sum256(append(p, tree[:]...))
	if e["PrevChainHash"] != prev || e["ChainHash"] != hex.EncodeToString(chain[:]) {
		t.Fatalf("epoch %v: chain %v after %v", e["EpochID"], e["ChainHash"], e["PrevChainHash"])
	}
}

func TestKeyTransparencyEpochs(t *testing.T) {
	c, st, srv := newServerWith(t, server.Config{})
	ctx := context.Background()
	for _, n := range []string{"alice", "bob"} {
		if _, err := account.Create(st, account.Params{Name: n, Email: n + "@example.test", Password: []byte("password " + n), MaxSpace: 1 << 30}); err != nil {
			t.Fatal(err)
		}
	}
	if status, res := c.login("alice", "password alice"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	bob := &client{t: t, base: c.base}
	if status, res := bob.login("bob", "password bob"); status != 200 {
		t.Fatalf("login: %v", res)
	}
	seed, err := st.Secret("kt-vrf-key")
	if err != nil {
		t.Fatal(err)
	}
	vrf, err := kt.NewVRFKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	pub := vrf.Public()

	// No epochs yet.
	if e := c.ok("GET", "/kt/epochs", nil); e["Total"] != 0.0 || len(e["Epochs"].([]any)) != 0 {
		t.Fatalf("epochs before the first: %v", e)
	}
	c.refused("GET", "/kt/epochs/1", nil, 422, 2501)
	c.refused("GET", "/kt/v1/epochs/1/proof?Identifier=alice@example.test&Revision=1", nil, 422, 2501)

	// Alice publishes a list; it waits for the next epoch.
	userKey, err := c.unlockUserKey("password alice")
	if err != nil {
		t.Fatal(err)
	}
	userKR, _ := crypto.NewKeyRing(userKey)
	addr := c.ok("GET", "/core/v4/addresses", nil)["Addresses"].([]any)[0].(J)
	addrID := addr["ID"].(string)
	key := addr["Keys"].([]any)[0].(J)
	pubKey := key["PublicKey"].(string)
	signer := v3Key(t, unlockedAddressKeys(t, c, userKR, addrID)[key["ID"].(string)])
	skl1 := signedKeyListOf(t, []sklEntry{{pubKey, 1, 3}}, signer)
	got := c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": skl1})["SignedKeyList"].(J)
	if got["Revision"] != 1.0 || got["ExpectedMinEpochID"] != 1.0 || got["MinEpochID"] != nil || got["MaxEpochID"] != nil {
		t.Fatalf("published list: %v", got)
	}

	// Epoch 1 takes it in.
	if id, err := srv.KTEpoch(ctx); err != nil || id != 1 {
		t.Fatalf("epoch: %d %v", id, err)
	}
	list := c.ok("GET", "/kt/epochs", nil)
	if list["Total"] != 1.0 {
		t.Fatalf("epochs: %v", list)
	}
	e1 := list["Epochs"].([]any)[0].(J)
	checkChain(t, e1, strings.Repeat("0", 64))
	if e1["EpochID"] != 1.0 || e1["ClaimedTime"].(float64) < 1e12 || e1["Certificate"] != "" {
		t.Fatalf("epoch 1: %v", e1)
	}
	if one := c.ok("GET", "/kt/epochs/1", nil); one["ChainHash"] != e1["ChainHash"] || one["TreeHash"] != e1["TreeHash"] {
		t.Fatalf("epoch 1 by ID: %v", one)
	}
	l := c.ok("GET", "/core/v4/keys/signedkeylists?AfterRevision=0&Identifier=alice@example.test", nil)["SignedKeyLists"].([]any)[0].(J)
	if l["MinEpochID"] != 1.0 || l["MaxEpochID"] != 1.0 {
		t.Fatalf("list after epoch 1: %v", l)
	}
	ktGetProof(t, c, pub, 1, "alice@example.test", 1).exists(e1, skl1["Data"].(string), 1)
	ktGetProof(t, c, pub, 1, "alice@example.test", 2).absent(e1, false)
	// The client sends the canonical form, and any spelling of the same
	// address gets the same proof.
	ktGetProof(t, c, pub, 1, "Alice@Example.test", 1).exists(e1, skl1["Data"].(string), 1)
	ktGetProof(t, c, pub, 1, "a.lice+x@example.test", 1).exists(e1, skl1["Data"].(string), 1)
	// Bob can check Alice's address, as he can read her keys.
	ktGetProof(t, bob, pub, 1, "alice@example.test", 1).exists(e1, skl1["Data"].(string), 1)
	// Bob has no list yet: his own address is absent, every revision.
	ktGetProof(t, bob, pub, 1, "bob@example.test", 1).absent(e1, true)

	// A second list, then two epochs: the first list keeps the epochs it was
	// latest in, the second is in both.
	skl2 := signedKeyListOf(t, []sklEntry{{pubKey, 1, 7}}, signer) // new data: bit 4 is not kept
	if r := c.ok("POST", "/core/v4/keys/signedkeylists", J{"AddressID": addrID, "SignedKeyList": skl2})["SignedKeyList"].(J); r["Revision"] != 2.0 || r["ExpectedMinEpochID"] != 2.0 {
		t.Fatalf("second list: %v", r)
	}
	for want := int64(2); want <= 3; want++ {
		if id, err := srv.KTEpoch(ctx); err != nil || id != want {
			t.Fatalf("epoch: %d %v", id, err)
		}
	}
	list = c.ok("GET", "/kt/epochs", nil)
	epochs := list["Epochs"].([]any)
	if list["Total"] != 3.0 || len(epochs) != 3 || epochs[0].(J)["EpochID"] != 3.0 || epochs[2].(J)["EpochID"] != 1.0 {
		t.Fatalf("epochs, newest first: %v", list)
	}
	e2, e3 := epochs[1].(J), epochs[0].(J)
	checkChain(t, e2, e1["ChainHash"].(string))
	checkChain(t, e3, e2["ChainHash"].(string))
	if e3["TreeHash"] != e2["TreeHash"] || e2["TreeHash"] == e1["TreeHash"] {
		t.Fatalf("tree hashes: %v %v %v", e1["TreeHash"], e2["TreeHash"], e3["TreeHash"])
	}
	lists := c.ok("GET", "/core/v4/keys/signedkeylists?AfterRevision=0&Identifier=alice@example.test", nil)["SignedKeyLists"].([]any)
	if r1, r2 := lists[0].(J), lists[1].(J); r1["MinEpochID"] != 1.0 || r1["MaxEpochID"] != 1.0 || r2["MinEpochID"] != 2.0 || r2["MaxEpochID"] != 3.0 {
		t.Fatalf("lists after epoch 3: %v", lists)
	}
	ktGetProof(t, c, pub, 3, "alice@example.test", 1).exists(e3, skl1["Data"].(string), 1)
	ktGetProof(t, c, pub, 3, "alice@example.test", 2).exists(e3, skl2["Data"].(string), 2)
	ktGetProof(t, c, pub, 3, "alice@example.test", 3).absent(e3, false)
	// An older epoch's proofs are against its own tree.
	ktGetProof(t, c, pub, 1, "alice@example.test", 2).absent(e1, false)
	ktGetProof(t, c, pub, 2, "alice@example.test", 2).exists(e2, skl2["Data"].(string), 2)

	// Paging, newest first.
	if p := c.ok("GET", "/kt/epochs?PageSize=1&Page=1", nil)["Epochs"].([]any); len(p) != 1 || p[0].(J)["EpochID"] != 2.0 {
		t.Fatalf("page 1: %v", p)
	}
	if p := c.ok("GET", "/kt/epochs?SinceEpochID=2", nil); p["Total"] != 1.0 || p["Epochs"].([]any)[0].(J)["EpochID"] != 3.0 {
		t.Fatalf("since 2: %v", p)
	}
	c.refused("GET", "/kt/epochs?PageSize=-1", nil, 422, 2001)
	c.refused("GET", "/kt/epochs?Page=x", nil, 422, 2001)

	// Android's paths.
	if p := c.ok("GET", "/kt/v1/epochs", nil); p["Total"] != 3.0 {
		t.Fatalf("android epochs: %v", p)
	}
	if e := c.ok("GET", "/kt/v1/epochs/2", nil); e["ChainHash"] != e2["ChainHash"] {
		t.Fatalf("android epoch: %v", e)
	}
	if p := c.ok("GET", "/kt/v1/epochs/3/proof/alice@example.test?Revision=2", nil)["Proof"].(J); p["Type"] != 1.0 {
		t.Fatalf("android proof: %v", p)
	}

	// Bad requests.
	for _, path := range []string{"/kt/epochs/0", "/kt/epochs/x", "/kt/epochs/4", "/kt/v1/epochs/9/proof?Identifier=alice@example.test&Revision=1"} {
		c.refused("GET", path, nil, 422, 2501)
	}
	c.refused("GET", "/kt/v1/epochs/1/proof?Revision=1", nil, 422, 2001)
	c.refused("GET", "/kt/v1/epochs/1/proof?Identifier=alice@example.test&Revision=-1", nil, 422, 2001)
	c.refused("GET", "/kt/v1/epochs/1/proof?Identifier=alice@example.test&Revision=65536", nil, 422, 2001)
	c.refused("GET", "/kt/v1/epochs/1/proof?Identifier="+strings.Repeat("a", 600)+"&Revision=1", nil, 422, 2001)
	// An address nobody has, or a non-ASCII one, gets the unknown-address
	// answer rather than a proof.
	c.refused("GET", "/kt/v1/epochs/1/proof?Identifier=nobody@example.test&Revision=1", nil, 422, 33102)
	c.refused("GET", "/kt/v1/epochs/1/proof?Identifier=%C3%A9@example.test&Revision=1", nil, 422, 33102)
	// Signed out, nothing.
	anon := &client{t: t, base: c.base}
	if status, _ := anon.call("GET", "/kt/epochs", nil); status != 401 {
		t.Fatalf("signed out: %d", status)
	}

	// More epochs than the tree cache holds, asked for in turn: every
	// answer stays right as trees are dropped and built again.
	for want := int64(4); want <= 7; want++ {
		if id, err := srv.KTEpoch(ctx); err != nil || id != want {
			t.Fatalf("epoch: %d %v", id, err)
		}
	}
	for round := 0; round < 2; round++ {
		for e := 1; e <= 7; e++ {
			ep := c.ok("GET", fmt.Sprintf("/kt/epochs/%d", e), nil)
			if e == 1 {
				ktGetProof(t, c, pub, e, "alice@example.test", 2).absent(ep, false)
			} else {
				ktGetProof(t, c, pub, e, "alice@example.test", 2).exists(ep, skl2["Data"].(string), 2)
			}
		}
	}

	if dir := os.Getenv("KT_CLIENT_FIXTURES"); dir != "" {
		writeKTClientFixtures(t, dir, c, pub, e3, skl1["Data"].(string), skl2["Data"].(string))
	}
}

// writeKTClientFixtures writes proofs from the routes in the shape of
// internal/kt/testdata/{vrf,tree}.json, for the web client's own code to
// check: KT_CLIENT_FIXTURES=/tmp/ktfx go test -run TestKeyTransparencyEpochs,
// then node internal/kt/testdata/vrf_client.mjs /tmp/ktfx/vrf.json and
// node internal/kt/testdata/tree_client.mjs /tmp/ktfx/tree.json.
func writeKTClientFixtures(t *testing.T, dir string, c *client, pub []byte, e3 J, data1, data2 string) {
	type vec struct{ Alpha, Proof, Output string }
	type tp struct {
		VRFOutput  string
		Neighbors  []any
		Revision   int
		Content    string `json:",omitempty"`
		MinEpochID int    `json:",omitempty"`
	}
	vrfFx := struct {
		Public  string
		Vectors []vec
	}{Public: hex.EncodeToString(pub)}
	treeFx := struct {
		TreeHash string
		Proofs   []tp
	}{TreeHash: e3["TreeHash"].(string)}
	for _, q := range []struct {
		email   string
		rev     int
		content string
		min     int
	}{{"alice@example.test", 1, data1, 1}, {"alice@example.test", 2, data2, 2}, {"alice@example.test", 3, "", 0}, {"bob@example.test", 1, "", 0}} {
		p := ktGetProof(t, c, pub, 3, q.email, q.rev)
		vrfFx.Vectors = append(vrfFx.Vectors, vec{kt.CanonicalEmail(q.email), p.proof["Verifier"].(string), hex.EncodeToString(p.output)})
		treeFx.Proofs = append(treeFx.Proofs, tp{hex.EncodeToString(p.output), p.proof["Neighbors"].([]any), q.rev, q.content, q.min})
	}
	for name, v := range map[string]any{"vrf.json": vrfFx, "tree.json": treeFx} {
		b, _ := json.MarshalIndent(v, "", " ")
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestKeyTransparencyWhoIsIncluded covers the lists an epoch leaves out: of
// an address whose canonical form another address already holds, of
// outside addresses an organization attached without proof, and of guests.
func TestKeyTransparencyWhoIsIncluded(t *testing.T) {
	_, st, srv := newServerWith(t, server.Config{})
	ctx := context.Background()
	ids := map[string]string{}
	// A second spelling of jdoe can no longer be created...
	if _, err := account.Create(st, account.Params{Name: "jdoe", Email: "jdoe@example.test", Password: []byte("password 1"), MaxSpace: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := account.Create(st, account.Params{Name: "jxdoe", Email: "J.Doe+x@example.test", Password: []byte("password 1"), MaxSpace: 1 << 30}); err == nil {
		t.Fatal("another spelling of jdoe@ was created")
	}
	// ... but a server may have one from before, made here by renaming.
	for _, n := range []string{"jdoe", "j.doe", "outsider", "guest"} {
		email := n + "@example.test"
		if n == "j.doe" {
			email = "jxdoe@example.test"
		}
		if n == "jdoe" {
			var addrID string
			if err := st.SystemQ("test").QueryRow(`SELECT id FROM addresses WHERE email='jdoe@example.test'`).Scan(&addrID); err != nil {
				t.Fatal(err)
			}
			ids[n] = addrID
			if _, err := st.SystemQ("test").Exec(`INSERT INTO signed_key_lists(address_id, revision, data, signature, created) VALUES(?,1,'[]','sig',0)`, addrID); err != nil {
				t.Fatal(err)
			}
			continue
		}
		userID, err := account.Create(st, account.Params{Name: strings.ReplaceAll(n, ".", "x"), Email: email, Password: []byte("password 1"), MaxSpace: 1 << 30})
		if err != nil {
			t.Fatal(err)
		}
		var addrID string
		if err := st.SystemQ("test").QueryRow(`SELECT id FROM addresses WHERE user_id=?`, userID).Scan(&addrID); err != nil {
			t.Fatal(err)
		}
		ids[n] = addrID
		// The list's contents do not matter here: the routes check lists, the
		// epoch only takes them in.
		if _, err := st.SystemQ("test").Exec(`INSERT INTO signed_key_lists(address_id, revision, data, signature, created) VALUES(?,1,'[]','sig',0)`, addrID); err != nil {
			t.Fatal(err)
		}
	}
	q := st.SystemQ("test")
	if _, err := q.Exec(`UPDATE addresses SET email='j.doe@example.test' WHERE id=?`, ids["j.doe"]); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(`UPDATE addresses SET unvouched=1 WHERE id=?`, ids["outsider"]); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(`UPDATE addresses SET email='guest:org1:guest@example.test' WHERE id=?`, ids["guest"]); err != nil {
		t.Fatal(err)
	}
	// jdoe's list comes first (the lists are taken in by address ID, so make
	// sure of the order by taking jdoe's alone first).
	if _, err := q.Exec(`UPDATE signed_key_lists SET min_epoch_id=0 WHERE address_id<>?`, ids["jdoe"]); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.KTEpoch(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Exec(`UPDATE signed_key_lists SET min_epoch_id=NULL WHERE address_id<>?`, ids["jdoe"]); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.KTEpoch(ctx); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]bool{"jdoe": true, "j.doe": false, "outsider": false, "guest": false} {
		var minEpoch *int64
		if err := q.QueryRow(`SELECT min_epoch_id FROM signed_key_lists WHERE address_id=?`, ids[n]).Scan(&minEpoch); err != nil {
			t.Fatal(err)
		}
		if (minEpoch != nil) != want {
			t.Errorf("%s: included %v, want %v", n, minEpoch != nil, want)
		}
	}
	var leaves int
	if err := q.QueryRow(`SELECT COUNT(*) FROM kt_leaves`).Scan(&leaves); err != nil || leaves != 1 {
		t.Fatalf("leaves: %d %v", leaves, err)
	}

	// Once in the tree, the canonical address stays taken, even after the
	// address that held it is gone (here renamed away).
	vrf, err := account.LoadVRFKey(st.Secret)
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"jdoe", "j.doe"} {
		if _, err := q.Exec(`UPDATE addresses SET email=? WHERE id=?`, fmt.Sprintf("gone%d@example.test", i), ids[n]); err != nil {
			t.Fatal(err)
		}
	}
	for email, want := range map[string]bool{"jdoe@example.test": true, "J_Doe+y@Example.test": true, "jdoe@other.test": false, "jdoe2@example.test": false} {
		if taken, err := account.AddressTaken(q, vrf, email); err != nil || taken != want {
			t.Errorf("%s taken: %v %v, want %v", email, taken, err, want)
		}
	}
}
