package server

import (
	"database/sql"
	"errors"
	"net/http"
)

// What the owner of an address can do with its keys from Settings >
// Encryption and keys (@proton/shared/lib/keys/addressKeyActions):
//
//   - PUT /core/v4/keys/{id}/primary makes a key the address's primary key,
//     the one new data is encrypted and signed with.
//   - PUT /core/v4/keys/{id}/flags marks a key obsolete (no longer used to
//     encrypt) or compromised (not trusted for signatures either), or clears
//     those marks.
//   - POST /core/v4/keys/address/{id}/delete deletes a key that is not the
//     primary one.
//
// Like the other key routes, each change comes with the address's new
// signed key list, checked and kept in the same transaction
// (signed_key_lists.go).

const (
	keyFlagNotCompromised = 1
	keyFlagNotObsolete    = 2
)

func (s *Server) addressKeyActionRoutes() []alt {
	s.handle("POST /core/v4/keys/address/{keyID}/delete", true, s.deleteAddressKey)
	return []alt{
		{second: "primary", param: "keyID", h: s.wrap("PUT /core/v4/keys/{keyID}/primary", true, s.setPrimaryAddressKey)},
		{second: "flags", param: "keyID", h: s.wrap("PUT /core/v4/keys/{keyID}/flags", true, s.setAddressKeyFlags)},
	}
}

// addressKeyState reads one of the user's address keys inside tx.
type addressKeyState struct {
	addressID string
	primary   bool
	active    bool
	flags     int
}

func (s *Server) ownAddressKeyState(tx *sql.Tx, userID, keyID string) (addressKeyState, error) {
	var k addressKeyState
	var primary int
	err := tx.QueryRow(`SELECT k.address_id, k.is_primary, ik.key_id IS NULL, k.flags FROM address_keys k
		JOIN addresses a ON a.id=k.address_id LEFT JOIN inactive_address_keys ik ON ik.key_id=k.id
		WHERE k.id=? AND a.user_id=?`, keyID, userID).Scan(&k.addressID, &primary, &k.active, &k.flags)
	if errors.Is(err, sql.ErrNoRows) {
		return k, errf(http.StatusUnprocessableEntity, codeNotExists, "Key not found")
	}
	k.primary = primary == 1
	return k, err
}

func (s *Server) setPrimaryAddressKey(c *ctx) (J, error) {
	var req struct {
		Primary       int
		SignedKeyList *signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Primary != 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Primary must be 1: choose the new primary key instead")
	}
	if err := req.SignedKeyList.check(); err != nil {
		return nil, err
	}
	keyID := c.r.PathValue("keyID")
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		k, err := s.ownAddressKeyState(tx, c.userID, keyID)
		if err != nil {
			return err
		}
		if k.primary {
			return nil
		}
		if !k.active {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
				"This key can't be decrypted, so it can't become the primary key. Reactivate it first.")
		}
		if k.flags&keyFlagNotCompromised == 0 || k.flags&keyFlagNotObsolete == 0 {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
				"An obsolete or compromised key can't become the primary key. Clear that mark first.")
		}
		// One primary key per OpenPGP version: making a v4 key primary
		// leaves the post-quantum primary key as it is, and the other way
		// round.
		if _, err = tx.Exec(`UPDATE address_keys SET is_primary=CASE WHEN id=? THEN 1 ELSE 0 END
			WHERE address_id=? AND key_version=(SELECT key_version FROM address_keys WHERE id=?)`, keyID, k.addressID, keyID); err != nil {
			return err
		}
		return s.requireSKL(tx, k.addressID, req.SignedKeyList)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) setAddressKeyFlags(c *ctx) (J, error) {
	var req struct {
		Flags         *int
		SignedKeyList *signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	// Bits 4 and 8 are Proton Mail's "don't use for email" marks, which
	// mean nothing here; they are accepted and not kept.
	if req.Flags == nil || *req.Flags < 0 || *req.Flags > 15 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid key flags")
	}
	flags := *req.Flags & (keyFlagNotCompromised | keyFlagNotObsolete)
	if flags == keyFlagNotObsolete {
		// A compromised key is obsolete too.
		flags = 0
	}
	if err := req.SignedKeyList.check(); err != nil {
		return nil, err
	}
	keyID := c.r.PathValue("keyID")
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		k, err := s.ownAddressKeyState(tx, c.userID, keyID)
		if err != nil {
			return err
		}
		if k.primary && flags != keyFlagNotCompromised|keyFlagNotObsolete {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
				"The primary key can't be marked obsolete or compromised. Make another key primary first.")
		}
		if _, err = tx.Exec(`UPDATE address_keys SET flags=? WHERE id=?`, flags, keyID); err != nil {
			return err
		}
		return s.requireSKL(tx, k.addressID, req.SignedKeyList)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

func (s *Server) deleteAddressKey(c *ctx) (J, error) {
	// The body carries a SignedKeyList, which may be null (an organization
	// member's client deletes its inactive keys that way). An inactive key
	// is not in the list, so its deletion needs none; any other does.
	var req struct{ SignedKeyList *signedKeyList }
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	keyID := c.r.PathValue("keyID")
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		k, err := s.ownAddressKeyState(tx, c.userID, keyID)
		if err != nil {
			return err
		}
		if k.primary {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
				"The primary key can't be deleted. Make another key primary first.")
		}
		// Shares and saved links name the key their passphrase is
		// encrypted to; without it they could not be opened again.
		var used int
		if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM shares WHERE address_key_id=?) +
			(SELECT COUNT(*) FROM bookmarks WHERE address_key_id=?)`, keyID, keyID).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements,
				"Your files or shared items are still locked with this key, so deleting it would make them unreadable. You can mark it obsolete instead.")
		}
		for _, q := range []string{
			`DELETE FROM inactive_address_keys WHERE key_id=?`,
			`DELETE FROM org_address_keys WHERE key_id=?`,
			`DELETE FROM address_keys WHERE id=?`,
		} {
			if _, err := tx.Exec(q, keyID); err != nil {
				return err
			}
		}
		l := req.SignedKeyList
		if !k.active && (l == nil || (l.Data == "" && l.Signature == "")) {
			return nil
		}
		return s.recordSKL(tx, k.addressID, l)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}
