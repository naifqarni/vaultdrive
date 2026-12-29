package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Signed key lists.
//
// A signed key list (SKL) is the list of an address's active public keys,
// with each key's primary flag and usage flags, signed by the address's
// primary keys. Proton's clients send a new one with every change to an
// address's keys, and read the latest one back with the address (their own)
// and with the address's public keys (anyone else's). It is the leaf data of
// Proton's key transparency: once epochs run (docs/key-transparency.md), a
// client can check that the keys the server hands out for an address are the
// ones its owner signed.
//
// The server keeps every revision and checks each new list before keeping it,
// in the same transaction as the key change it comes with:
//
//   - the data is the JSON list the clients write, field names spelled
//     exactly, every item naming a key of the address by its fingerprint and
//     SHA-256 fingerprints, each key once;
//   - the list is exactly the address's active keys, and an item is primary
//     exactly when the key is a primary key of the address;
//   - the signature verifies, in the key-list signature context, with the
//     address's v4 primary key after the change (the key the clients always
//     sign with), and is not one already on file (a replay).
//
// So a list on the server always describes the keys the server serves for the
// address, signed by the address's owner. A request whose list does not
// match is refused and its key change rolled back.
//
// An address gets its first list with its first key change from a client that
// sends one. From then on every key change must carry a new list, so the
// latest list never goes stale. Key migration, which re-locks keys without
// changing them, is the exception.

const (
	// sklContext is the signature context Proton's clients sign a key list in
	// (KT_SKL_SIGNING_CONTEXT, not marked critical).
	sklContext = "key-transparency.key-list"
	// maxSKLData bounds a list's data: an address has a handful of keys, each
	// item well under 1 KiB.
	maxSKLData = 32 << 10
	// maxSKLSignature bounds the armored signature: two signatures, one of
	// them post-quantum (ML-DSA-87 signatures are about 4.6 KB).
	maxSKLSignature = 32 << 10
	// maxSKLItems bounds the keys in one list.
	maxSKLItems = 64
	// maxKeyFlags is the highest combination of the key flags the clients
	// know (not compromised, not obsolete, no encryption, no signing).
	maxKeyFlags = 15
)

type signedKeyList struct{ Data, Signature string }

func (l *signedKeyList) check() error {
	if l == nil || l.Data == "" || l.Signature == "" {
		return errSKLRequired
	}
	return nil
}

var (
	errSKLRequired = errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "A signed key list is required")
	hexFingerprint = regexp.MustCompile(`^[0-9a-f]{40}$|^[0-9a-f]{64}$`)
	hexSHA256      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func invalidSKL(msg string) error {
	return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "Invalid signed key list: "+msg)
}

// sklItem is one key in a list's data.
type sklItem struct {
	Primary            int
	Flags              int
	Fingerprint        string
	SHA256Fingerprints []string
}

// sklItemFields are the fields of a list item, spelled as the clients write
// them.
var sklItemFields = []string{"Primary", "Flags", "Fingerprint", "SHA256Fingerprints"}

// checkSKLFieldNames walks the data's tokens and fails unless every item is
// an object with only the four fields, each at most once and spelled exactly
// so. encoding/json alone matches names case-insensitively and keeps the last
// of two equal names, while the clients' JSON.parse is case-sensitive:
// without this, a list could read one way to the server and another way to a
// client.
func checkSKLFieldNames(data string) error {
	dec := json.NewDecoder(bytes.NewReader([]byte(data)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return invalidSKL("data is not a key list")
	}
	for dec.More() {
		if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
			return invalidSKL("data is not a key list")
		}
		seen := map[string]bool{}
		for dec.More() {
			tok, err := dec.Token()
			name, ok := tok.(string)
			if err != nil || !ok || !slices.Contains(sklItemFields, name) || seen[name] {
				return invalidSKL("a key has an unknown or repeated field")
			}
			seen[name] = true
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return invalidSKL("data is not a key list")
			}
		}
		if _, err := dec.Token(); err != nil { // the closing brace
			return invalidSKL("data is not a key list")
		}
	}
	return nil
}

// parseSKLData reads a list's data strictly: a JSON array of items with
// exactly the fields the clients write, each of the right type.
func parseSKLData(data string) ([]sklItem, error) {
	if len(data) > maxSKLData {
		return nil, invalidSKL("too large")
	}
	if err := checkSKLFieldNames(data); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(data)))
	dec.DisallowUnknownFields()
	var items []struct {
		Primary            *int
		Flags              *int
		Fingerprint        *string
		SHA256Fingerprints *[]string
	}
	if err := dec.Decode(&items); err != nil {
		return nil, invalidSKL("data is not a key list")
	}
	if dec.More() {
		return nil, invalidSKL("data is not a key list")
	}
	if len(items) == 0 || len(items) > maxSKLItems {
		return nil, invalidSKL("wrong number of keys")
	}
	out := make([]sklItem, 0, len(items))
	for _, it := range items {
		if it.Primary == nil || it.Flags == nil || it.Fingerprint == nil || it.SHA256Fingerprints == nil {
			return nil, invalidSKL("a key is missing a field")
		}
		if *it.Primary != 0 && *it.Primary != 1 {
			return nil, invalidSKL("Primary must be 0 or 1")
		}
		if *it.Flags < 0 || *it.Flags > maxKeyFlags {
			return nil, invalidSKL("unknown key flags")
		}
		if !hexFingerprint.MatchString(*it.Fingerprint) {
			return nil, invalidSKL("malformed fingerprint")
		}
		if len(*it.SHA256Fingerprints) == 0 || len(*it.SHA256Fingerprints) > maxSKLItems {
			return nil, invalidSKL("malformed fingerprint")
		}
		for _, f := range *it.SHA256Fingerprints {
			if !hexSHA256.MatchString(f) {
				return nil, invalidSKL("malformed fingerprint")
			}
		}
		out = append(out, sklItem{*it.Primary, *it.Flags, *it.Fingerprint, *it.SHA256Fingerprints})
	}
	return out, nil
}

// sklKey is an address key as the list check sees it.
type sklKey struct {
	id, publicKey      string
	primary, active    bool
	version            int
	flags              int // address_keys.flags: the obsolete and compromised marks
	fingerprint        string
	sha256Fingerprints []string
}

func addressKeysForSKL(q querier, addressID string) ([]sklKey, error) {
	rows, err := store.SKLKeys(context.TODO(), q, addressID)
	if err != nil {
		return nil, err
	}
	keys := make([]sklKey, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, sklKey{id: r.ID, publicKey: r.PublicKey, primary: r.Primary, active: r.Active, version: r.Version, flags: r.Flags})
	}
	if len(keys) > maxSKLItems {
		return nil, invalidSKL("the address has too many keys")
	}
	for i := range keys {
		fp, sha, err := cryptocompat.KeyFingerprints(keys[i].publicKey)
		if err != nil {
			return nil, err
		}
		keys[i].fingerprint, keys[i].sha256Fingerprints = fp, sha
	}
	return keys, nil
}

// verifySKL checks a list against the address's keys as they are in q (after
// the key change it comes with) and returns nil when it may be kept.
func verifySKL(q querier, addressID string, l *signedKeyList) error {
	if err := l.check(); err != nil {
		return err
	}
	if len(l.Signature) > maxSKLSignature {
		return invalidSKL("signature too large")
	}
	items, err := parseSKLData(l.Data)
	if err != nil {
		return err
	}
	keys, err := addressKeysForSKL(q, addressID)
	if err != nil {
		return err
	}
	var active []string
	signer, signerVersion := "", 0
	for _, k := range keys {
		if k.active {
			active = append(active, k.id)
		}
		// The list must be signed by the address's active primary key of
		// the lowest OpenPGP version: the v4 primary key, which Proton's
		// clients always sign with (getPrimaryAddressKeysForSigning), also
		// next to a post-quantum one. A list signed only by a post-quantum
		// key added in the same request, which a fresh session may add
		// without the password (keys_pqc.go), is not the owner's.
		if k.primary && k.active && (signer == "" || k.version < signerVersion) {
			signer, signerVersion = k.publicKey, k.version
		}
	}
	if len(items) != len(active) {
		return invalidSKL("it must list every active key of the address once")
	}
	listed := map[string]bool{}
	for _, it := range items {
		i := slices.IndexFunc(keys, func(k sklKey) bool {
			return k.fingerprint == it.Fingerprint && slices.Equal(k.sha256Fingerprints, it.SHA256Fingerprints)
		})
		if i < 0 || !keys[i].active || listed[keys[i].id] {
			return invalidSKL("it must list every active key of the address once")
		}
		listed[keys[i].id] = true
		if (it.Primary == 1) != keys[i].primary {
			return invalidSKL("primary keys do not match")
		}
		// The obsolete and compromised marks must be the ones served with
		// the key (the clients compare them, compareKeyInfo), so that the
		// owner's signature covers them. Bits 4 and 8 (Proton Mail's email
		// marks) are not kept here and not compared.
		if it.Flags&3 != keyFlags(true)&keys[i].flags {
			return invalidSKL("key flags do not match")
		}
	}
	if signer == "" {
		return invalidSKL("the address has no primary key")
	}
	if err := cryptocompat.VerifyDetached([]string{signer}, []byte(l.Data), []byte(l.Signature), true, sklContext); err != nil {
		if errors.Is(err, cryptocompat.ErrSignature) {
			return invalidSKL("the signature does not verify with the address's primary key")
		}
		return invalidSKL("malformed signature")
	}
	return nil
}

// latestSKLRevision is the address's latest list revision, 0 for none.
func latestSKLRevision(q querier, addressID string) (int64, error) {
	return store.LatestSKLRevision(context.TODO(), q, addressID)
}

// recordSKL checks l and keeps it as the address's next revision. A nil list
// is allowed only while the address has none yet: after its first list,
// every key change must carry a new one.
func (s *Server) recordSKL(tx *sql.Tx, addressID string, l *signedKeyList) error {
	rev, err := latestSKLRevision(tx, addressID)
	if err != nil {
		return err
	}
	if l != nil && l.Data == "" && l.Signature == "" {
		// An empty object, as some clients send for "no list".
		l = nil
	}
	if l == nil {
		if rev > 0 {
			return errSKLRequired
		}
		return nil
	}
	if err := verifySKL(tx, addressID, l); err != nil {
		return err
	}
	// Only the owner can make a signature, but an old one can be sent again.
	// Every signature the clients make is new (it carries its time and a
	// random salt), so a signature already on file is a replay. It is
	// refused, so that a stolen session cannot roll the address back to an
	// earlier list.
	replay, err := store.SKLSignatureUsed(context.TODO(), tx, addressID, l.Signature)
	if err != nil {
		return err
	}
	if replay {
		return invalidSKL("this list was already published")
	}
	if rev+1 > ktMaxRevision {
		return invalidSKL("this address has too many revisions")
	}
	// The epoch that will include the list, which the clients note down to
	// check later that it was (ExpectedMinEpochID).
	expected, err := store.NextKTEpoch(context.TODO(), tx)
	if err != nil {
		return err
	}
	return store.AddSKL(context.TODO(), tx, addressID, rev+1, l.Data, l.Signature, expected, s.now().Unix())
}

// requireSKL is recordSKL for the routes on which Proton's clients always
// send a list.
func (s *Server) requireSKL(tx *sql.Tx, addressID string, l *signedKeyList) error {
	if err := l.check(); err != nil {
		return err
	}
	return s.recordSKL(tx, addressID, l)
}

// migrationSKL is the list check of the key migration routes. Migration
// re-locks keys without changing them, so the address's list stays right.
// Clients send a new one only when the address has none
// (createSignedKeyListForMigration), and then it is required.
func (s *Server) migrationSKL(tx *sql.Tx, addressID string, l *signedKeyList) error {
	if l == nil || (l.Data == "" && l.Signature == "") {
		rev, err := latestSKLRevision(tx, addressID)
		if err != nil {
			return err
		}
		if rev == 0 {
			return errSKLRequired
		}
		return nil
	}
	return s.recordSKL(tx, addressID, l)
}

// fetchedSKL is a list as the clients read it (FetchedSignedKeyList).
func fetchedSKL(l store.SKL) J {
	n := func(v sql.NullInt64) any {
		if v.Valid {
			return v.Int64
		}
		return nil
	}
	return J{
		"Revision": l.Revision, "Data": l.Data, "Signature": l.Signature,
		"MinEpochID": n(l.MinEpoch), "MaxEpochID": n(l.MaxEpoch), "ExpectedMinEpochID": n(l.ExpectedMinEpoch),
	}
}

// latestSKL is the address's latest list, or nil (JSON null) for none.
func latestSKL(q querier, addressID string) (any, error) {
	l, err := store.LatestSKL(context.TODO(), q, addressID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return fetchedSKL(l), nil
}

func (s *Server) signedKeyListRoutes() {
	s.handle("GET /core/v4/keys/signedkeylists", true, s.getSignedKeyLists)
	s.handle("POST /core/v4/keys/signedkeylists", true, s.postSignedKeyList)
	s.handle("PUT /core/v4/keys/signedkeylists/signature", true, s.putSignedKeyListSignature)
	s.handle("GET /core/v4/keys/signedkeylist", true, s.getSignedKeyList)
	// Key transparency's self-audit asks for an old revision without the
	// core/v4 prefix (getSignedKeyListRoute in @proton/shared/lib/api/keys).
	s.handle("GET /keys/signedkeylist", true, s.getSignedKeyList)
}

// sklAddress resolves the Identifier (an email) of the list routes to an
// address the caller may read keys of: the same rule as /core/v4/keys/all.
func (s *Server) sklAddress(c *ctx) (string, error) {
	_, addrID, found, err := s.ktAddressFor(c, c.r.URL.Query().Get("Identifier"))
	if err != nil {
		return "", err
	}
	var keys int
	if found {
		if keys, err = store.AddressKeysOn(c.Context(), s.st.DB, addrID); err != nil {
			return "", err
		}
	}
	if keys == 0 {
		// As /core/v4/keys/all answers for an address without keys.
		return "", errf(http.StatusUnprocessableEntity, 33102, "This address does not exist")
	}
	return addrID, nil
}

// getSignedKeyLists lists an address's lists after a revision, oldest first,
// 20 at a time (the clients ask again after the last one they got).
func (s *Server) getSignedKeyLists(c *ctx) (J, error) {
	addrID, err := s.sklAddress(c)
	if err != nil {
		return nil, err
	}
	after := int64(0)
	if v := c.r.URL.Query().Get("AfterRevision"); v != "" {
		if after, err = strconv.ParseInt(v, 10, 64); err != nil || after < 0 {
			return nil, errBadInput
		}
	}
	rows, err := store.SKLsAfter(c.Context(), s.st.DB, addrID, after, 20)
	if err != nil {
		return nil, err
	}
	lists := make([]J, 0, len(rows))
	for _, l := range rows {
		lists = append(lists, fetchedSKL(l))
	}
	return J{"SignedKeyLists": lists}, nil
}

// getSignedKeyList returns one revision of an address's list. Android asks
// for the list at an epoch instead; there are no epochs yet, so that answers
// with an empty list, as before.
func (s *Server) getSignedKeyList(c *ctx) (J, error) {
	q := c.r.URL.Query()
	if q.Get("Revision") == "" {
		return J{"SignedKeyList": J{"Data": nil, "Signature": nil, "MinEpochID": nil, "MaxEpochID": nil, "ExpectedMinEpochID": nil}}, nil
	}
	rev, err := strconv.ParseInt(q.Get("Revision"), 10, 64)
	if err != nil || rev < 1 {
		return nil, errBadInput
	}
	addrID, err := s.sklAddress(c)
	if err != nil {
		return nil, err
	}
	l, err := store.SKLAt(c.Context(), s.st.DB, addrID, rev)
	if err != nil {
		return nil, notFound(err)
	}
	return J{"SignedKeyList": fetchedSKL(l)}, nil
}

// postSignedKeyList publishes a new list for one of the caller's addresses
// without a key change: a client sends one when an address has none yet, or
// to correct the latest. A list with the latest list's data adds no
// revision (re-signing goes through the signature route).
func (s *Server) postSignedKeyList(c *ctx) (J, error) {
	var req struct {
		AddressID     string
		SignedKeyList *signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if err := req.SignedKeyList.check(); err != nil {
		return nil, err
	}
	var out any
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := ownAddressIn(tx, c.userID, req.AddressID); err != nil {
			return err
		}
		if err := verifySKL(tx, req.AddressID, req.SignedKeyList); err != nil {
			return err
		}
		last, err := store.LatestSKL(context.TODO(), tx, req.AddressID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err != nil || last.Data != req.SignedKeyList.Data {
			if err := s.recordSKL(tx, req.AddressID, req.SignedKeyList); err != nil {
				return err
			}
		}
		out, err = latestSKL(tx, req.AddressID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{"SignedKeyList": out}, nil
}

// putSignedKeyListSignature replaces the signature of an address's latest
// list, which clients do after the primary key changed. The data stays; the
// new signature must verify with the current primary key.
func (s *Server) putSignedKeyListSignature(c *ctx) (J, error) {
	var req struct {
		AddressID string
		Revision  int64
		Signature string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := ownAddressIn(tx, c.userID, req.AddressID); err != nil {
			return err
		}
		rev, err := latestSKLRevision(tx, req.AddressID)
		if err != nil {
			return err
		}
		if rev == 0 || req.Revision != rev {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "Only the latest signed key list can be signed again")
		}
		l, err := store.SKLAt(context.TODO(), tx, req.AddressID, rev)
		if err != nil {
			return err
		}
		if l.MinEpoch.Valid {
			// Committed to an epoch: its signature is history now.
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This signed key list is in an epoch already")
		}
		replay, err := store.SKLSignatureUsed(context.TODO(), tx, req.AddressID, req.Signature)
		if err != nil {
			return err
		}
		if replay {
			return invalidSKL("this signature was already published")
		}
		if err := verifySKL(tx, req.AddressID, &signedKeyList{Data: l.Data, Signature: req.Signature}); err != nil {
			return err
		}
		return store.SetSKLSignature(context.TODO(), tx, req.AddressID, rev, req.Signature)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// ownAddressIn fails unless addressID is one of userID's addresses.
func ownAddressIn(q querier, userID, addressID string) error {
	ok, err := store.HasAddress(context.TODO(), q, userID, addressID)
	if err != nil {
		return err
	}
	if !ok {
		return errf(http.StatusUnprocessableEntity, codeNotExists, "Address not found")
	}
	return nil
}
