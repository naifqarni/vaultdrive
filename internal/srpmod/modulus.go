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
	Signed = arm
}
