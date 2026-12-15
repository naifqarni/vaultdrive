// Package kt is the server side of Proton's key transparency
// (docs/key-transparency.md): the verifiable random function that hides which
// addresses are in the tree, the sparse Merkle tree of signed key lists, and
// the chain of epochs.
package kt

import (
	"bytes"
	"crypto/sha512"
	"errors"

	"filippo.io/edwards25519"
)

// The VRF is ECVRF-EDWARDS25519-SHA512-TAI as draft-irtf-cfrg-vrf-10 has it,
// exactly as Proton's web client verifies it
// (packages/key-transparency/lib/verification/vrf.ts): the challenge hashes
// four points (H, Gamma, U, V), not the five of RFC 9381, and every hash
// input ends in a zero byte.

const (
	suite      = 0x03 // ECVRF-EDWARDS25519-SHA512-TAI
	challengeN = 16   // bytes of the challenge c
	// ProofSize is the size of a proof: Gamma, c and s.
	ProofSize = 32 + challengeN + 32
	// OutputSize is the size of the VRF output.
	OutputSize = sha512.Size
	// KeySize is the size of a VRF private key (an Ed25519 seed) and of its
	// public key.
	KeySize = 32
)

// VRFKey is a VRF private key.
type VRFKey struct {
	x      *edwards25519.Scalar
	prefix []byte // the second half of SHA-512(seed), for nonces
	public []byte
}

// NewVRFKey makes the key of a 32-byte seed.
func NewVRFKey(seed []byte) (*VRFKey, error) {
	if len(seed) != KeySize {
		return nil, errors.New("kt: a VRF seed is 32 bytes")
	}
	h := sha512.Sum512(seed)
	x, err := edwards25519.NewScalar().SetBytesWithClamping(h[:32])
	if err != nil {
		return nil, err
	}
	public := new(edwards25519.Point).ScalarBaseMult(x).Bytes()
	return &VRFKey{x: x, prefix: append([]byte(nil), h[32:]...), public: public}, nil
}

// Public is the public key the clients verify proofs with.
func (k *VRFKey) Public() []byte { return append([]byte(nil), k.public...) }

// Prove returns the proof for alpha and the VRF output it proves.
func (k *VRFKey) Prove(alpha []byte) (proof, output []byte, err error) {
	H, err := hashToCurve(k.public, alpha)
	if err != nil {
		return nil, nil, err
	}
	hBytes := H.Bytes()
	gamma := new(edwards25519.Point).ScalarMult(k.x, H)

	nonce := sha512.New()
	nonce.Write(k.prefix)
	nonce.Write(hBytes)
	kScalar, err := edwards25519.NewScalar().SetUniformBytes(nonce.Sum(nil))
	if err != nil {
		return nil, nil, err
	}
	kB := new(edwards25519.Point).ScalarBaseMult(kScalar)
	kH := new(edwards25519.Point).ScalarMult(kScalar, H)
	cBytes := challenge(H, gamma, kB, kH)
	c, err := scalarFrom16(cBytes)
	if err != nil {
		return nil, nil, err
	}
	s := edwards25519.NewScalar().MultiplyAdd(c, k.x, kScalar) // k + c*x

	proof = make([]byte, 0, ProofSize)
	proof = append(proof, gamma.Bytes()...)
	proof = append(proof, cBytes...)
	proof = append(proof, s.Bytes()...)
	return proof, proofToHash(gamma), nil
}

// Verify checks a proof for alpha against a public key and returns the VRF
// output. The server does not need it; it is here to test Prove the way the
// clients check it.
func Verify(public, alpha, proof []byte) ([]byte, error) {
	if len(proof) != ProofSize {
		return nil, errors.New("kt: wrong proof size")
	}
	Y, err := decodePoint(public)
	if err != nil {
		return nil, err
	}
	H, err := hashToCurve(public, alpha)
	if err != nil {
		return nil, err
	}
	gamma, err := decodePoint(proof[:32])
	if err != nil {
		return nil, err
	}
	c, err := scalarFrom16(proof[32 : 32+challengeN])
	if err != nil {
		return nil, err
	}
	s, err := edwards25519.NewScalar().SetCanonicalBytes(proof[32+challengeN:])
	if err != nil {
		return nil, err
	}
	negC := edwards25519.NewScalar().Negate(c)
	U := new(edwards25519.Point).VarTimeDoubleScalarBaseMult(negC, Y, s) // s*B - c*Y
	sH := new(edwards25519.Point).ScalarMult(s, H)
	cGamma := new(edwards25519.Point).ScalarMult(c, gamma)
	V := new(edwards25519.Point).Subtract(sH, cGamma)
	if !bytes.Equal(challenge(H, gamma, U, V), proof[32:32+challengeN]) {
		return nil, errors.New("kt: VRF proof does not verify")
	}
	return proofToHash(gamma), nil
}

// hashToCurve is ECVRF_hash_to_curve_try_and_increment. Like the client, it
// skips a candidate that decodes to the base point.
func hashToCurve(public, alpha []byte) (*edwards25519.Point, error) {
	base := edwards25519.NewGeneratorPoint()
	for ctr := 0; ctr <= 0xff; ctr++ {
		h := sha512.New()
		h.Write([]byte{suite, 0x01})
		h.Write(public)
		h.Write(alpha)
		h.Write([]byte{byte(ctr), 0x00})
		P, err := decodePoint(h.Sum(nil)[:32])
		if err != nil || P.Equal(base) == 1 {
			continue
		}
		return new(edwards25519.Point).MultByCofactor(P), nil
	}
	return nil, errors.New("kt: hashing to the curve failed")
}

// challenge is ECVRF_hash_points over four points, truncated to 16 bytes.
func challenge(points ...*edwards25519.Point) []byte {
	h := sha512.New()
	h.Write([]byte{suite, 0x02})
	for _, p := range points {
		h.Write(p.Bytes())
	}
	h.Write([]byte{0x00})
	return h.Sum(nil)[:challengeN]
}

func proofToHash(gamma *edwards25519.Point) []byte {
	h := sha512.New()
	h.Write([]byte{suite, 0x03})
	h.Write(new(edwards25519.Point).MultByCofactor(gamma).Bytes())
	h.Write([]byte{0x00})
	return h.Sum(nil)
}

// scalarFrom16 reads a 16-byte little-endian challenge as a scalar.
func scalarFrom16(b []byte) (*edwards25519.Scalar, error) {
	var buf [32]byte
	copy(buf[:], b)
	return edwards25519.NewScalar().SetCanonicalBytes(buf[:])
}

// fieldP is 2^255 - 19, little-endian.
var fieldP = [32]byte{0xed, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
	0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}

// decodePoint decodes a point strictly, as the client's library does: a
// y coordinate of p or more is refused (edwards25519 alone accepts it).
func decodePoint(b []byte) (*edwards25519.Point, error) {
	if len(b) != 32 {
		return nil, errors.New("kt: a point is 32 bytes")
	}
	var y [32]byte
	copy(y[:], b)
	y[31] &= 0x7f
	for i := 31; i >= 0; i-- {
		if y[i] < fieldP[i] {
			break
		}
		if y[i] > fieldP[i] || i == 0 {
			return nil, errors.New("kt: non-canonical point")
		}
	}
	return new(edwards25519.Point).SetBytes(b)
}
