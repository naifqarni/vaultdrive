package server

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
)

// Address key maintenance the web client runs after sign-in
// (@proton/account/addressKeys, @proton/shared/lib/keys):
//
//   - PUT /core/v4/keys/address/active marks the keys of an address the client
//     cannot decrypt as inactive, so others stop encrypting to them.
//   - PUT /core/v4/keys/address/{id} reactivates such a key once the client
//     can decrypt it again: the same key, re-encrypted under a new token.
//   - POST /core/v4/keys/migrate re-encrypts address keys under tokens signed
//     by the user key.
//   - PUT /core/v4/keys/{id}/activate is the legacy form of reactivation, for
//     address keys encrypted directly with the key password. Every address key
//     on this server is token-based, so it is refused with a pointer to the
//     token-based route.
//
// Each of them carries the address's new signed key list, which is checked
// and kept with the change (signed_key_lists.go).
func (s *Server) addressKeyMaintenanceRoutes() {
	s.handle("PUT /core/v4/keys/address/active", true, s.updateActiveAddressKeys)
	s.handle("POST /core/v4/keys/migrate", true, s.migrateAddressKeys)
	s.handle("PUT /core/v4/settings/password/upgrade", true, s.upgradePassword)
	legacyActivate := func(c *ctx) (J, error) {
		if _, _, err := s.ownAddressKey(c.userID, c.r.PathValue("keyID")); err != nil {
			return nil, err
		}
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
			"Address keys on this server are token-based: reactivate with PUT /core/v4/keys/address/{id}")
	}
	// These collide in Go's router ("/core/v4/keys/user/activate"
	// matches two of them), so one pattern serves them.
	s.dispatch("PUT /core/v4/keys/{a}/{b}", append([]alt{
		{first: "user", param: "userKeyId", h: s.wrap("PUT /core/v4/keys/user/{userKeyId}", true, s.reactivateUserKey)},
		{first: "address", param: "keyID", h: s.wrap("PUT /core/v4/keys/address/{keyID}", true, s.reactivateAddressKey)},
		{second: "activate", param: "keyID", h: s.wrap("PUT /core/v4/keys/{keyID}/activate", true, legacyActivate)},
	}, s.addressKeyActionRoutes()...))
}

// ownAddressKey returns the address and public key of one of the user's
// address keys.
func (s *Server) ownAddressKey(userID, keyID string) (addressID, publicKey string, err error) {
	return s.ownAddressKeyIn(s.st.DB, userID, keyID)
}

// ownAddressKeyIn is ownAddressKey reading through q (a transaction).
func (s *Server) ownAddressKeyIn(q querier, userID, keyID string) (addressID, publicKey string, err error) {
	err = q.QueryRow(`SELECT k.address_id, k.public_key FROM address_keys k JOIN addresses a ON a.id=k.address_id
		WHERE k.id=? AND a.user_id=?`, keyID, userID).Scan(&addressID, &publicKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errf(http.StatusUnprocessableEntity, codeNotExists, "Key not found")
	}
	return
}

// sameKey checks that a re-encrypted private key is the key the server
// already has: a client may change how a key is locked, never which key it is.
func sameKey(armoredPrivate, storedPublic string) error {
	k, err := parseLockedKey(armoredPrivate)
	if err != nil {
		return err
	}
	pub, err := crypto.NewKeyFromArmored(storedPublic)
	if err != nil {
		return err
	}
	if k.GetFingerprint() != pub.GetFingerprint() {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "The private key does not match the stored key")
	}
	return nil
}

func (s *Server) updateActiveAddressKeys(c *ctx) (J, error) {
	var req struct {
		AddressID string
		Keys      []struct {
			AddressKeyID string
			Active       int
		}
		SignedKeyList *signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := req.SignedKeyList.check(); err != nil {
		return nil, err
	}
	invalid := func(msg string) error { return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, msg) }
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT k.id, k.is_primary FROM address_keys k JOIN addresses a ON a.id=k.address_id
			WHERE a.id=? AND a.user_id=?`, req.AddressID, c.userID)
		if err != nil {
			return err
		}
		primary := map[string]bool{}
		for rows.Next() {
			var id string
			var p int
			if err := rows.Scan(&id, &p); err != nil {
				rows.Close()
				return err
			}
			primary[id] = p == 1
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(primary) == 0 {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Address not found")
		}
		// Every key of the address is listed exactly once, the primary key
		// stays active, and so at least one key is active.
		if len(req.Keys) != len(primary) {
			return invalid("Every key of the address must be listed once")
		}
		seen := map[string]bool{}
		for _, k := range req.Keys {
			isPrimary, ok := primary[k.AddressKeyID]
			if !ok || seen[k.AddressKeyID] || (k.Active != 0 && k.Active != 1) {
				return invalid("Every key of the address must be listed once")
			}
			seen[k.AddressKeyID] = true
			if isPrimary && k.Active == 0 {
				return invalid("The primary key must stay active")
			}
		}
		for _, k := range req.Keys {
			q := `DELETE FROM inactive_address_keys WHERE key_id=?`
			if k.Active == 0 {
				q = `INSERT INTO inactive_address_keys(key_id) VALUES(?) ON CONFLICT DO NOTHING`
			}
			if _, err := tx.Exec(q, k.AddressKeyID); err != nil {
				return err
			}
		}
		return s.requireSKL(tx, req.AddressID, req.SignedKeyList)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) reactivateAddressKey(c *ctx) (J, error) {
	var req struct {
		PrivateKey, Token, Signature string
		SignedKeyList                *signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	keyID := c.r.PathValue("keyID")
	addressID, pub, err := s.ownAddressKey(c.userID, keyID)
	if err != nil {
		return nil, err
	}
	if err := req.SignedKeyList.check(); err != nil {
		return nil, err
	}
	if req.Token == "" || req.Signature == "" {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Address keys need a token and a signature")
	}
	if err := sameKey(req.PrivateKey, pub); err != nil {
		return nil, err
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE address_keys SET private_key=?, token=?, signature=? WHERE id=?`,
			req.PrivateKey, req.Token, req.Signature, keyID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM inactive_address_keys WHERE key_id=?`, keyID); err != nil {
			return err
		}
		return s.requireSKL(tx, addressID, req.SignedKeyList)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) migrateAddressKeys(c *ctx) (J, error) {
	var req struct {
		AddressKeys []struct {
			ID, PrivateKey, Token, Signature string
		}
		SignedKeyLists map[string]*signedKeyList
		srpProof
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.AddressKeys) == 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "No keys to migrate")
	}
	seen := map[string]bool{}
	var addresses []string
	relock := false // a key that already has a token gets a new one
	for _, k := range req.AddressKeys {
		var token string
		if err := s.st.DB.QueryRow(`SELECT k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id
			WHERE k.id=? AND a.user_id=?`, k.ID, c.userID).Scan(&token); err == nil && token != "" {
			relock = true
		}
	}
	// The server cannot tell whether a new token opens the key: a token that
	// does not would lock the owner out of the address key, and out of all
	// that is shared with the address. Migration proper gives a token to a
	// key that has none (which no key on this server lacks); replacing one
	// needs the password, as PUT /core/v4/keys/tokens does.
	if relock {
		if _, err := s.requirePassword(c, req.srpProof); err != nil {
			return nil, err
		}
	}
	for _, k := range req.AddressKeys {
		if seen[k.ID] {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "A key is listed twice")
		}
		seen[k.ID] = true
		addressID, pub, err := s.ownAddressKey(c.userID, k.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(addresses, addressID) {
			addresses = append(addresses, addressID)
		}
		if k.Token == "" || k.Signature == "" {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Address keys need a token and a signature")
		}
		if _, err := cryptocompat.Dearmor(k.Token, cryptocompat.ArmorMessage); err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid token")
		}
		if err := cryptocompat.ValidateArmoredSignature(k.Signature); err != nil {
			return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid signature")
		}
		if err := sameKey(k.PrivateKey, pub); err != nil {
			return nil, err
		}
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		for _, k := range req.AddressKeys {
			if _, err := tx.Exec(`UPDATE address_keys SET private_key=?, token=?, signature=? WHERE id=?`,
				k.PrivateKey, k.Token, k.Signature, k.ID); err != nil {
				return err
			}
		}
		for _, addressID := range addresses {
			if err := s.migrationSKL(tx, addressID, req.SignedKeyLists[addressID]); err != nil {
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

// upgradePassword is what the sign-in page calls when the account's SRP
// verifier uses an auth version older than 4. Every verifier on this server
// is version 4, so there is nothing to replace: the call checks the password
// proof and the new verifier's format, and returns the server proof. It
// deliberately does not store the new verifier, which would let a password
// proof alone (without the second factor) set a different password.
func (s *Server) upgradePassword(c *ctx) (J, error) {
	var req struct {
		srpProof
		Auth *srpAuth
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if _, _, err := req.Auth.decode(); err != nil {
		return nil, err
	}
	proof, err := s.verifyReauth(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	return J{"ServerProof": proof}, nil
}

// keyFlags are the public key flags of an address key: bit 1 means
// signatures by it can be trusted, bit 2 that others may encrypt to it. An
// inactive key, one its owner can no longer decrypt, keeps only bit 1.
func keyFlags(active bool) int {
	if active {
		return 3
	}
	return 1
}
