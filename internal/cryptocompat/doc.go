// Package cryptocompat holds the small set of cryptographic checks a Proton
// Drive compatible server has to perform, together with test vectors produced
// by Proton's own client code.
//
// The server never sees plaintext or private keys. What it can and must do is:
//
//   - run the server half of SRP (srp.go);
//   - compute and compare block hashes, manifests and upload verification
//     tokens (drive.go);
//   - check that the OpenPGP material clients upload has the shape other
//     clients expect, and verify signatures made with public keys (pgp.go).
//
// The full protocol description is in docs/crypto.md. The vectors in
// testdata/vectors.json are regenerated with tools/cryptovectors.
package cryptocompat
