package kt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
)

func testOutput(i int) []byte {
	h := sha256.Sum256([]byte(fmt.Sprint("address ", i)))
	return append(h[:], h[:]...) // 64 bytes, like a VRF output
}

func testLeaves(t *testing.T, n int) []Leaf {
	t.Helper()
	var leaves []Leaf
	for i := 0; i < n; i++ {
		for rev := uint32(1); rev <= uint32(1+i%3); rev++ {
			leaves = append(leaves, Leaf{LeafKey(testOutput(i), rev), LeafValue([]byte(fmt.Sprint("list ", i, rev)), 10+rev)})
		}
	}
	return leaves
}

func TestTreeProofs(t *testing.T) {
	if root := (&Tree{}).Root(); root != [KeyLen]byte{} {
		t.Fatal("an empty tree is not all zeros")
	}
	leaves := testLeaves(t, 40)
	tree, err := NewTree(leaves)
	if err != nil {
		t.Fatal(err)
	}
	root := tree.Root()
	for _, l := range leaves {
		p := tree.Prove(l.Key)
		if !p.Found || p.Value != l.Value || !VerifyNeighbors(p.Neighbors, root, l.Key, l.Value, false) {
			t.Fatalf("existence proof for %x does not verify", l.Key)
		}
		other := l.Value
		other[0] ^= 1
		if VerifyNeighbors(p.Neighbors, root, l.Key, other, false) {
			t.Fatal("a proof verified another value")
		}
	}
	// Absence: an address not in the tree, at revision 0, verifies from the
	// zero leaf, and its whole revision subtree is empty.
	absent := LeafKey(testOutput(1000), 0)
	p := tree.Prove(absent)
	if p.Found || !VerifyNeighbors(p.Neighbors, root, absent, [KeyLen]byte{}, true) {
		t.Fatal("absence proof does not verify")
	}
	for _, n := range p.Neighbors[224:] {
		if n != nil {
			t.Fatal("revision subtree of an absent address is not empty")
		}
	}
	// A revision that does not exist yet of an address that does.
	next := LeafKey(testOutput(0), 2)
	if p := tree.Prove(next); p.Found || !VerifyNeighbors(p.Neighbors, root, next, [KeyLen]byte{}, true) {
		t.Fatal("absence of a later revision does not verify")
	}
	if _, err := NewTree(append(leaves, leaves[0])); err == nil {
		t.Fatal("two leaves at one path")
	}
	// Order does not matter.
	rev := append([]Leaf(nil), leaves...)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	if t2, _ := NewTree(rev); t2.Root() != root {
		t.Fatal("root depends on leaf order")
	}
}

func TestLeafKeyMatchesClient(t *testing.T) {
	out := bytes.Repeat([]byte{0xab}, 64)
	// The client writes revision >>> 18 into the second revision byte.
	k := LeafKey(out, 0x01ABCDEF)
	if hex.EncodeToString(k[28:]) != "016acdef" {
		t.Fatalf("revision bytes %x", k[28:])
	}
}

// treeFixture is checked by the client's own verifyNeighbors and
// computeLeafValue (testdata/tree_client.mjs). UPDATE_TREE_FIXTURE=1 writes it.
type treeFixture struct {
	TreeHash string
	Proofs   []struct {
		VRFOutput  string
		Revision   uint32
		Content    string // "" for an absence proof
		MinEpochID uint32
		Neighbors  []*string
	}
}

func TestTreeMatchesClient(t *testing.T) {
	const path = "testdata/tree.json"
	if os.Getenv("UPDATE_TREE_FIXTURE") == "1" {
		var leaves []Leaf
		for i := 0; i < 12; i++ {
			leaves = append(leaves, Leaf{LeafKey(testOutput(i), 1), LeafValue([]byte(fmt.Sprint(`[{"list":`, i, `}]`)), 5)})
		}
		tree, _ := NewTree(leaves)
		root := tree.Root()
		fx := treeFixture{TreeHash: hex.EncodeToString(root[:])}
		add := func(out []byte, rev uint32, content string) {
			p := tree.Prove(LeafKey(out, rev))
			var ns []*string
			for _, n := range p.Neighbors {
				if n == nil {
					ns = append(ns, nil)
				} else {
					s := hex.EncodeToString(n[:])
					ns = append(ns, &s)
				}
			}
			fx.Proofs = append(fx.Proofs, struct {
				VRFOutput  string
				Revision   uint32
				Content    string
				MinEpochID uint32
				Neighbors  []*string
			}{hex.EncodeToString(out), rev, content, 5, ns})
		}
		for i := 0; i < 3; i++ {
			add(testOutput(i), 1, fmt.Sprint(`[{"list":`, i, `}]`))
		}
		add(testOutput(99), 0, "")
		b, _ := json.MarshalIndent(fx, "", " ")
		if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fx treeFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var leaves []Leaf
	for i := 0; i < 12; i++ {
		leaves = append(leaves, Leaf{LeafKey(testOutput(i), 1), LeafValue([]byte(fmt.Sprint(`[{"list":`, i, `}]`)), 5)})
	}
	tree, _ := NewTree(leaves)
	root := tree.Root()
	if hex.EncodeToString(root[:]) != fx.TreeHash {
		t.Fatal("tree hash differs from the one the client checked")
	}
}

func TestCanonicalEmail(t *testing.T) {
	for in, want := range map[string]string{
		"J.Doe+tag@Example.TEST": "jdoe@example.test",
		"j_d-o.e@example.test":   "jdoe@example.test",
		"a+b+c@x":                "a@x",
		"no-at-sign":             "noatsign",
		"a@b@c.test":             "a@b@c.test",
	} {
		if got := CanonicalEmail(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	// Non-ASCII is refused before any case folding: Go folds the Kelvin sign
	// to k and the dotted capital I to i, the client does not.
	for _, in := range []string{"\u212Aate@example.test", "\u0130sa@example.test", "\u00e9@example.test"} {
		if _, err := VRFInput(in); !errors.Is(err, ErrNotASCII) {
			t.Errorf("%q: %v", in, err)
		}
	}
	if in, err := VRFInput("J.Doe@Example.test"); err != nil || string(in) != "jdoe@example.test" {
		t.Errorf("VRFInput: %q %v", in, err)
	}
}
