// Package mldsa_ecdsa implements the composite ML-DSA-87 + ECDSA-NIST-P-521 signature of
// draft-ietf-openpgp-nist-bp-comp (OpenPGP algorithm 42). vaultdrive addition to go-crypto.
//
// Both signatures are made over the OpenPGP data digest itself: ECDSA without a second hash
// (FIPS 186-5 6.4.1 without step 1), and pure, hedged ML-DSA with an empty context. A
// signature is valid only if both verify.
package mldsa_ecdsa

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	goerrors "errors"
	"io"
	"math/big"

	"github.com/ProtonMail/go-crypto/openpgp/errors"
	"github.com/cloudflare/circl/sign"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

const (
	MlDsaSeedLen = 32
	// FieldSize is the size of a P-521 scalar, and of R and S in a signature.
	FieldSize = 66
	// PointSize is the size of an uncompressed SEC1 P-521 point.
	PointSize = 2*FieldSize + 1
	// EcdsaSignatureSize is R || S.
	EcdsaSignatureSize = 2 * FieldSize
)

type PublicKey struct {
	AlgId       uint8
	Mldsa       sign.Scheme
	PublicPoint []byte // SEC1 uncompressed
	PublicMldsa sign.PublicKey
}

type PrivateKey struct {
	PublicKey
	SecretEc        []byte // 66-octet big-endian scalar
	SecretMldsa     sign.PrivateKey
	SecretMldsaSeed []byte
}

func ecdsaPublic(point []byte) (*ecdsa.PublicKey, error) {
	if len(point) != PointSize {
		return nil, errors.KeyInvalidError("mldsa_ecdsa: wrong ECDSA public key size")
	}
	// ParseUncompressedPublicKey rejects points that are not on the curve or are the identity.
	return ecdsa.ParseUncompressedPublicKey(elliptic.P521(), point)
}

func ecdsaPrivate(secret []byte) (*ecdsa.PrivateKey, error) {
	if len(secret) != FieldSize {
		return nil, errors.KeyInvalidError("mldsa_ecdsa: wrong ECDSA secret key size")
	}
	return ecdsa.ParseRawPrivateKey(elliptic.P521(), secret)
}

// ValidatePoint checks that point is an uncompressed SEC1 point on P-521.
func ValidatePoint(point []byte) error {
	_, err := ecdsaPublic(point)
	return err
}

// GenerateKey generates the two component keys independently.
func GenerateKey(rand io.Reader, algId uint8, d sign.Scheme) (priv *PrivateKey, err error) {
	ec, err := ecdsa.GenerateKey(elliptic.P521(), rand)
	if err != nil {
		return nil, err
	}
	priv = new(PrivateKey)
	priv.PublicKey.AlgId = algId
	priv.PublicKey.Mldsa = d
	if priv.SecretEc, err = ec.Bytes(); err != nil {
		return nil, err
	}
	if priv.PublicKey.PublicPoint, err = ec.PublicKey.Bytes(); err != nil {
		return nil, err
	}
	seed := make([]byte, d.SeedSize())
	if _, err = io.ReadFull(rand, seed); err != nil {
		return nil, err
	}
	if err := priv.DeriveMlDsaKeys(seed, true); err != nil {
		return nil, err
	}
	return priv, nil
}

// DeriveMlDsaKeys expands the ML-DSA seed (FIPS 204 KeyGen_internal).
func (priv *PrivateKey) DeriveMlDsaKeys(seed []byte, overridePublicKey bool) error {
	if len(seed) != MlDsaSeedLen {
		return goerrors.New("mldsa_ecdsa: ml-dsa secret seed has the wrong length")
	}
	priv.SecretMldsaSeed = seed
	publicKey, privateKey := priv.PublicKey.Mldsa.DeriveKey(seed)
	if overridePublicKey {
		priv.PublicKey.PublicMldsa = publicKey
	}
	priv.SecretMldsa = privateKey
	return nil
}

// Sign returns the ML-DSA signature and the ECDSA signature as R || S, both over digest.
func Sign(rand io.Reader, priv *PrivateKey, digest []byte) (mldsaSig, ecSig []byte, err error) {
	ec, err := ecdsaPrivate(priv.SecretEc)
	if err != nil {
		return nil, nil, err
	}
	r, s, err := ecdsa.Sign(rand, ec, digest)
	if err != nil {
		return nil, nil, err
	}
	ecSig = make([]byte, EcdsaSignatureSize)
	r.FillBytes(ecSig[:FieldSize])
	s.FillBytes(ecSig[FieldSize:])

	key, ok := priv.SecretMldsa.(*mldsa87.PrivateKey)
	if !ok {
		return nil, nil, goerrors.New("mldsa_ecdsa: unsupported ML-DSA private key type")
	}
	mldsaSig = make([]byte, mldsa87.SignatureSize)
	// Hedged (randomized) signing with an empty context, as the draft requires.
	if err = mldsa87.SignTo(key, digest, nil, true, mldsaSig); err != nil {
		return nil, nil, err
	}
	return mldsaSig, ecSig, nil
}

// Verify checks both component signatures over digest.
func Verify(pub *PublicKey, digest, mldsaSig, ecSig []byte) bool {
	if len(ecSig) != EcdsaSignatureSize || len(mldsaSig) != mldsa87.SignatureSize {
		return false
	}
	ec, err := ecdsaPublic(pub.PublicPoint)
	if err != nil {
		return false
	}
	r := new(big.Int).SetBytes(ecSig[:FieldSize])
	s := new(big.Int).SetBytes(ecSig[FieldSize:])
	return ecdsa.Verify(ec, digest, r, s) && pub.Mldsa.Verify(pub.PublicMldsa, digest, mldsaSig, nil)
}

// Validate checks that the public key belongs to the private key.
func Validate(priv *PrivateKey) error {
	ec, err := ecdsaPrivate(priv.SecretEc)
	if err != nil {
		return err
	}
	point, err := ec.PublicKey.Bytes()
	if err != nil {
		return err
	}
	if string(point) != string(priv.PublicKey.PublicPoint) {
		return errors.KeyInvalidError("mldsa_ecdsa: invalid ECDSA public key")
	}
	if !priv.PublicMldsa.Equal(priv.SecretMldsa.Public()) {
		return errors.KeyInvalidError("mldsa_ecdsa: invalid ML-DSA public key")
	}
	return nil
}

// Scheme is the ML-DSA parameter set of the composite (ML-DSA-87).
func Scheme() sign.Scheme { return mldsa87.Scheme() }
