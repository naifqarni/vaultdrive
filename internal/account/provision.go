// Package account creates user accounts.
//
// Account material is generated the same way a client would generate it at
// sign-up: an SRP verifier for login, a user key locked with a password-derived
// key passphrase, and an address key locked with a random token that is itself
// encrypted to the user key. Only the verifier and the locked keys are stored.
// The password is used in memory during provisioning and then discarded.
package account

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-srp"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Params describes a new account.
type Params struct {
	Name     string // login name
	Email    string // primary address
	Password []byte
	MaxSpace int64 // storage quota in bytes
}

// KeyPassphrase derives the passphrase that locks the user key from the login
// password and the key salt, the way clients do it (bcrypt, last 31 bytes).
func KeyPassphrase(password, salt []byte) ([]byte, error) {
	h, err := srp.MailboxPassword(password, salt)
	if err != nil {
		return nil, err
	}
	return h[len(h)-31:], nil
}

// Create provisions a user with one address and returns the new user ID.
func Create(st *store.Store, p Params) (string, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Email = strings.TrimSpace(p.Email)
	if p.Name == "" || !strings.Contains(p.Email, "@") {
		return "", fmt.Errorf("a login name and an email address are required")
	}
	if len(p.Password) < 8 {
		return "", fmt.Errorf("password must be at least 8 characters")
	}

	// Login: SRP salt and verifier.
	srpSalt := make([]byte, 10)
	if _, err := rand.Read(srpSalt); err != nil {
		return "", err
	}
	auth, err := srp.NewAuthForVerifier(p.Password, srpmod.Signed, srpSalt)
	if err != nil {
		return "", fmt.Errorf("srp: %w", err)
	}
	verifier, err := auth.GenerateVerifier(2048)
	if err != nil {
		return "", fmt.Errorf("srp verifier: %w", err)
	}

	// User key, locked with the password-derived key passphrase.
	keySalt := make([]byte, 16)
	if _, err := rand.Read(keySalt); err != nil {
		return "", err
	}
	keyPass, err := KeyPassphrase(p.Password, keySalt)
	if err != nil {
		return "", err
	}
	userKey, err := crypto.GenerateKey(p.Name, p.Email, "x25519", 0)
	if err != nil {
		return "", err
	}
	defer userKey.ClearPrivateParams()
	userKeyArmored, err := lockAndArmor(userKey, keyPass)
	if err != nil {
		return "", err
	}

	// Address key, locked with a random token encrypted to the user key.
	tokenRaw := make([]byte, 32)
	if _, err := rand.Read(tokenRaw); err != nil {
		return "", err
	}
	token := []byte(hex.EncodeToString(tokenRaw))
	addrKey, err := crypto.GenerateKey(p.Email, p.Email, "x25519", 0)
	if err != nil {
		return "", err
	}
	defer addrKey.ClearPrivateParams()
	addrKeyArmored, err := lockAndArmor(addrKey, token)
	if err != nil {
		return "", err
	}
	addrPub, err := addrKey.GetArmoredPublicKey()
	if err != nil {
		return "", err
	}
	userKR, err := crypto.NewKeyRing(userKey)
	if err != nil {
		return "", err
	}
	encToken, err := userKR.Encrypt(crypto.NewPlainMessage(token), nil)
	if err != nil {
		return "", err
	}
	encTokenArmored, err := encToken.GetArmored()
	if err != nil {
		return "", err
	}
	tokenSig, err := userKR.SignDetached(crypto.NewPlainMessage(token))
	if err != nil {
		return "", err
	}
	tokenSigArmored, err := tokenSig.GetArmored()
	if err != nil {
		return "", err
	}

	vrf, err := LoadVRFKey(st.Secret)
	if err != nil {
		return "", err
	}
	userID, addrID := store.NewID(), store.NewID()
	err = st.Tx(func(tx *sql.Tx) error {
		if taken, err := AddressTaken(tx, vrf, p.Email); err != nil || taken {
			if err == nil {
				err = fmt.Errorf("%s is another spelling of an address in use", p.Email)
			}
			return err
		}
		if _, err := tx.Exec(`INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created) VALUES(?,?,?,?,?,?,?,?)`,
			userID, p.Name, p.Name, srpSalt, verifier, base64.StdEncoding.EncodeToString(keySalt), p.MaxSpace, store.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO user_keys(id,user_id,private_key,is_primary) VALUES(?,?,?,1)`,
			store.NewID(), userID, userKeyArmored); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)`, addrID, userID, p.Email); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO address_keys(id,address_id,private_key,public_key,token,signature,is_primary) VALUES(?,?,?,?,?,?,1)`,
			store.NewID(), addrID, addrKeyArmored, addrPub, encTokenArmored, tokenSigArmored)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("save account: %w", err)
	}
	return userID, nil
}

func lockAndArmor(k *crypto.Key, pass []byte) (string, error) {
	locked, err := k.Lock(pass)
	if err != nil {
		return "", err
	}
	return locked.Armor()
}
