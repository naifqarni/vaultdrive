package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Post-quantum keys (docs/crypto.md, section 10).
//
// Proton's clients make post-quantum keys after an opt-in: v6 OpenPGP keys
// with an ML-DSA-65 + Ed25519 primary key and an ML-KEM-768 + X25519
// encryption subkey. The Account app offers the opt-in under Encryption and
// keys when the CryptoPostQuantumOptIn toggle is on and no session of the
// user is on a client that cannot read v6 keys (PgpV6Capable false in
// GET /auth/v4/sessions). Opting in runs, in order:
//
//  1. PUT /core/v4/settings/flags {SupportPgpV6Keys: 1}
//  2. POST /core/v4/keys/user: a new v6 user key, which becomes the primary
//     user key. The v4 user key stays, so everything encrypted to it still
//     opens.
//  3. PUT /core/v4/keys/tokens: the address key tokens, re-encrypted to the
//     new user key.
//  4. POST /core/v4/keys/address for each address: a v6 address key next to
//     the v4 one. Each version keeps its own primary key.
//
// The server refuses v6 keys from accounts that did not opt in, so that a
// client which cannot read them never finds one on its own account.
//
// On this server post-quantum keys are the default: the web apps run the same
// steps in the background after every sign-in until the account has its keys
// (web/scripts/pqc-default.mjs). The app has the key password then but not
// the login password, so for pqUpgradeWindow after a sign-in the server takes
// the account's first v6 user key, the token re-encryption and each address's
// first v6 key without the password. Further keys still need it.

func (s *Server) postQuantumRoutes() {
	s.cryptoProfileRoutes()
	s.handle("POST /core/v4/keys/user", true, s.createUserKey)
	s.handle("PUT /core/v4/keys/tokens", true, s.replaceAddressKeyTokens)
	// The Encryption and keys page, where the opt-in is, lists e2ee mail
	// forwardings, which pause post-quantum keys. Mail is not served, so
	// there are none.
	s.handle("GET /mail/v4/forwardings/outgoing", true, func(c *ctx) (J, error) {
		return J{"OutgoingAddressForwardings": []any{}, "Total": 0}, nil
	})
	s.handle("GET /mail/v4/forwardings/incoming", true, func(c *ctx) (J, error) {
		return J{"IncomingAddressForwardings": []any{}, "Total": 0}, nil
	})
}

// pqUpgradeWindow is how long after a sign-in the account's first
// post-quantum keys are taken without the password.
const pqUpgradeWindow = 15 * time.Minute

// openPQUpgrade starts the window after a sign-in.
func (s *Server) openPQUpgrade(userID string) error {
	_, err := s.st.DB.Exec(`UPDATE users SET pq_upgrade_until=? WHERE id=?`, time.Now().Add(pqUpgradeWindow).Unix(), userID)
	return err
}

// pqUpgradeOpen reports whether the user signed in within pqUpgradeWindow.
func pqUpgradeOpen(q querier, userID string) (bool, error) {
	var until int64
	if err := q.QueryRow(`SELECT pq_upgrade_until FROM users WHERE id=?`, userID).Scan(&until); err != nil {
		return false, err
	}
	return until >= time.Now().Unix(), nil
}

// firstV6Key reports whether the account has no v6 user key yet (addressID
// "") or the address has no v6 key yet.
func firstV6Key(q querier, userID, addressID string) (bool, error) {
	var n int
	var err error
	if addressID == "" {
		err = q.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=? AND key_version=6`, userID).Scan(&n)
	} else {
		err = q.QueryRow(`SELECT COUNT(*) FROM address_keys WHERE address_id=? AND key_version=6`, addressID).Scan(&n)
	}
	return n == 0, err
}

// firstKeyOfProfile reports whether a key of post-quantum profile would be
// the first of its kind: the user's first user key of that profile
// (addressID "") or the address's first key of it. Switching the profile
// (crypto_profile.go) makes the next sign-in add one key of the new profile,
// and the sign-in window lets in that upgrade and nothing more.
func firstKeyOfProfile(q querier, userID, addressID, profile string) (bool, error) {
	var rows *sql.Rows
	var err error
	if addressID == "" {
		rows, err = q.Query(`SELECT private_key FROM user_keys WHERE user_id=? AND key_version=6`, userID)
	} else {
		rows, err = q.Query(`SELECT private_key FROM address_keys WHERE address_id=? AND key_version=6`, addressID)
	}
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return false, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	rows.Close()
	for _, k := range keys {
		if info, err := cryptocompat.InspectKey(k); err == nil && keyProfile(info) == profile {
			return false, nil
		}
	}
	return true, nil
}

// passwordOrPQUpgrade is requirePassword, except that during the sign-in
// window the account's first key of its current post-quantum profile
// (firstKeyOfProfile) passes without it.
func (s *Server) passwordOrPQUpgrade(c *ctx, p srpProof, armoredKey, addressID string) error {
	_, perr := s.requirePassword(c, p)
	if perr == nil || p.SRPSession != "" {
		return perr
	}
	info, err := cryptocompat.InspectKey(armoredKey)
	if err != nil || info.Version != 6 {
		return perr
	}
	profile := keyProfile(info)
	tenant, err := userOrgID(s.st.DB, c.userID)
	if err != nil {
		return perr
	}
	want, _, err := s.effectiveCryptoProfile(s.st.DB, tenant)
	if err != nil || profile != want {
		return perr
	}
	open, err := pqUpgradeOpen(s.st.DB, c.userID)
	if err != nil || !open {
		return perr
	}
	if first, err := firstKeyOfProfile(s.st.DB, c.userID, addressID, profile); err != nil || !first {
		return perr
	}
	return nil
}

// addressKeyOrder lists an address's keys primary first and, of the two
// primary keys an opted-in address has, the v6 one first. The web client's
// Drive code signs and encrypts with the first key (getPrimaryKey), and the
// server names the same key as a new share's AddressKeyID.
const addressKeyOrder = "k.is_primary DESC, k.key_version DESC"

// keyVersion is the OpenPGP version of a key: 4, or 6 for post-quantum keys.
func keyVersion(k *crypto.Key) int {
	return k.GetEntity().PrimaryKey.Version
}

func errV6NotEnabled() error {
	return errf(http.StatusUnprocessableEntity, codeNotAllowed,
		"Post-quantum keys are not enabled for this account: turn them on in Encryption and keys first")
}

// v6KeysEnabled reports whether the user opted in to post-quantum keys
// (UserSettings.Flags.SupportPgpV6Keys).
func v6KeysEnabled(q querier, userID string) (bool, error) {
	var raw string
	err := q.QueryRow(`SELECT data FROM user_settings WHERE user_id=?`, userID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var saved struct{ Flags map[string]any }
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return false, err
	}
	v, _ := saved.Flags["SupportPgpV6Keys"].(float64)
	return v == 1, nil
}

func (s *Server) requireV6Keys(q querier, userID string) error {
	ok, err := v6KeysEnabled(q, userID)
	if err != nil {
		return err
	}
	if !ok {
		return errV6NotEnabled()
	}
	return nil
}

// pgpV6Capable says whether the app behind a session reads v6 keys, for
// Sessions[].PgpV6Capable. Proton's web apps at the commit this server
// builds do (the opt-in itself lives there). Other apps are reported as not
// capable until a version is known to be: a single such session keeps the
// opt-in hidden, so that turning post-quantum keys on cannot lock an older
// mobile or desktop app out of the account. A session with no app version
// (an API client) is reported as unknown (nil), as Proton does.
func pgpV6Capable(appVersion string) any {
	if appVersion == "" {
		return nil
	}
	app, _, _ := strings.Cut(strings.ToLower(appVersion), "@")
	return strings.HasPrefix(app, "web-")
}

// checkV6Opt validates a change of Flags.SupportPgpV6Keys: 0 or 1, and not
// back to 0 once the account holds v6 keys, which only clients that read them
// can use. Apps that cannot read v6 keys (PgpV6Capable false) do not hold it
// back: post-quantum keys are this server's default.
func (s *Server) checkV6Opt(c *ctx, value any) error {
	v, ok := value.(float64)
	if !ok || (v != 0 && v != 1) {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "SupportPgpV6Keys must be 0 or 1")
	}
	if v == 1 {
		return nil
	}
	var n int
	if err := s.st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM user_keys WHERE user_id=? AND key_version=6) +
		(SELECT COUNT(*) FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=? AND k.key_version=6)`,
		c.userID, c.userID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "The account already has post-quantum keys")
	}
	return nil
}

// createUserKey adds a user key, as the post-quantum opt-in does. It needs
// the password: a new primary user key is what the account's address key
// tokens get encrypted to next.
func (s *Server) createUserKey(c *ctx) (J, error) {
	var body struct {
		Primary              int
		PrivateKey           string
		PersistPasswordScope bool
		srpProof
	}
	if err := c.body(&body); err != nil {
		return nil, err
	}
	k, err := parseLockedKey(body.PrivateKey)
	if err != nil {
		return nil, err
	}
	version := keyVersion(k)
	if err := s.passwordOrPQUpgrade(c, body.srpProof, body.PrivateKey, ""); err != nil {
		return nil, err
	}
	id := store.NewID()
	primary := body.Primary
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if version == 6 {
			if err := s.requireV6Keys(tx, c.userID); err != nil {
				return err
			}
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM user_keys WHERE user_id=?`, c.userID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Set up the account keys first")
		}
		// A user has a single primary key, whatever its version.
		if primary == 1 {
			if _, err := tx.Exec(`UPDATE user_keys SET is_primary=0 WHERE user_id=?`, c.userID); err != nil {
				return err
			}
		} else {
			primary = 0
		}
		_, err := tx.Exec(`INSERT INTO user_keys(id,user_id,private_key,is_primary,key_version) VALUES(?,?,?,?,?)`,
			id, c.userID, body.PrivateKey, primary, version)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"Key": J{"ID": id, "Version": 3, "Primary": primary, "Active": 1, "PrivateKey": body.PrivateKey,
		"RecoverySecret": nil, "RecoverySecretSignature": nil}}, nil
}

// replaceAddressKeyTokens stores address key tokens re-encrypted to a new
// user key. Each entry carries a new key packet for the token's data packet,
// which does not change, and a new signature over the token. A bad key
// packet would leave the address key unreadable, so this needs the password
// as well, or the sign-in window once the account has its v6 user key.
func (s *Server) replaceAddressKeyTokens(c *ctx) (J, error) {
	var body struct {
		AddressKeyTokens []struct{ AddressKeyID, KeyPacket, Signature string }
		srpProof
	}
	if err := c.body(&body); err != nil {
		return nil, err
	}
	if _, err := s.requirePassword(c, body.srpProof); err != nil {
		// The upgrade re-encrypts the tokens to the v6 user key it just made.
		open, oerr := pqUpgradeOpen(s.st.DB, c.userID)
		noV6, ferr := firstV6Key(s.st.DB, c.userID, "")
		if oerr != nil || ferr != nil || !open || noV6 || body.SRPSession != "" {
			return nil, err
		}
	}
	for _, t := range body.AddressKeyTokens {
		if _, err := cryptocompat.ValidateKeyPacket(t.KeyPacket); err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key packet")
		}
		if err := cryptocompat.ValidateArmoredSignature(t.Signature); err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid signature")
		}
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		for _, t := range body.AddressKeyTokens {
			if _, _, err := s.ownAddressKeyIn(tx, c.userID, t.AddressKeyID); err != nil {
				return err
			}
			var token string
			if err := tx.QueryRow(`SELECT token FROM address_keys WHERE id=?`, t.AddressKeyID).Scan(&token); err != nil {
				return err
			}
			data, err := tokenDataPacket(token)
			if err != nil {
				return err
			}
			kp, _ := base64.StdEncoding.DecodeString(t.KeyPacket)
			armored, err := crypto.NewPGPSplitMessage(kp, data).GetPGPMessage().GetArmored()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE address_keys SET token=?, signature=? WHERE id=?`, armored, t.Signature, t.AddressKeyID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}
