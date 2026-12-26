package server

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// FIDO2 (WebAuthn) security keys as a second factor.
//
// The clients send the registration or authentication options back with
// the authenticator's answer, so the server keeps no challenge state: a
// challenge is an expiry time, random bytes and an HMAC over both, the
// purpose and the user. A challenge is accepted once.
//
// Attestation is "none": the server checks the authenticator data and keeps
// the credential's public key, but does not verify who made the key.

const (
	fido2Timeout      = 2 * time.Minute
	maxSecurityKeys   = 20
	maxKeyNameLength  = 100
	fido2FlagUP       = 0x01
	fido2FlagAT       = 0x40
	challengeRegister = "register"
	challengeAuth     = "auth"
)

var attestationFormats = []string{"none", "packed", "fido-u2f", "android-key", "android-safetynet", "apple", "tpm"}

// fido2Assertion is the FIDO2 object of POST /auth/v4/2fa and of the
// re-authentication proofs.
type fido2Assertion struct {
	AuthenticationOptions json.RawMessage
	ClientData            string
	AuthenticatorData     string
	Signature             string
	CredentialID          []int
}

func (s *Server) fido2Routes() {
	s.handle("GET /core/v4/settings/2fa/register", true, s.fido2RegistrationOptions)
	s.handle("POST /core/v4/settings/2fa/register", true, s.fido2Register)
	s.handle("POST /core/v4/settings/2fa/{credentialID}/remove", true, s.fido2Remove)
	s.handle("PUT /core/v4/settings/2fa/{credentialID}/rename", true, s.fido2Rename)
}

// byteList turns bytes into the number arrays the clients use for binary
// WebAuthn fields.
func byteList(b []byte) []int {
	out := make([]int, len(b))
	for i, v := range b {
		out[i] = int(v)
	}
	return out
}

func listBytes(l []int) ([]byte, bool) {
	out := make([]byte, len(l))
	for i, v := range l {
		if v < 0 || v > 255 {
			return nil, false
		}
		out[i] = byte(v)
	}
	return out, true
}

// rpID is the WebAuthn relying party: the host name the web app is served
// from, which is this server's public host.
func (c *ctx) rpID() string {
	u, err := url.Parse(c.baseURL())
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (s *Server) newChallenge(purpose, userID string) []byte {
	b := make([]byte, 24, 40)
	binary.BigEndian.PutUint64(b, uint64(time.Now().Add(fido2Timeout).Unix()))
	if _, err := rand.Read(b[8:]); err != nil {
		panic(err)
	}
	return append(b, s.challengeMAC(purpose, userID, b)...)
}

func (s *Server) challengeMAC(purpose, userID string, head []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte("webauthn\x00" + purpose + "\x00" + userID + "\x00"))
	m.Write(head)
	return m.Sum(nil)[:16]
}

// useChallenge checks a challenge and marks it used.
func (s *Server) useChallenge(purpose, userID string, ch []byte) bool {
	if len(ch) != 40 || !hmac.Equal(ch[24:], s.challengeMAC(purpose, userID, ch[:24])) {
		return false
	}
	exp := time.Unix(int64(binary.BigEndian.Uint64(ch[:8])), 0)
	now := time.Now()
	if exp.Before(now) {
		return false
	}
	key := string(ch)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.usedChallenges {
		if v.Before(now) {
			delete(s.usedChallenges, k)
		}
	}
	if _, used := s.usedChallenges[key]; used {
		return false
	}
	s.usedChallenges[key] = exp
	return true
}

type registeredKey struct {
	id, name, format string
}

func (s *Server) listKeys(userID string) ([]registeredKey, error) {
	rows, err := s.st.DB.Query(`SELECT id, name, format FROM fido2_keys WHERE user_id=? ORDER BY created, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []registeredKey
	for rows.Next() {
		var k registeredKey
		if err := rows.Scan(&k.id, &k.name, &k.format); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func credentialIDBytes(id string) []byte {
	b, _ := base64.RawURLEncoding.DecodeString(id)
	return b
}

// registeredKeys is the RegisteredKeys list of the settings.
func (s *Server) registeredKeys(userID string) ([]J, error) {
	keys, err := s.listKeys(userID)
	if err != nil {
		return nil, err
	}
	out := []J{}
	for _, k := range keys {
		out = append(out, J{"AttestationFormat": k.format, "CredentialID": byteList(credentialIDBytes(k.id)), "Name": k.name, "Flags": 0})
	}
	return out, nil
}

func credentialDescriptors(keys []registeredKey) []J {
	out := []J{}
	for _, k := range keys {
		out = append(out, J{"type": "public-key", "id": byteList(credentialIDBytes(k.id))})
	}
	return out
}

// fido2AuthenticationOptions is the FIDO2 object of a sign-in answer.
func (s *Server) fido2AuthenticationOptions(c *ctx, userID string) (J, error) {
	keys, err := s.listKeys(userID)
	if err != nil {
		return nil, err
	}
	reg, err := s.registeredKeys(userID)
	if err != nil {
		return nil, err
	}
	return J{
		"AuthenticationOptions": J{"publicKey": J{
			"challenge":        byteList(s.newChallenge(challengeAuth, userID)),
			"timeout":          fido2Timeout.Milliseconds(),
			"rpId":             c.rpID(),
			"allowCredentials": credentialDescriptors(keys),
			"userVerification": "discouraged",
		}},
		"RegisteredKeys": reg,
	}, nil
}

func (s *Server) fido2RegistrationOptions(c *ctx) (J, error) {
	keys, err := s.listKeys(c.userID)
	if err != nil {
		return nil, err
	}
	reg, err := s.registeredKeys(c.userID)
	if err != nil {
		return nil, err
	}
	var name string
	if err := c.db().QueryRow(`SELECT name FROM users WHERE id=?`, c.userID).Scan(&name); err != nil {
		return nil, err
	}
	selection := J{"requireResidentKey": false, "residentKey": "discouraged", "userVerification": "discouraged"}
	if c.r.URL.Query().Get("CrossPlatform") == "1" {
		selection["authenticatorAttachment"] = "cross-platform"
	}
	userHandle := sha256.Sum256([]byte("user:" + c.userID))
	return J{
		"RegistrationOptions": J{"publicKey": J{
			"rp":        J{"id": c.rpID(), "name": s.brand()},
			"user":      J{"id": byteList(userHandle[:16]), "name": name, "displayName": name},
			"challenge": byteList(s.newChallenge(challengeRegister, c.userID)),
			"pubKeyCredParams": []J{
				{"type": "public-key", "alg": -7},
				{"type": "public-key", "alg": -8},
				{"type": "public-key", "alg": -257},
			},
			"timeout":                fido2Timeout.Milliseconds(),
			"excludeCredentials":     credentialDescriptors(keys),
			"authenticatorSelection": selection,
			"attestation":            "none",
		}},
		"RegisteredKeys":     reg,
		"AttestationFormats": attestationFormats,
	}, nil
}

type clientData struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	Origin    string `json:"origin"`
}

var errFIDO2 = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid security key response")

// checkClientData decodes the client data and checks its type, challenge
// and origin.
func (s *Server) checkClientData(c *ctx, raw []byte, typ, purpose, userID string) bool {
	var cd clientData
	if json.Unmarshal(raw, &cd) != nil || cd.Type != typ {
		return false
	}
	ch, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(cd.Challenge, "="))
	if err != nil {
		return false
	}
	return originAllowed(cd.Origin, c.rpID()) && s.useChallenge(purpose, userID, ch)
}

// originAllowed accepts web origins on the relying party's host or its
// subdomains, and Android app origins (the authenticator data still binds
// the answer to the relying party).
func originAllowed(origin, rp string) bool {
	if strings.HasPrefix(origin, "android:apk-key-hash:") {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || rp == "" {
		return false
	}
	host := u.Hostname()
	if u.Scheme != "https" && (u.Scheme != "http" || (host != "localhost" && net.ParseIP(host) == nil && host != rp)) {
		return false
	}
	return host == rp || strings.HasSuffix(host, "."+rp)
}

type authData struct {
	rpIDHash  []byte
	flags     byte
	signCount uint32
	credID    []byte
	coseKey   []byte
}

func parseAuthData(b []byte, attested bool) (*authData, bool) {
	if len(b) < 37 {
		return nil, false
	}
	ad := &authData{rpIDHash: b[:32], flags: b[32], signCount: binary.BigEndian.Uint32(b[33:37])}
	if !attested {
		return ad, true
	}
	rest := b[37:]
	if ad.flags&fido2FlagAT == 0 || len(rest) < 18 {
		return nil, false
	}
	n := int(binary.BigEndian.Uint16(rest[16:18]))
	rest = rest[18:]
	if n == 0 || n > 1023 || len(rest) < n {
		return nil, false
	}
	ad.credID, rest = rest[:n], rest[n:]
	var key cbor.RawMessage
	if err := cbor.NewDecoder(bytes.NewReader(rest)).Decode(&key); err != nil {
		return nil, false
	}
	ad.coseKey = key
	return ad, true
}

func (s *Server) fido2Register(c *ctx) (J, error) {
	var req struct {
		srpProof
		RegistrationOptions json.RawMessage
		ClientData          string
		AttestationObject   string
		Transports          []string
		Name                string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > maxKeyNameLength {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid security key name")
	}
	proof, err := s.requirePassword(c, req.srpProof)
	if err != nil {
		return nil, err
	}
	cdRaw, err1 := base64.StdEncoding.DecodeString(req.ClientData)
	attRaw, err2 := base64.StdEncoding.DecodeString(req.AttestationObject)
	if err1 != nil || err2 != nil || !s.checkClientData(c, cdRaw, "webauthn.create", challengeRegister, c.userID) {
		return nil, errFIDO2
	}
	var att struct {
		Fmt      string          `cbor:"fmt"`
		AttStmt  cbor.RawMessage `cbor:"attStmt"`
		AuthData []byte          `cbor:"authData"`
	}
	if err := cbor.Unmarshal(attRaw, &att); err != nil {
		return nil, errFIDO2
	}
	ad, ok := parseAuthData(att.AuthData, true)
	rpHash := sha256.Sum256([]byte(c.rpID()))
	if !ok || !hmac.Equal(ad.rpIDHash, rpHash[:]) || ad.flags&fido2FlagUP == 0 {
		return nil, errFIDO2
	}
	if _, err := parseCOSEKey(ad.coseKey); err != nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Unsupported security key algorithm")
	}
	format := att.Fmt
	if format == "" {
		format = "none"
	}
	id := base64.RawURLEncoding.EncodeToString(ad.credID)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM fido2_keys WHERE user_id=?`, c.userID).Scan(&n); err != nil {
			return err
		}
		if n >= maxSecurityKeys {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Too many security keys")
		}
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM fido2_keys WHERE id=?`, id).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "This security key is already registered")
		}
		if _, err := tx.Exec(`INSERT INTO fido2_keys(id,user_id,public_key,name,format,sign_count,created) VALUES(?,?,?,?,?,?,?)`,
			id, c.userID, ad.coseKey, req.Name, format, ad.signCount, store.Now()); err != nil {
			return err
		}
		return clearTwoFactorReset(tx, c.userID)
	})
	if err != nil {
		return nil, err
	}
	if err := s.grantTwoFactorScope(c.uid, time.Now().Add(passwordScopeTTL).Unix()); err != nil {
		return nil, err
	}
	return s.settingsResponse(c.userID, proof)
}

func (s *Server) fido2Remove(c *ctx) (J, error) {
	var req srpProof
	if err := c.bodyOpt(&req); err != nil {
		return nil, err
	}
	proof, err := s.requirePassword(c, req)
	if err != nil {
		return nil, err
	}
	res, err := c.db().Exec(`DELETE FROM fido2_keys WHERE id=? AND user_id=?`, c.r.PathValue("credentialID"), c.userID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errNotFound
	}
	return s.settingsResponse(c.userID, proof)
}

func (s *Server) fido2Rename(c *ctx) (J, error) {
	var req struct{ Name string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > maxKeyNameLength {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid security key name")
	}
	res, err := c.db().Exec(`UPDATE fido2_keys SET name=? WHERE id=? AND user_id=?`, req.Name, c.r.PathValue("credentialID"), c.userID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errNotFound
	}
	return s.settingsResponse(c.userID, "")
}

// verifyFIDO2Assertion checks a security key's answer to an authentication
// challenge. A wrong answer reports false; a malformed one is an error.
func (s *Server) verifyFIDO2Assertion(c *ctx, userID string, a *fido2Assertion) (bool, error) {
	credID, ok := listBytes(a.CredentialID)
	cdRaw, err1 := base64.StdEncoding.DecodeString(a.ClientData)
	adRaw, err2 := base64.StdEncoding.DecodeString(a.AuthenticatorData)
	sig, err3 := base64.StdEncoding.DecodeString(a.Signature)
	if !ok || err1 != nil || err2 != nil || err3 != nil {
		return false, errFIDO2
	}
	id := base64.RawURLEncoding.EncodeToString(credID)
	var coseRaw []byte
	var count int64
	err := c.db().QueryRow(`SELECT public_key, sign_count FROM fido2_keys WHERE id=? AND user_id=?`, id, userID).Scan(&coseRaw, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ad, ok := parseAuthData(adRaw, false)
	rpHash := sha256.Sum256([]byte(c.rpID()))
	if !ok || !hmac.Equal(ad.rpIDHash, rpHash[:]) || ad.flags&fido2FlagUP == 0 {
		return false, nil
	}
	if !s.checkClientData(c, cdRaw, "webauthn.get", challengeAuth, userID) {
		return false, nil
	}
	// A counter that does not grow means the key may have been cloned.
	if (ad.signCount != 0 || count != 0) && int64(ad.signCount) <= count {
		return false, nil
	}
	key, err := parseCOSEKey(coseRaw)
	if err != nil {
		return false, err
	}
	cdHash := sha256.Sum256(cdRaw)
	if !key.verify(append(append([]byte{}, adRaw...), cdHash[:]...), sig) {
		return false, nil
	}
	_, err = c.db().Exec(`UPDATE fido2_keys SET sign_count=? WHERE id=?`, ad.signCount, id)
	return err == nil, err
}

// COSE public keys (RFC 9053) for the three algorithms offered at
// registration: ES256, EdDSA (Ed25519) and RS256.

type coseKey struct {
	ec  *ecdsa.PublicKey
	ed  ed25519.PublicKey
	rsa *rsa.PublicKey
}

func parseCOSEKey(raw []byte) (*coseKey, error) {
	var m map[int]any
	if err := cbor.Unmarshal(raw, &m); err != nil {
		return nil, errFIDO2
	}
	num := func(k int) int64 {
		switch v := m[k].(type) {
		case int64:
			return v
		case uint64:
			return int64(v)
		}
		return 0
	}
	bin := func(k int) []byte { b, _ := m[k].([]byte); return b }
	switch kty, alg := num(1), num(3); {
	case kty == 2 && alg == -7 && num(-1) == 1:
		x, y := bin(-2), bin(-3)
		if len(x) != 32 || len(y) != 32 {
			return nil, errFIDO2
		}
		// ParseUncompressedPublicKey rejects points that are not on the curve.
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			return nil, errFIDO2
		}
		return &coseKey{ec: pub}, nil
	case kty == 1 && alg == -8 && num(-1) == 6:
		x := bin(-2)
		if len(x) != ed25519.PublicKeySize {
			return nil, errFIDO2
		}
		return &coseKey{ed: ed25519.PublicKey(x)}, nil
	case kty == 3 && alg == -257:
		n, e := bin(-1), bin(-2)
		if len(n) < 256 || len(e) == 0 || len(e) > 4 {
			return nil, errFIDO2
		}
		return &coseKey{rsa: &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}}, nil
	}
	return nil, errFIDO2
}

func (k *coseKey) verify(data, sig []byte) bool {
	switch {
	case k.ec != nil:
		h := sha256.Sum256(data)
		return ecdsa.VerifyASN1(k.ec, h[:], sig)
	case k.ed != nil:
		return ed25519.Verify(k.ed, data, sig)
	case k.rsa != nil:
		h := sha256.Sum256(data)
		return rsa.VerifyPKCS1v15(k.rsa, crypto.SHA256, h[:], sig) == nil
	}
	return false
}
