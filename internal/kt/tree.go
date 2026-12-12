package kt

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
)

// The tree is Proton's sparse Merkle tree (verifyNeighbors in
// packages/key-transparency/lib/verification/verifyProofs.ts): 256 levels,
// one leaf per (address, revision) at the path VRF(email)[0:28] || revision.
// An empty subtree is 32 zero bytes, not a hash; any other node is
// SHA-256(left || right), with an empty child as zeros.

// KeyLen is the length of a path, a leaf and a node.
const KeyLen = 32

// Depth is the number of levels below the root.
const Depth = KeyLen * 8

// Leaf is one entry of the tree.
type Leaf struct {
	Key   [KeyLen]byte
	Value [KeyLen]byte
}

// LeafKey is the path of a revision of an address: the first 28 bytes of the
// address's VRF output, then the revision. The client writes the revision's
// second byte as revision >>> 18 (getMerkleTreePath), not >>> 16, and its
// proofs only verify at that path, so the server writes it the same way.
func LeafKey(vrfOutput []byte, revision uint32) [KeyLen]byte {
	var k [KeyLen]byte
	copy(k[:28], vrfOutput[:28])
	k[28] = byte(revision >> 24)
	k[29] = byte(revision >> 18)
	k[30] = byte(revision >> 8)
	k[31] = byte(revision)
	return k
}

// LeafValue is SHA-256(SHA-256(content) || minEpochID), where content is a
// signed key list's data or an obsolescence token, as the client computes it
// (computeLeafValue).
func LeafValue(content []byte, minEpochID uint32) [KeyLen]byte {
	inner := sha256.Sum256(content)
	var epoch [4]byte
	binary.BigEndian.PutUint32(epoch[:], minEpochID)
	return sha256.Sum256(append(inner[:], epoch[:]...))
}

// Tree is a sparse Merkle tree over a fixed set of leaves. It is read-only
// once built, so one tree can serve proofs to many requests at once.
type Tree struct {
	leaves []Leaf // sorted by key, keys unique
	// memo keeps the hashes of the nodes down to memoDepth, worked out once
	// when the tree is built, so a proof hashes only the small subtrees
	// below them instead of the whole tree.
	memo map[memoKey][KeyLen]byte
	root [KeyLen]byte
}

// memoDepth bounds the memo at about 2^(memoDepth+1) nodes however many
// leaves there are; below it a subtree holds few leaves.
const memoDepth = 16

// memoKey names a non-empty node by its depth and its first leaf.
type memoKey struct {
	depth uint16
	start int
}

// NewTree builds a tree. Two leaves with one key are an error.
func NewTree(leaves []Leaf) (*Tree, error) {
	sorted := slices.Clone(leaves)
	slices.SortFunc(sorted, func(a, b Leaf) int { return bytes.Compare(a.Key[:], b.Key[:]) })
	for i := 1; i < len(sorted); i++ {
		if sorted[i].Key == sorted[i-1].Key {
			return nil, errors.New("kt: two leaves at one path")
		}
	}
	t := &Tree{leaves: sorted, memo: map[memoKey][KeyLen]byte{}}
	t.root = t.build(0, len(sorted), 0)
	return t, nil
}

// build works out the node holding leaves[lo:hi] at depth, keeping it in the
// memo when it is shallow enough.
func (t *Tree) build(lo, hi, depth int) [KeyLen]byte {
	if depth > memoDepth || hi == lo {
		return hash(t.leaves[lo:hi], depth)
	}
	m := lo + split(t.leaves[lo:hi], depth)
	left, right := t.build(lo, m, depth+1), t.build(m, hi, depth+1)
	h := sha256.Sum256(append(left[:], right[:]...))
	t.memo[memoKey{uint16(depth), lo}] = h
	return h
}

// node is the hash of the node holding leaves[lo:hi] at depth.
func (t *Tree) node(lo, hi, depth int) [KeyLen]byte {
	if hi > lo && depth <= memoDepth {
		if h, ok := t.memo[memoKey{uint16(depth), lo}]; ok {
			return h
		}
	}
	return hash(t.leaves[lo:hi], depth)
}

func bit(key [KeyLen]byte, i int) byte {
	return (key[i/8] >> (7 - i%8)) & 1
}

// split returns where the leaves with bit i set start.
func split(leaves []Leaf, i int) int {
	n, _ := slices.BinarySearchFunc(leaves, byte(1), func(l Leaf, _ byte) int {
		if bit(l.Key, i) == 1 {
			return 1
		}
		return -1
	})
	return n
}

// hash is the value of the subtree at depth holding leaves (all of which
// share the first depth bits).
func hash(leaves []Leaf, depth int) [KeyLen]byte {
	switch {
	case len(leaves) == 0:
		return [KeyLen]byte{}
	case depth == Depth:
		return leaves[0].Value
	}
	m := split(leaves, depth)
	left, right := hash(leaves[:m], depth+1), hash(leaves[m:], depth+1)
	return sha256.Sum256(append(left[:], right[:]...))
}

// Root is the tree hash.
func (t *Tree) Root() [KeyLen]byte { return t.root }

// Len is the number of leaves.
func (t *Tree) Len() int { return len(t.leaves) }

// Proof is the path to key: Neighbors[i] is the sibling of the node at depth
// i+1 on the way to key, nil when that subtree is empty. Found says whether a
// leaf is at key, and Value is its value.
type Proof struct {
	Neighbors [Depth]*[KeyLen]byte
	Found     bool
	Value     [KeyLen]byte
}

// Prove returns the path to key.
func (t *Tree) Prove(key [KeyLen]byte) Proof {
	var p Proof
	lo, hi := 0, len(t.leaves)
	for i := 0; i < Depth; i++ {
		m := lo + split(t.leaves[lo:hi], i)
		ownLo, ownHi, otherLo, otherHi := lo, m, m, hi
		if bit(key, i) == 1 {
			ownLo, ownHi, otherLo, otherHi = m, hi, lo, m
		}
		if otherHi > otherLo {
			h := t.node(otherLo, otherHi, i+1)
			p.Neighbors[i] = &h
		}
		lo, hi = ownLo, ownHi
	}
	if hi-lo == 1 && t.leaves[lo].Key == key {
		p.Found, p.Value = true, t.leaves[lo].Value
	}
	return p
}

// VerifyNeighbors is the client's check (verifyNeighbors in verifyProofs.ts),
// in Go: hash from the leaf up, an empty neighbour as zeros; with
// incomplete, start only at the first neighbour that is not empty (an
// absence proof). It is what a monitor or a test checks a proof with.
func VerifyNeighbors(neighbors [Depth]*[KeyLen]byte, root, key, leaf [KeyLen]byte, incomplete bool) bool {
	value := leaf
	started := false
	for i := Depth - 1; i >= 0; i-- {
		if incomplete && !started && neighbors[i] == nil {
			continue
		}
		started = true
		var n [KeyLen]byte
		if neighbors[i] != nil {
			n = *neighbors[i]
		}
		if bit(key, i) == 1 {
			value = sha256.Sum256(append(n[:], value[:]...))
		} else {
			value = sha256.Sum256(append(value[:], n[:]...))
		}
	}
	return value == root
}

// Leaves returns a copy of the tree's leaves.
func (t *Tree) Leaves() []Leaf { return slices.Clone(t.leaves) }
