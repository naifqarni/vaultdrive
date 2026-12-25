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
//
// The window belongs to the session that signed in (and the sessions forked
// from it, which is how Drive gets its session from the Account app), not to
// the account: another session of the same user, such as a stolen one, gains
// nothing from the user signing in somewhere. A session that still owes its
// second factor reaches none of these routes.
//
// Every v6 user or address key must be a key of the account's crypto profile
// (crypto_profile.go), with or without the password: a v6 key of another
// profile, or one with no post-quantum algorithm at all, is refused.

func (s *Server) postQuantumRoutes() {
	s.cryptoProfileRoutes()
	s.handle("POST /core/v4/keys/user", true, s.createUserKey)
	s.handle("PUT /core/v4/keys/tokens", true, s.replaceAddressKeyTokens)
	// GET /mail/v4/forwardings/{outgoing,incoming}, which the Encryption and
	// keys page also asks for, are in web_bootstrap.go.
}

// pqUpgradeWindow is how long after a sign-in the account's first
// post-quantum keys are taken without the password.
const pqUpgradeWindow = 15 * time.Minute

// openPQUpgrade starts the window for the session that just signed in.
func (s *Server) openPQUpgrade(uid string) error {
	_, err := s.st.DB.Exec(`UPDATE session_info SET pq_upgrade_until=? WHERE uid=?`, time.Now().Add(pqUpgradeWindow).Unix(), uid)
	return err
}

// inheritPQUpgrade gives a forked session what is left of its parent's
// window: the Account app signs in and hands Drive a fork, and Drive runs
// the upgrade. A fork of a session whose window has closed gets none.
func (s *Server) inheritPQUpgrade(parentUID, uid string) error {
	_, err := s.st.DB.Exec(`UPDATE session_info SET pq_upgrade_until=COALESCE((SELECT p.pq_upgrade_until FROM session_info p WHERE p.uid=?1), 0)
		WHERE uid=?2`, parentUID, uid)
	return err
}

// pqUpgradeOpen reports whether the session signed in (or was forked from a
// session that signed in) within pqUpgradeWindow.
func pqUpgradeOpen(q querier, uid string) (bool, error) {
	var until int64
	err := q.QueryRow(`SELECT pq_upgrade_until FROM session_info WHERE uid=?`, uid).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return until >= time.Now().Unix(), nil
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
		rows, err = q.Query(`SELECT private_key FROM user_keys WHERE user_id=? AND key_version=6 AND active=1`, userID)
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
	open, err := pqUpgradeOpen(s.st.DB, c.uid)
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

// requireProfileKey refuses a v6 user or address key that is not a key of
// the user's crypto profile: the organization's choice, else the server's.
// Keys of the other profile that the account already holds keep working; new
// ones are not taken, so that an organization on the CNSA profile cannot be
// given weaker keys (and no account a v6 key without post-quantum
// algorithms, which would be listed first, ahead of its v4 key).
func (s *Server) requireProfileKey(q querier, userID, armoredKey string) error {
	info, err := cryptocompat.InspectKey(armoredKey)
	if err != nil {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid private key")
	}
	if info.Version != 6 {
		return nil
	}
	tenant, err := userOrgID(q, userID)
	if err != nil {
		return err
	}
	want, _, err := s.effectiveCryptoProfile(q, tenant)
	if err != nil {
		return err
	}
	if keyProfile(info) != want {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"Post-quantum keys of this account must use the "+want+" profile")
	}
	return nil
}

// isProfileKey reports whether requireProfileKey accepts the key.
func (s *Server) isProfileKey(q querier, userID, armored string) bool {
	return s.requireProfileKey(q, userID, armored) == nil
}

// primaryUserKeyIDs returns the OpenPGP key IDs (primary key and subkeys) of
// the user's primary user key, when that key is a v6 key of the user's
// crypto profile, and nil otherwise.
func (s *Server) primaryUserKeyIDs(q querier, userID string) ([]uint64, error) {
	var armored string
	err := q.QueryRow(`SELECT private_key FROM user_keys WHERE user_id=? AND is_primary=1 ORDER BY id LIMIT 1`, userID).Scan(&armored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !s.isProfileKey(q, userID, armored) {
		return nil, nil
	}
	// A key that does not parse is no v6 key of the profile: no IDs.
	info, _ := cryptocompat.InspectKey(armored)
	if info.Version != 6 {
		return nil, nil
	}
	ids, _ := cryptocompat.KeyIDs(armored)
	return ids, nil
}

// recipients is cryptocompat.KeyPacketRecipients, with false for data that
// does not parse.
func recipients(data []byte) ([]uint64, bool) {
	ids, err := cryptocompat.KeyPacketRecipients(data)
	return ids, err == nil
}

// tokenUpgradeAllowed reports whether a token re-encryption may pass without
// the password in the sign-in window. It is the last step of the upgrade and
// nothing else: the primary user key is a v6 key of the profile, every new
// key packet is addressed to it, and no token named is encrypted to it yet.
// So each token passes once per new user key; after that, replacing it (and
// with it the only way to open the address key) needs the password again.
func (s *Server) tokenUpgradeAllowed(c *ctx, tokens []struct{ AddressKeyID, KeyPacket, Signature string }) (bool, error) {
	open, err := pqUpgradeOpen(s.st.DB, c.uid)
	if err != nil || !open {
		return false, err
	}
	primary, err := s.primaryUserKeyIDs(s.st.DB, c.userID)
	if err != nil || len(primary) == 0 {
		return false, err
	}
	toPrimary := func(ids []uint64) (all, some bool) {
		all = len(ids) > 0
		for _, id := range ids {
			found := false
			for _, p := range primary {
				found = found || (id != 0 && id == p)
			}
			all = all && found
			some = some || found
		}
		return
	}
	for _, t := range tokens {
		kp, _ := base64.StdEncoding.DecodeString(t.KeyPacket)
		ids, ok := recipients(kp)
		if !ok {
			return false, nil
		}
		if all, _ := toPrimary(ids); !all {
			return false, nil
		}
		var token string
		err = s.st.DB.QueryRow(`SELECT k.token FROM address_keys k JOIN addresses a ON a.id=k.address_id
			WHERE k.id=? AND a.user_id=?`, t.AddressKeyID, c.userID).Scan(&token)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		raw, _ := cryptocompat.Dearmor(token, cryptocompat.ArmorMessage)
		current, ok := recipients(raw)
		if !ok || len(raw) == 0 {
			return false, nil
		}
		if _, some := toPrimary(current); some {
			return false, nil
		}
	}
	return true, nil
}

// armoredKeyVersion is keyVersion of an armored key, for the routes that
// store a user key under an existing ID (a new password, a reset): the
// key_version column follows the key that is stored. A key that does not
// parse counts as v4; those routes refuse it before they get here.
func armoredKeyVersion(armored string) int {
	k, err := crypto.NewKeyFromArmored(armored)
	if err != nil {
		return 4
	}
	return keyVersion(k)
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
	// Checked again in the transaction; here first, so the password prompt
	// does not open for a key that would be refused.
	if err := refuseKeyOrgCannotOpen(c.db(), c.userID); err != nil {
		return nil, err
	}
	if err := s.passwordOrPQUpgrade(c, body.srpProof, body.PrivateKey, ""); err != nil {
		return nil, err
	}
	if err := s.requireProfileKey(s.st.DB, c.userID, body.PrivateKey); err != nil {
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
		if err := refuseKeyOrgCannotOpen(tx, c.userID); err != nil {
			return err
		}
		// A user has a single primary key, whatever its version.
		if primary == 1 {
			if _, err := tx.Exec(`UPDATE user_keys SET is_primary=0 WHERE user_id=?`, c.userID); err != nil {
				return err
			}
		} else {
			primary = 0
		}
		if _, err := tx.Exec(`INSERT INTO user_keys(id,user_id,private_key,is_primary,key_version) VALUES(?,?,?,?,?)`,
			id, c.userID, body.PrivateKey, primary, version); err != nil {
			return err
		}
		// A request to manage the keys that the member already answered
		// holds copies of the old keys only: it waits for a new answer.
		if _, err := tx.Exec(`UPDATE org_unprivatizations SET state=?, private_keys=NULL, activation_token=NULL
			WHERE state=? AND member_id IN (SELECT id FROM org_members WHERE user_id=?)`, unprivPending, unprivReady, c.userID); err != nil {
			return err
		}
		return markMnemonicOutdated(tx, c.userID)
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
// as well, or the sign-in window for the upgrade's own re-encryption
// (tokenUpgradeAllowed).
func (s *Server) replaceAddressKeyTokens(c *ctx) (J, error) {
	var body struct {
		AddressKeyTokens []struct{ AddressKeyID, KeyPacket, Signature string }
		srpProof
	}
	if err := c.body(&body); err != nil {
		return nil, err
	}
	// upgrade: without the password, as the sign-in upgrade's own step. The
	// server cannot check that the new key packets open, so what they
	// replace is kept (token_before_upgrade).
	upgrade := false
	if _, err := s.requirePassword(c, body.srpProof); err != nil {
		// The upgrade re-encrypts the tokens to the v6 user key it just made.
		if body.SRPSession != "" {
			return nil, err
		}
		if ok, oerr := s.tokenUpgradeAllowed(c, body.AddressKeyTokens); oerr != nil || !ok {
			return nil, err
		}
		upgrade = true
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
			if upgrade {
				if _, err := tx.Exec(`UPDATE address_keys SET token_before_upgrade=token, signature_before_upgrade=signature WHERE id=?`, t.AddressKeyID); err != nil {
					return err
				}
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

// refuseKeyOrgCannotOpen refuses a new user key for a member whose keys the
// organization manages (org_members.private=0), as Proton's apps only let
// private users make one (UserKeysSection). Its apps send no organization
// copy of the new key, and without one an administrator can never relock
// it: "Change password" on the member (replaceUserKeys must relock every
// user key) would fail for good, and that is the only way back for a
// managed member, who has no recovery phrase.
func refuseKeyOrgCannotOpen(q querier, userID string) error {
	var managed int
	err := q.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=? AND private=0`, userID).Scan(&managed)
	if err != nil {
		return err
	}
	if managed > 0 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"Your organization manages your account keys, so only an administrator can change them")
	}
	return nil
}

// warnUncopiedMemberKeys tells the operator, at start-up, about managed
// members who already hold a user key the organization has no copy of:
// made before refuseKeyOrgCannotOpen, by turning on post-quantum keys on
// their own settings page. Their administrator cannot change their
// password, so they must not lose it.
func (s *Server) warnUncopiedMemberKeys() {
	var n int
	err := s.st.SystemQ("start-up check").QueryRow(`SELECT COUNT(DISTINCT m.id) FROM org_members m
		JOIN user_keys k ON k.user_id=m.user_id LEFT JOIN org_member_keys mk ON mk.key_id=k.id
		WHERE m.private=0 AND mk.key_id IS NULL AND NOT EXISTS
		(SELECT 1 FROM org_unprivatizations p WHERE p.member_id=m.id AND p.state=?)`, unprivReady).Scan(&n)
	if err != nil {
		s.log.Warn("checking managed members' key copies", "err", err)
		return
	}
	if n > 0 {
		s.log.Warn("managed members hold a user key their organization has no copy of: an administrator cannot reset their password",
			"members", n)
	}
}
