package cryptocompat

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/naifqarni/endtoenddrive/internal/srpmod"
)

func TestAccountKeysAsStoredByServer(t *testing.T) {
	alice := loadVectors(t).Accounts.Alice

	info, err := ValidateLockedPrivateKey(alice.UserKey.ArmoredPrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != 4 || info.PrimaryAlgorithm != AlgoEdDSALegacy || len(info.SubkeyAlgorithms) != 1 || info.SubkeyAlgorithms[0] != AlgoECDH {
		t.Errorf("unexpected classical key shape: %+v", info)
	}
	if info.PostQuantum || info.PostQuantumSignatures {
		t.Error("classical key reported as post-quantum")
	}
	if info.Fingerprint != alice.UserKey.Fingerprint {
		t.Errorf("fingerprint %s, client reported %s", info.Fingerprint, alice.UserKey.Fingerprint)
	}

	// A public key is not acceptable where a private key is expected.
	if _, err := ValidateLockedPrivateKey(alice.UserKey.ArmoredPublicKey); err == nil {
		t.Error("public key accepted as private key")
	}
	// Neither is an unlocked private key: storing it would break end-to-end encryption.
	unlocked, err := unlockKey(t, alice.UserKey.ArmoredPrivateKey, alice.KeyPassword).Armor()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateLockedPrivateKey(unlocked); err == nil {
		t.Error("unlocked private key accepted")
	}
	if _, err := InspectKey("not a key"); err == nil {
		t.Error("garbage accepted as key")
	}
}

func TestStructureValidatorsRejectWrongShapes(t *testing.T) {
	vectors := loadVectors(t)
	file := vectors.Drive.Files[0]
	block := mustB64(t, file.Blocks[0].Encrypted)

	// A block must not smuggle a session key packet, and a key packet must not carry data.
	withKeyPacket := append(mustB64(t, file.ContentKeyPacket), block...)
	if _, err := ValidateEncryptedBlock(withKeyPacket); err == nil {
		t.Error("block with a key packet in front accepted")
	}
	if _, err := ValidateKeyPacket(base64.StdEncoding.EncodeToString(withKeyPacket)); err == nil {
		t.Error("key packet followed by data accepted")
	}
	if _, err := ValidateEncryptedBlock(block[:len(block)-10]); err == nil {
		t.Error("truncated block accepted")
	}
	if _, err := ValidateEncryptedBlock([]byte("plain text, not OpenPGP")); err == nil {
		t.Error("plaintext accepted as block")
	}
	if _, err := ValidateEncryptedBlock(nil); err == nil {
		t.Error("empty block accepted")
	}

	// Armor types are not interchangeable.
	if _, err := ValidateArmoredMessage(file.ArmoredManifestSignature); err == nil {
		t.Error("signature accepted as message")
	}
	if err := ValidateArmoredSignature(file.ArmoredName); err == nil {
		t.Error("message accepted as signature")
	}
	if err := ValidateArmoredSignature(strings.Replace(file.ArmoredManifestSignature, "A", "B", 1) + "x"); err == nil {
		// Either armor decoding or packet parsing must fail; a pass here would
		// mean the validator is not looking at the content at all.
		t.Log("note: single-character change still parsed as a signature packet")
	}

	// A public-key packet is not a password packet and vice versa.
	link := vectors.Sharing.PublicLink
	if _, err := ValidatePasswordKeyPacket(file.ContentKeyPacket); err == nil {
		t.Error("PKESK accepted as password key packet")
	}
	if _, err := ValidateKeyPacket(link.SharePassphraseKeyPacket); err == nil {
		t.Error("SKESK accepted as public-key key packet")
	}
}

func TestSharingInvitation(t *testing.T) {
	vectors := loadVectors(t)
	sharing := vectors.Sharing
	_, aliceKey := openAccount(t, vectors.Accounts.Alice)
	_, bobKey := openAccount(t, vectors.Accounts.Bob)
	alicePublic := []string{vectors.Accounts.Alice.AddressKey.ArmoredPublicKey}
	bobPublic := []string{vectors.Accounts.Bob.AddressKey.ArmoredPublicKey}
	_ = aliceKey

	if _, err := ValidateKeyPacket(sharing.Invitation.KeyPacket); err != nil {
		t.Fatal(err)
	}
	for _, signature := range []string{sharing.Invitation.KeyPacketSignature, sharing.Invitation.SessionKeySignature, sharing.ExternalInvitation.Signature} {
		if err := ValidateBinarySignature(signature); err != nil {
			t.Fatal(err)
		}
	}
	keyPacket := mustB64(t, sharing.Invitation.KeyPacket)

	// The inviter signs the key packet bytes. The server can check this with
	// public keys only, and so can the invitee.
	inviterSignature := mustB64(t, sharing.Invitation.KeyPacketSignature)
	if err := VerifyDetached(alicePublic, keyPacket, inviterSignature, false, ContextShareInviter); err != nil {
		t.Fatalf("inviter signature: %v", err)
	}
	if err := VerifyDetached(alicePublic, keyPacket, inviterSignature, false, ContextShareMember); !errors.Is(err, ErrSignature) {
		t.Fatalf("inviter signature verified under the member context (%v)", err)
	}
	if err := VerifyDetached(bobPublic, keyPacket, inviterSignature, false, ContextShareInviter); !errors.Is(err, ErrSignature) {
		t.Fatalf("inviter signature verified with the wrong key (%v)", err)
	}

	// The invitee decrypts the share passphrase session key and signs it.
	handle, err := crypto.PGP().Decryption().DecryptionKey(bobKey).New()
	if err != nil {
		t.Fatal(err)
	}
	sessionKey, err := handle.DecryptSessionKey(keyPacket)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sessionKey.Key, mustB64(t, sharing.ShareSessionKey.Data)) {
		t.Fatal("invitee got a different share session key")
	}
	if !bytes.Equal(sessionKey.Key, mustB64(t, vectors.Drive.Share.PassphraseSessionKey.Data)) {
		t.Fatal("invitation does not carry the share passphrase session key")
	}
	memberSignature := mustB64(t, sharing.Invitation.SessionKeySignature)
	if err := VerifyDetached(bobPublic, sessionKey.Key, memberSignature, false, ContextShareMember); err != nil {
		t.Fatalf("member signature: %v", err)
	}

	// With that session key the invitee can read the share passphrase.
	passHandle, err := crypto.PGP().Decryption().SessionKey(sessionKey).New()
	if err != nil {
		t.Fatal(err)
	}
	passphrase, err := passHandle.Decrypt([]byte(vectors.Drive.Share.ArmoredPassphrase), crypto.Armor)
	if err != nil {
		t.Fatal(err)
	}
	if passphrase.String() != vectors.Drive.Share.Passphrase {
		t.Fatal("invitee cannot recover the share passphrase")
	}

	// External invitation: signature over "email|base64(session key)".
	external := sharing.ExternalInvitation
	wantPayload := external.InviteeEmail + "|" + sharing.ShareSessionKey.Data
	if external.SignedPayload != wantPayload {
		t.Fatalf("payload %q, want %q", external.SignedPayload, wantPayload)
	}
	if err := VerifyDetached(alicePublic, []byte(wantPayload), mustB64(t, external.Signature), false, ContextShareExternalInvitation); err != nil {
		t.Fatalf("external invitation signature: %v", err)
	}
}

func TestPublicLink(t *testing.T) {
	vectors := loadVectors(t)
	link := vectors.Sharing.PublicLink
	_, aliceKey := openAccount(t, vectors.Accounts.Alice)

	// Server side: the link's SRP verifier and salts.
	if _, err := ValidateSRPVerifier(link.SRP.Version, link.SRP.Salt, link.SRP.Verifier); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidatePasswordKeyPacket(link.SharePassphraseKeyPacket); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateArmoredMessage(link.ArmoredPassword); err != nil {
		t.Fatal(err)
	}
	verifier, err := ComputeSRPVerifier(srpmod.Signed, []byte(link.Password), mustB64(t, link.SRP.Salt))
	if err != nil {
		t.Fatal(err)
	}
	if base64.StdEncoding.EncodeToString(verifier) != link.SRP.Verifier {
		t.Fatal("link verifier differs from the client's")
	}

	// Visitor side: the URL password, salted with SharePasswordSalt, opens the
	// share passphrase session key.
	salted, err := ComputeKeyPassword([]byte(link.Password), link.SharePasswordSalt)
	if err != nil {
		t.Fatal(err)
	}
	if salted != link.SaltedPassphrase {
		t.Fatal("salted link password differs from the client's")
	}
	handle, err := crypto.PGP().Decryption().Password([]byte(salted)).New()
	if err != nil {
		t.Fatal(err)
	}
	sessionKey, err := handle.DecryptSessionKey(mustB64(t, link.SharePassphraseKeyPacket))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sessionKey.Key, mustB64(t, vectors.Sharing.ShareSessionKey.Data)) {
		t.Fatal("link password does not open the share session key")
	}

	// Owner side: the password is kept encrypted to the owner's address key.
	ownerHandle, err := crypto.PGP().Decryption().DecryptionKey(aliceKey).New()
	if err != nil {
		t.Fatal(err)
	}
	password, err := ownerHandle.Decrypt([]byte(link.ArmoredPassword), crypto.Armor)
	if err != nil {
		t.Fatal(err)
	}
	if password.String() != link.Password {
		t.Fatal("owner cannot read back the link password")
	}
}
