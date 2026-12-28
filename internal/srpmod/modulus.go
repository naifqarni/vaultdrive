// Package srpmod provides the signed SRP modulus served to clients.
//
// Unmodified clients verify the modulus signature against a public key that
// is compiled into them, so a compatible server has to serve a modulus signed
// by that key. The modulus is a public value: the upstream API hands it to
// any caller. The two data files in this directory are taken from the
// MIT-licensed github.com/ProtonMail/go-proton-api test server (see NOTICE).
package srpmod

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

//go:embed modulus.asc
var asc []byte

//go:embed modulus.sig
var sig []byte

// ID is the identifier reported alongside the modulus.
const ID = "modulus-1"

// Signed is the clear-signed, armored modulus.
var Signed string

func init() {
	arm, err := crypto.NewClearTextMessage(asc, sig).GetArmored()
	if err != nil {
		panic(err)
	}
	// gopenpgp always writes "Hash: SHA512" into the armor header, but this
	// signature is made with SHA-256. OpenPGP.js (used by the web client)
	// rejects a header that names a different hash than the signature
	// ("Hash algorithm mismatch in armor header and signature"), and the
	// client then reports "Unable to verify server identity". The header is
	// not covered by the signature, so it can be corrected freely.
	name, err := SignatureHash(sig)
	if err != nil {
		panic(err)
	}
	Signed = strings.Replace(arm, "Hash: SHA512", "Hash: "+name, 1)
}

// SignatureHash returns the armor name of the hash algorithm of a binary
// version 4 OpenPGP signature packet.
func SignatureHash(packet []byte) (string, error) {
	// New-format packet header: tag byte, then a one-byte length (< 192).
	if len(packet) < 6 || packet[0] != 0xC2 || packet[1] >= 192 || packet[2] != 4 {
		return "", fmt.Errorf("srpmod: unexpected signature packet format")
	}
	names := map[byte]string{2: "SHA1", 8: "SHA256", 9: "SHA384", 10: "SHA512", 11: "SHA224"}
	name, ok := names[packet[5]]
	if !ok {
		return "", fmt.Errorf("srpmod: unknown hash algorithm %d", packet[5])
	}
	return name, nil
}

// Modulus is the modulus itself, little endian as go-srp takes it.
func Modulus() []byte {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(asc)))
	if err != nil {
		panic(err)
	}
	return b
}
