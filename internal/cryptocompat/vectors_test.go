package cryptocompat

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
)

// The types below mirror testdata/vectors.json, which is written by
// tools/cryptovectors/generate.mts using Proton's own client code.

type vectorSet struct {
	SRP struct {
		ModulusKey            string `json:"modulusKey"`
		ModulusKeyFingerprint string `json:"modulusKeyFingerprint"`
		SignedModuli          []struct {
			ID     string `json:"id"`
			Signed string `json:"signed"`
		} `json:"signedModuli"`
		Handshakes []struct {
			Version             int    `json:"version"`
			Username            string `json:"username"`
			Password            string `json:"password"`
			ModulusBase64       string `json:"modulusBase64"`
			Salt                string `json:"salt"`
			Verifier            string `json:"verifier"`
			ServerSecret        string `json:"serverSecret"`
			ServerEphemeral     string `json:"serverEphemeral"`
			ClientEphemeral     string `json:"clientEphemeral"`
			ClientProof         string `json:"clientProof"`
			ExpectedServerProof string `json:"expectedServerProof"`
			SharedSession       string `json:"sharedSession"`
			WrongPassword       struct {
				ClientEphemeral string `json:"clientEphemeral"`
				ClientProof     string `json:"clientProof"`
			} `json:"wrongPassword"`
		} `json:"handshakes"`
		KeyPasswords []struct {
			Password    string `json:"password"`
			Salt        string `json:"salt"`
			KeyPassword string `json:"keyPassword"`
		} `json:"keyPasswords"`
	} `json:"srp"`
	Accounts struct {
		Alice vectorAccount `json:"alice"`
		Bob   vectorAccount `json:"bob"`
	} `json:"accounts"`
	Drive   vectorDrive `json:"drive"`
	Sharing struct {
		ShareSessionKey vectorSessionKey `json:"shareSessionKey"`
		Invitation      struct {
			KeyPacket           string `json:"keyPacket"`
			KeyPacketSignature  string `json:"keyPacketSignature"`
			SessionKeySignature string `json:"sessionKeySignature"`
		} `json:"invitation"`
		ExternalInvitation struct {
			InviteeEmail  string `json:"inviteeEmail"`
			SignedPayload string `json:"signedPayload"`
			Signature     string `json:"signature"`
		} `json:"externalInvitation"`
		PublicLink struct {
			Password                 string `json:"password"`
			ArmoredPassword          string `json:"armoredPassword"`
			SharePassphraseKeyPacket string `json:"sharePassphraseKeyPacket"`
			SharePasswordSalt        string `json:"sharePasswordSalt"`
			SaltedPassphrase         string `json:"saltedPassphrase"`
			SRP                      struct {
				Version  int    `json:"version"`
				Salt     string `json:"salt"`
				Verifier string `json:"verifier"`
			} `json:"srp"`
		} `json:"publicLink"`
	} `json:"sharing"`
	PostQuantum struct {
		Account           vectorAccount `json:"account"`
		UserKeyAlgorithms struct {
			PrimaryAlgorithm string   `json:"primaryAlgorithm"`
			SubkeyAlgorithms []string `json:"subkeyAlgorithms"`
		} `json:"userKeyAlgorithms"`
		Message struct {
			Plaintext      string `json:"plaintext"`
			ArmoredMessage string `json:"armoredMessage"`
		} `json:"message"`
		Signature struct {
			Data             string `json:"data"`
			ArmoredSignature string `json:"armoredSignature"`
		} `json:"signature"`
		Drive vectorDrive `json:"drive"`
	} `json:"postQuantum"`
}

type vectorAccount struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	KeySalt     string `json:"keySalt"`
	KeyPassword string `json:"keyPassword"`
	UserKey     struct {
		ArmoredPrivateKey string `json:"armoredPrivateKey"`
		ArmoredPublicKey  string `json:"armoredPublicKey"`
		Fingerprint       string `json:"fingerprint"`
		Version           int    `json:"version"`
	} `json:"userKey"`
	AddressKey struct {
		ArmoredPrivateKey     string `json:"armoredPrivateKey"`
		ArmoredPublicKey      string `json:"armoredPublicKey"`
		ArmoredToken          string `json:"armoredToken"`
		ArmoredTokenSignature string `json:"armoredTokenSignature"`
		Token                 string `json:"token"`
		Fingerprint           string `json:"fingerprint"`
		Version               int    `json:"version"`
	} `json:"addressKey"`
}

type vectorSessionKey struct {
	Data          string  `json:"data"`
	Algorithm     string  `json:"algorithm"`
	AEADAlgorithm *string `json:"aeadAlgorithm"`
}

type vectorKey struct {
	ArmoredKey                 string           `json:"armoredKey"`
	ArmoredPassphrase          string           `json:"armoredPassphrase"`
	ArmoredPassphraseSignature string           `json:"armoredPassphraseSignature"`
	Passphrase                 string           `json:"passphrase"`
	PassphraseSessionKey       vectorSessionKey `json:"passphraseSessionKey"`
	ArmoredPublicKey           string           `json:"armoredPublicKey"`
}

type vectorFolder struct {
	vectorKey
	Name                      string `json:"name"`
	ArmoredName               string `json:"armoredName"`
	NameHash                  string `json:"nameHash"`
	ArmoredHashKey            string `json:"armoredHashKey"`
	HashKey                   string `json:"hashKey"`
	ExtendedAttributes        string `json:"extendedAttributes"`
	ArmoredExtendedAttributes string `json:"armoredExtendedAttributes"`
}

type vectorFile struct {
	vectorKey
	EnableAEAD                       bool             `json:"enableAead"`
	Name                             string           `json:"name"`
	ArmoredName                      string           `json:"armoredName"`
	NameHash                         string           `json:"nameHash"`
	ContentKeyPacket                 string           `json:"contentKeyPacket"`
	ArmoredContentKeyPacketSignature string           `json:"armoredContentKeyPacketSignature"`
	ContentSessionKey                vectorSessionKey `json:"contentSessionKey"`
	VerificationCode                 string           `json:"verificationCode"`
	Blocks                           []struct {
		Index               int    `json:"index"`
		Plaintext           string `json:"plaintext"`
		Encrypted           string `json:"encrypted"`
		SHA256              string `json:"sha256"`
		ArmoredEncSignature string `json:"armoredEncSignature"`
		VerificationToken   string `json:"verificationToken"`
	} `json:"blocks"`
	Thumbnails []struct {
		Type      int    `json:"type"`
		Plaintext string `json:"plaintext"`
		Encrypted string `json:"encrypted"`
		SHA256    string `json:"sha256"`
	} `json:"thumbnails"`
	Manifest                  string `json:"manifest"`
	ArmoredManifestSignature  string `json:"armoredManifestSignature"`
	ExtendedAttributes        string `json:"extendedAttributes"`
	ArmoredExtendedAttributes string `json:"armoredExtendedAttributes"`
	ContentSHA1               string `json:"contentSha1"`
}

type vectorDrive struct {
	Share  vectorKey    `json:"share"`
	Root   vectorFolder `json:"root"`
	Folder vectorFolder `json:"folder"`
	Rename struct {
		NewName     string `json:"newName"`
		ArmoredName string `json:"armoredName"`
		NameHash    string `json:"nameHash"`
	} `json:"rename"`
	Files []vectorFile `json:"files"`
}

func loadVectors(t *testing.T) *vectorSet {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var vectors vectorSet
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}
	return &vectors
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("base64: %v", err)
	}
	return data
}
