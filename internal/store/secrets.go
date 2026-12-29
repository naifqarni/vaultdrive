package store

// Server secrets at rest (docs/security/cryptography.md, "Server secrets at
// rest").
//
// A few values in the database let whoever reads them act as the server or
// as a user: the server's own HMAC and signing keys (the meta table), the
// TOTP seeds of users and operators, and the client secrets of the
// organizations' identity providers. They are sealed with a key-encryption
// key that is kept out of the database and out of backups: a key file next
// to the audit signing key (DATA/secrets.key, made on first start with mode
// 0600) or VAULTDRIVE_SECRETS_KEY. A database copy or backup without that
// key no longer mints sessions, forges storage URLs or passes the second
// factor.
//
// The scheme follows Rails' ActiveRecord encryption and Vault's transit
// engine: AES-256-GCM, a fresh 96-bit nonce per value, and a prefix that
// names the format version and the key, so that keys can be rotated while
// older values stay readable:
//
//	vdenc:1:<key id>:<base64url(nonce || ciphertext || tag)>
//
// The associated data binds the value to where it lives (the prefix, a
// purpose naming the table and column, and the row's ID), so a sealed value
// copied into another row or column does not open.
//
// Every non-empty value of the inventory carries the prefix: one that does
// not is refused when read, and the server does not start while one is
// present (CheckSecrets), so a value written in clear into the database is
// never taken as a secret. Empty means not set.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// SecretsKeyFile is the default name of the key file in the data directory.
const SecretsKeyFile = "secrets.key"

const sealPrefix = "vdenc:1:"

// SecretsKeys is the key-encryption keyring: the current key seals, every
// key opens what it sealed.
type SecretsKeys struct {
	current string
	ids     []string // current first, as listed
	aeads   map[string]cipher.AEAD
	// Source says where the keys came from, for messages: a file path or
	// the environment variable's name.
	Source string
	// path is the key file the keys were read from, "" for the
	// environment.
	path string
}

// CurrentID is the ID of the key that seals new values.
func (k *SecretsKeys) CurrentID() string { return k.current }

// IDs are the IDs of every key, the current one first.
func (k *SecretsKeys) IDs() []string { return slices.Clone(k.ids) }

// Has reports whether the keyring holds the key with this ID.
func (k *SecretsKeys) Has(id string) bool { _, ok := k.aeads[id]; return ok }

// secretsKeyID names a key without telling anything about it.
func secretsKeyID(key []byte) string {
	h := sha256.Sum256(append([]byte("vaultdrive secrets key id\x00"), key...))
	return hex.EncodeToString(h[:4])
}

// ParseSecretsKeys reads a keyring: base64 keys of 32 bytes, separated by
// commas or new lines, the current key first. Lines starting with # are
// comments.
func ParseSecretsKeys(text, source string) (*SecretsKeys, error) {
	k := &SecretsKeys{aeads: map[string]cipher.AEAD{}, Source: source}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, f := range strings.Split(line, ",") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(f)
			if err != nil {
				raw, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(f, "="))
			}
			if err != nil || len(raw) != 32 {
				return nil, fmt.Errorf("secrets key (%s): each key is 32 bytes in base64, such as the output of `vaultdrive secrets new-key`", source)
			}
			block, err := aes.NewCipher(raw)
			if err != nil {
				return nil, err
			}
			aead, err := cipher.NewGCM(block)
			if err != nil {
				return nil, err
			}
			id := secretsKeyID(raw)
			if _, dup := k.aeads[id]; dup {
				continue
			}
			k.aeads[id] = aead
			k.ids = append(k.ids, id)
		}
	}
	if len(k.ids) == 0 {
		return nil, fmt.Errorf("secrets key (%s): no key", source)
	}
	k.current = k.ids[0]
	return k, nil
}

// NewSecretsKey returns a fresh random key in the keyring's text form.
func NewSecretsKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// SecretsKeySource says where LoadSecretsKeys looks.
type SecretsKeySource struct {
	// Env is the value of VAULTDRIVE_SECRETS_KEY: the keys themselves.
	Env string
	// File is a key file (VAULTDRIVE_SECRETS_KEY_FILE); empty means
	// DataDir/secrets.key.
	File    string
	DataDir string
}

// Path is the key file this source reads, or "" when the keys come from
// the environment.
func (src SecretsKeySource) Path() string {
	switch {
	case src.Env != "":
		return ""
	case src.File != "":
		return src.File
	case src.DataDir != "":
		return filepath.Join(src.DataDir, SecretsKeyFile)
	}
	return ""
}

// ErrNoSecretsKey is returned by LoadSecretsKeys when no key is set and
// the key file does not exist.
var ErrNoSecretsKey = errors.New("no secrets key")

// LoadSecretsKeys reads the keyring from the environment value or the key
// file. With create, a missing default key file (DataDir/secrets.key) is
// made (mode 0600) and created reports it; a missing named file is an
// error. Without create, a missing file is ErrNoSecretsKey.
func LoadSecretsKeys(src SecretsKeySource, create bool) (keys *SecretsKeys, created bool, err error) {
	if src.Env != "" {
		if src.File != "" {
			return nil, false, errors.New("secrets key: set VAULTDRIVE_SECRETS_KEY or VAULTDRIVE_SECRETS_KEY_FILE, not both")
		}
		k, err := ParseSecretsKeys(src.Env, "VAULTDRIVE_SECRETS_KEY")
		return k, false, err
	}
	path := src.Path()
	if path == "" {
		return nil, false, ErrNoSecretsKey
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if src.File != "" && create {
			// A file the operator named is never made up: it is
			// expected to be there (a mounted secret).
			return nil, false, fmt.Errorf("secrets key %s: %w", path, err)
		}
		if !create {
			return nil, false, ErrNoSecretsKey
		}
		if b, created, err = createSecretsKeyFile(path); err != nil {
			return nil, false, fmt.Errorf("secrets key %s: %w", path, err)
		}
	} else if err != nil {
		return nil, false, fmt.Errorf("secrets key %s: %w", path, err)
	}
	k, err := ParseSecretsKeys(string(b), path)
	if err != nil {
		return nil, false, err
	}
	k.path = path
	return k, created, nil
}

const secretsKeyFileHeader = `# vaultdrive secrets key (docs/backup-restore.md, docs/security/cryptography.md).
# It seals the server's own keys, TOTP seeds and identity provider secrets in
# the database. Keep a copy away from the database and its backups: without
# it a restored database cannot be used. One base64 key per line, the key in
# use first; older keys after it still open what they sealed.
`

// createSecretsKeyFile writes a new key file through a temporary file
// linked into place, so that two processes starting at once agree on one
// key (as createAuditKey does). It returns the file's contents.
func createSecretsKeyFile(path string) ([]byte, bool, error) {
	key, err := NewSecretsKey()
	if err != nil {
		return nil, false, err
	}
	body := []byte(secretsKeyFileHeader + key + "\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	tmp, err := writeTempPrivate(filepath.Dir(path), body)
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, path); errors.Is(err, fs.ErrExist) {
		b, err := os.ReadFile(path)
		return b, false, err
	} else if err != nil {
		return nil, false, err
	}
	return body, true, nil
}

func writeTempPrivate(dir string, body []byte) (string, error) {
	f, err := os.CreateTemp(dir, ".secrets-key-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	if err = f.Chmod(0o600); err == nil {
		if _, err = f.Write(body); err == nil {
			err = f.Sync()
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// AddSecretsKeyToFile puts a new key first in the key file at path, so it
// seals from then on, keeping the older keys after it. The file is
// replaced in one rename.
func AddSecretsKeyToFile(path string) (*SecretsKeys, error) {
	old, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := NewSecretsKey()
	if err != nil {
		return nil, err
	}
	var keep []string
	for _, line := range strings.Split(string(old), "\n") {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
			keep = append(keep, t)
		}
	}
	body := []byte(secretsKeyFileHeader + key + "\n" + strings.Join(keep, "\n") + "\n")
	k, err := ParseSecretsKeys(string(body), path)
	if err != nil {
		return nil, err
	}
	tmp, err := writeTempPrivate(filepath.Dir(path), body)
	if err != nil {
		return nil, err
	}
	// Keep the file's owner, so that a rotation run as root leaves a key
	// file the server's own user can still read.
	keepOwner(path, tmp)
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	k.path = path
	return k, nil
}

// SetSecretsKeys gives the store its keyring.
func (s *Store) SetSecretsKeys(k *SecretsKeys) { s.secrets.Store(k) }

// SecretsKeys is the store's keyring, nil when none was set.
func (s *Store) SecretsKeys() *SecretsKeys { return s.secrets.Load() }

// keysFor is the keyring, read again from its file when it lacks the key
// id: after "vaultdrive secrets rotate" a running server picks up the new
// key on the first value sealed with it.
func (s *Store) keysFor(id string) *SecretsKeys {
	k := s.secrets.Load()
	if k == nil || k.Has(id) || k.path == "" {
		return k
	}
	b, err := os.ReadFile(k.path)
	if err != nil {
		return k
	}
	fresh, err := ParseSecretsKeys(string(b), k.path)
	if err != nil || !fresh.Has(id) {
		return k
	}
	fresh.path = k.path
	s.secrets.CompareAndSwap(k, fresh)
	return fresh
}

// IsSealed reports whether a stored value is sealed.
func IsSealed(v string) bool { return strings.HasPrefix(v, sealPrefix) }

// SealedKeyID is the ID of the key that sealed v, "" for a plain value.
func SealedKeyID(v string) string {
	rest, ok := strings.CutPrefix(v, sealPrefix)
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, ":")
	return id
}

func sealAD(keyID, purpose, rowID string) []byte {
	return []byte(sealPrefix + keyID + ":" + purpose + "\x00" + rowID)
}

// missingKey explains a sealed value whose key the keyring lacks.
func (s *Store) missingKey(id string) error {
	src := "VAULTDRIVE_SECRETS_KEY or the key file (DATA/" + SecretsKeyFile + ")"
	if k := s.secrets.Load(); k != nil {
		src = k.Source
	}
	return fmt.Errorf("secrets: a value in the database is sealed with key %s, which this server does not have; "+
		"give it the secrets key that went with this database (%s, see docs/backup-restore.md)", id, src)
}

// Seal encrypts plain for the row rowID of purpose (the table and column,
// such as "totp"). An empty value stays empty: the schema uses it for "not
// set".
func (s *Store) Seal(purpose, rowID string, plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", nil
	}
	keys := s.secrets.Load()
	if keys == nil {
		return "", errors.New("secrets: no secrets key is set, so this value cannot be stored (VAULTDRIVE_SECRETS_KEY or DATA/" + SecretsKeyFile + ")")
	}
	id := keys.current
	aead := keys.aeads[id]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := aead.Seal(nonce, nonce, plain, sealAD(id, purpose, rowID))
	return sealPrefix + id + ":" + base64.RawURLEncoding.EncodeToString(out), nil
}

// SealString is Seal for text.
func (s *Store) SealString(purpose, rowID, plain string) (string, error) {
	return s.Seal(purpose, rowID, []byte(plain))
}

// Open decrypts a value Seal made for the same purpose and row. The empty
// value (nothing stored) opens as nothing; any other value without the
// prefix is refused.
func (s *Store) Open(purpose, rowID, stored string) ([]byte, error) {
	if stored == "" {
		return nil, nil
	}
	rest, ok := strings.CutPrefix(stored, sealPrefix)
	if !ok {
		return nil, fmt.Errorf("secrets: a %s value is not sealed", purpose)
	}
	id, body, ok := strings.Cut(rest, ":")
	if !ok {
		return nil, errors.New("secrets: malformed sealed value")
	}
	keys := s.keysFor(id)
	if keys == nil || !keys.Has(id) {
		return nil, s.missingKey(id)
	}
	aead := keys.aeads[id]
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
		return nil, errors.New("secrets: malformed sealed value")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], sealAD(id, purpose, rowID))
	if err != nil {
		return nil, fmt.Errorf("secrets: a sealed %s value does not open with key %s (changed or moved to another row)", purpose, id)
	}
	return plain, nil
}

// OpenString is Open for text.
func (s *Store) OpenString(purpose, rowID, stored string) (string, error) {
	b, err := s.Open(purpose, rowID, stored)
	return string(b), err
}

// The purposes values are sealed under, part of their associated data.
// The setup secret and the confirmed one of a TOTP row share theirs, so
// that confirming copies one column to the other in SQL.
const (
	SealMeta            = "meta"
	SealTOTP            = "totp"
	SealOperatorTOTP    = "operators.totp"
	SealSSOClientSecret = "sso_providers.client_secret"
	SealSRPChallenge    = "srp_challenges.state"
)

// sealedColumn is a column that holds a secret. Every column listed is
// written sealed, checked when the server starts, re-sealed by
// RotateSecrets, and counted by SecretsStatus. Columns of one purpose share their associated data, so SQL
// may copy a value between them within a row (totp's secret=pending).
type sealedColumn struct {
	table, id, column, purpose string
	blob                       bool
}

// sealedColumns is the inventory (docs/security/cryptography.md, "Server
// secrets at rest"). Hashes (token_hash, code_hash, password_hash), SRP
// verifiers and the clients' locked keys are not here: the server cannot
// use them to act as anyone.
var sealedColumns = []sealedColumn{
	{table: "meta", id: "k", column: "v", purpose: SealMeta, blob: true},
	{table: "totp", id: "user_id", column: "secret", purpose: SealTOTP},
	{table: "totp", id: "user_id", column: "pending", purpose: SealTOTP},
	{table: "operators", id: "id", column: "totp_secret", purpose: SealOperatorTOTP},
	{table: "operators", id: "id", column: "totp_pending", purpose: SealOperatorTOTP},
	{table: "sso_providers", id: "org_id", column: "client_secret", purpose: SealSSOClientSecret},
	// A waiting SRP challenge's secret ephemeral (minutes).
	{table: "srp_challenges", id: "id", column: "state", purpose: SealSRPChallenge},
}

type sealedRow struct {
	col   sealedColumn
	id    string
	value []byte
}

// sealedRows reads every non-empty value of the inventory's columns.
func (s *Store) sealedRows(ctx context.Context) ([]sealedRow, error) {
	q := s.With(System(ctx, "secrets at rest"))
	out := []sealedRow{}
	for _, c := range sealedColumns {
		rows, err := q.QueryContext(ctx, `SELECT `+c.id+`, `+c.column+` FROM `+c.table+` WHERE `+c.column+` IS NOT NULL`)
		if err != nil {
			return nil, fmt.Errorf("secrets: read %s.%s: %w", c.table, c.column, err)
		}
		for rows.Next() {
			var id string
			var v []byte
			if err := rows.Scan(&id, &v); err != nil {
				rows.Close()
				return nil, err
			}
			if len(v) > 0 {
				out = append(out, sealedRow{col: c, id: id, value: v})
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// reseal writes r's value sealed with the current key, only if the row
// still holds what was read: a value changed meanwhile was written sealed
// by its writer.
func (s *Store) reseal(ctx context.Context, r sealedRow) (bool, error) {
	plain, err := s.Open(r.col.purpose, r.id, string(r.value))
	if err != nil {
		return false, err
	}
	sealed, err := s.Seal(r.col.purpose, r.id, plain)
	if err != nil {
		return false, err
	}
	var newV, oldV any = sealed, string(r.value)
	if r.col.blob {
		newV, oldV = []byte(sealed), r.value
	}
	res, err := s.With(System(ctx, "secrets at rest")).ExecContext(ctx,
		`UPDATE `+r.col.table+` SET `+r.col.column+`=? WHERE `+r.col.id+`=? AND `+r.col.column+`=?`, newV, r.id, oldV)
	if err != nil {
		return false, fmt.Errorf("secrets: seal %s.%s: %w", r.col.table, r.col.column, err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// HasSealedSecrets reports whether the database holds any sealed value,
// and the IDs of the keys that sealed them.
func (s *Store) HasSealedSecrets(ctx context.Context) (bool, []string, error) {
	rows, err := s.sealedRows(ctx)
	if err != nil {
		return false, nil, err
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if id := SealedKeyID(string(r.value)); id != "" {
			seen[id] = true
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return len(ids) > 0, ids, nil
}

// CheckSecrets fails, naming them, if the inventory holds values sealed
// with keys the keyring lacks (a server given the wrong key, or one that
// made its own while sharing a database, must not start) or values in
// clear (written into the database by someone other than the server).
func (s *Store) CheckSecrets(ctx context.Context) error {
	keys := s.secrets.Load()
	if keys == nil {
		return errors.New("secrets: no secrets key is set")
	}
	if err := s.checkSecretsKey(ctx, keys); err != nil {
		return err
	}
	rows, err := s.sealedRows(ctx)
	if err != nil {
		return err
	}
	plainCols := map[string]int{}
	for _, r := range rows {
		id := SealedKeyID(string(r.value))
		if id == "" {
			plainCols[r.col.table+"."+r.col.column]++
			continue
		}
		if !keys.Has(id) {
			return s.missingKey(id)
		}
	}
	if len(plainCols) > 0 {
		where := make([]string, 0, len(plainCols))
		for c, n := range plainCols {
			where = append(where, fmt.Sprintf("%s (%d)", c, n))
		}
		sort.Strings(where)
		return fmt.Errorf("secrets: values that are not sealed are in %s; the server writes every one sealed, so these were written by someone else. Clear them (an authenticator seed cleared must be set up again by its account) and start again", strings.Join(where, ", "))
	}
	return nil
}

// secretsKeyCheck is a meta row sealed by the first server that seals
// anything in the database. Every later start must open it before it seals
// a value: two servers given different keys that start at once on a
// database still in clear would otherwise each seal part of it, both start,
// and each fail on the other's values. The row is inserted only if absent,
// so exactly one key wins and the other server refuses before it writes.
const secretsKeyCheck = "secrets-key-check"

// SecretsKeyChecked reports whether a server (or a command) has already
// tied a secrets key to this database (the secretsKeyCheck row). A database
// without it has never been served with a key.
func (s *Store) SecretsKeyChecked(ctx context.Context) (bool, error) {
	var n int
	err := s.With(System(ctx, "secrets at rest")).QueryRowContext(ctx, `SELECT COUNT(*) FROM meta WHERE k=?`, secretsKeyCheck).Scan(&n)
	return n > 0, err
}

func (s *Store) checkSecretsKey(ctx context.Context, keys *SecretsKeys) error {
	q := s.With(System(ctx, "secrets at rest"))
	probe := make([]byte, 16)
	if _, err := rand.Read(probe); err != nil {
		return err
	}
	sealed, err := s.Seal(SealMeta, secretsKeyCheck, probe)
	if err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO meta(k,v) VALUES(?,?) ON CONFLICT(k) DO NOTHING`, secretsKeyCheck, []byte(sealed)); err != nil {
		return fmt.Errorf("secrets: key check: %w", err)
	}
	var v []byte
	if err := q.QueryRowContext(ctx, `SELECT v FROM meta WHERE k=?`, secretsKeyCheck).Scan(&v); err != nil {
		return fmt.Errorf("secrets: key check: %w", err)
	}
	_, err = s.Open(SealMeta, secretsKeyCheck, string(v))
	return err
}

// RotateSecrets re-seals every value sealed with an older key with the
// current key, so the older keys can later be dropped. It
// returns how many values it re-sealed.
func (s *Store) RotateSecrets(ctx context.Context) (int, error) {
	keys := s.secrets.Load()
	if keys == nil {
		return 0, errors.New("secrets: no secrets key is set")
	}
	rows, err := s.sealedRows(ctx)
	if err != nil {
		return 0, err
	}
	for _, r := range rows {
		if !IsSealed(string(r.value)) {
			return 0, fmt.Errorf("secrets: a %s.%s value is not sealed; run the server once to see them all", r.col.table, r.col.column)
		}
	}
	n := 0
	for _, r := range rows {
		if SealedKeyID(string(r.value)) == keys.current {
			continue
		}
		ok, err := s.reseal(ctx, r)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// SecretsStatus counts the inventory's values by the key that sealed them
// ("" for plain values).
func (s *Store) SecretsStatus(ctx context.Context) (map[string]int, error) {
	rows, err := s.sealedRows(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, r := range rows {
		out[SealedKeyID(string(r.value))]++
	}
	return out, nil
}

const signPrefix = "vdmac:1:"

// Sign returns a tag over data that only a holder of the keyring can make
// (AES-GCM's GMAC, with the current key and a random nonce), for data kept
// where others can write it, such as a backup's manifest. purpose keeps
// tags for one use from being accepted for another.
func (k *SecretsKeys) Sign(purpose string, data []byte) (string, error) {
	aead := k.aeads[k.current]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	tag := aead.Seal(nonce, nonce, nil, signAD(k.current, purpose, data))
	return signPrefix + k.current + ":" + base64.StdEncoding.EncodeToString(tag), nil
}

// CheckSignature reports whether sig is a tag Sign made over data for
// purpose, with any key of the keyring.
func (k *SecretsKeys) CheckSignature(purpose, sig string, data []byte) error {
	id, b64, ok := strings.Cut(strings.TrimPrefix(sig, signPrefix), ":")
	if !strings.HasPrefix(sig, signPrefix) || !ok {
		return errors.New("not a signature vaultdrive makes")
	}
	aead, ok := k.aeads[id]
	if !ok {
		return fmt.Errorf("signed with secrets key %s, which %s does not hold", id, k.Source)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != aead.NonceSize()+aead.Overhead() {
		return errors.New("not a signature vaultdrive makes")
	}
	if _, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], signAD(id, purpose, data)); err != nil {
		return errors.New("the signature does not match")
	}
	return nil
}

func signAD(id, purpose string, data []byte) []byte {
	h := sha256.Sum256(data)
	return []byte("vaultdrive signature\x00" + id + "\x00" + purpose + "\x00" + hex.EncodeToString(h[:]))
}
