// vaultdrive: the ECDH half of ML-KEM-1024+ECDH-NIST-P-521 (draft-ietf-openpgp-nist-bp-comp,
// algorithm 38), on crypto/ecdh.

package ecc

import (
	"crypto/ecdh"
	"fmt"
	"io"

	"github.com/ProtonMail/go-crypto/openpgp/errors"
)

// P521KEM is ECDH-KEM over NIST P-521 as the composite KEM uses it: SEC1 uncompressed points
// (133 octets), 66-octet big-endian secret scalars, and the X coordinate of the shared point
// (66 octets) as key share. crypto/ecdh performs the full public key validation of
// SP 800-56A 5.6.2.3.3 on every point it parses (not the identity, coordinates in the field,
// on the curve) and rejects scalars outside [1, n-1].
type P521KEM struct{}

func NewP521KEM() *P521KEM { return &P521KEM{} }

const p521FieldSize = 66

func (c *P521KEM) GetCurveName() string { return "P521" }

func (c *P521KEM) MarshalBytePoint(point []byte) []byte   { return point }
func (c *P521KEM) UnmarshalBytePoint(point []byte) []byte { return point }
func (c *P521KEM) MarshalByteSecret(d []byte) []byte      { return d }
func (c *P521KEM) UnmarshalByteSecret(d []byte) []byte    { return d }

func (c *P521KEM) GenerateECDH(rand io.Reader) (point, secret []byte, err error) {
	priv, err := ecdh.P521().GenerateKey(rand)
	if err != nil {
		return nil, nil, err
	}
	return priv.PublicKey().Bytes(), priv.Bytes(), nil
}

func (c *P521KEM) Encaps(rand io.Reader, point []byte) (ephemeral, sharedSecret []byte, err error) {
	pub, err := ecdh.P521().NewPublicKey(point)
	if err != nil {
		return nil, nil, errors.KeyInvalidError(fmt.Sprintf("ecc (P521): invalid point: %v", err))
	}
	eph, err := ecdh.P521().GenerateKey(rand)
	if err != nil {
		return nil, nil, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return nil, nil, err
	}
	return eph.PublicKey().Bytes(), shared, nil
}

func (c *P521KEM) Decaps(ephemeral, secret []byte) (sharedSecret []byte, err error) {
	pub, err := ecdh.P521().NewPublicKey(ephemeral)
	if err != nil {
		return nil, errors.KeyInvalidError(fmt.Sprintf("ecc (P521): invalid point: %v", err))
	}
	priv, err := ecdh.P521().NewPrivateKey(secret)
	if err != nil {
		return nil, errors.KeyInvalidError(fmt.Sprintf("ecc (P521): invalid secret: %v", err))
	}
	return priv.ECDH(pub)
}

func (c *P521KEM) ValidateECDH(point []byte, secret []byte) error {
	if len(point) != 2*p521FieldSize+1 || len(secret) != p521FieldSize {
		return errors.KeyInvalidError("ecc (P521): wrong key size")
	}
	priv, err := ecdh.P521().NewPrivateKey(secret)
	if err != nil {
		return errors.KeyInvalidError(fmt.Sprintf("ecc (P521): invalid secret: %v", err))
	}
	pub, err := ecdh.P521().NewPublicKey(point)
	if err != nil || !priv.PublicKey().Equal(pub) {
		return errors.KeyInvalidError("ecc (P521): public key does not match the secret key")
	}
	return nil
}

// ValidatePoint checks that point is an uncompressed SEC1 point on P-521.
func (c *P521KEM) ValidatePoint(point []byte) error {
	if _, err := ecdh.P521().NewPublicKey(point); err != nil {
		return errors.KeyInvalidError(fmt.Sprintf("ecc (P521): invalid point: %v", err))
	}
	return nil
}
