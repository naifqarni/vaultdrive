package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Signed audit chains (docs/audit-integrity.md).
//
// audit_chain.go chains every audit event to the one before it as it is
// written. On its own that shows a changed event, but whoever can write to
// the database can rebuild a whole chain. So the server also signs: every
// couple of seconds (SignAuditHeads) it checks what was added to each chain
// since the head it last signed, and signs the new head with an Ed25519 key
// kept outside the database. Every AuditCheckpointInterval the signed heads
// are also kept as checkpoints. Retention (PruneLogs) removes only whole
// prefixes of a chain that verified, and signs where the remaining chain
// starts. Each server also notes, outside the database, the newest head it
// signed for each tenant (the witness), and never signs on top of a chain
// that went back from there.
//
// What this proves: whoever can write to the database but does not hold
// the key and the data directory (SQL access, a database host that is not
// the application host, an edited backup restored) cannot change, remove,
// reorder or cut off signed events without verification showing it. An
// operator who holds the key could rewrite and re-sign the chain, but not
// so that it still matches signed heads an organization administrator kept:
// checking against those is the defence there.

// auditKeyFile is the default name of the signing key in the data directory,
// and auditWitnessFile the server's own record of the heads it signed.
const (
	auditKeyFile     = "audit-signing.key"
	auditWitnessFile = "audit-witness.log"
	// auditAdoptedFile holds when this server closed the adoption of chains
	// from before signing (Unix seconds): from then on a chain whose start
	// is not signed is refused, and an adoption signed well after that
	// time is reported as history cut off.
	auditAdoptedFile = "audit-adopted"
)

// LoadAuditKeys reads the audit signing key from path (default
// dataDir/audit-signing.key) and returns it with the public keys
// verification trusts: its own and the base64 keys in trusted. With create,
// a missing default key file is made; created reports that it was.
func LoadAuditKeys(dataDir, path, trusted string, create bool) (signer *auditchain.Signer, keys auditchain.Keys, created bool, err error) {
	keys, err = auditchain.ParseKeys(trusted)
	if err != nil {
		return nil, nil, false, err
	}
	isDefault := path == ""
	if isDefault {
		if dataDir == "" {
			return nil, nil, false, errors.New("audit signing key: set a data directory or a key file")
		}
		path = filepath.Join(dataDir, auditKeyFile)
	}
	priv, err := readAuditKey(path)
	if errors.Is(err, fs.ErrNotExist) && isDefault && create {
		priv, created, err = createAuditKey(path)
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("audit signing key %s: %w", path, err)
	}
	signer = auditchain.NewSigner(priv)
	keys[signer.ID] = signer.Public()
	return signer, keys, created, nil
}

func readAuditKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "PRIVATE KEY" {
		return nil, errors.New("not a PEM PRIVATE KEY")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("not an Ed25519 key")
	}
	return priv, nil
}

// createAuditKey writes a new key to a temporary file and links it into
// place, so that another process starting at the same time reads either no
// key or a whole one, and one of the two keys wins.
func createAuditKey(path string) (ed25519.PrivateKey, bool, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, false, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".audit-key-*")
	if err != nil {
		return nil, false, err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, false, err
	}
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		f.Close()
		return nil, false, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, false, err
	}
	if err := f.Close(); err != nil {
		return nil, false, err
	}
	if err := os.Link(tmp, path); errors.Is(err, fs.ErrExist) {
		k, err := readAuditKey(path)
		return k, false, err
	} else if err != nil {
		return nil, false, err
	}
	return priv, true, nil
}

// openAuditChain loads the key and the witness. The database records the
// key that signs its chains; a server with another key refuses to start,
// so that servers sharing a database, or a server restored without its key,
// cannot silently sign with a key of their own. Moving to a new key is
// allowed when the recorded key is among the trusted ones (a rotation), or
// with AuditAcceptNewKey.
func (s *Server) openAuditChain() error {
	cfg := s.cfg
	var recorded string
	err := s.st.DB.QueryRow(`SELECT key_id FROM audit_signing_key WHERE id=1`).Scan(&recorded)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if recorded != "" && cfg.AuditSigningKey == "" && cfg.DataDir != "" && !cfg.AuditAcceptNewKey {
		// Do not even make a key file that would then be refused.
		if _, err := os.Stat(filepath.Join(cfg.DataDir, auditKeyFile)); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("audit signing key: %s is missing, but the database's audit chains are signed with key %s; "+
				"give this server that key (VAULTDRIVE_AUDIT_SIGNING_KEY), or set VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY=1 to start a new one "+
				"(old signatures then verify only with the old public key in VAULTDRIVE_AUDIT_TRUSTED_KEYS)", filepath.Join(cfg.DataDir, auditKeyFile), recorded)
		}
	}
	if s.auditSigner, s.auditKeys, _, err = LoadAuditKeys(cfg.DataDir, cfg.AuditSigningKey, cfg.AuditTrustedKeys, true); err != nil {
		return err
	}
	mine := s.auditSigner.ID
	pub := base64.StdEncoding.EncodeToString(s.auditSigner.Public())
	switch {
	case recorded == "":
		if _, err := s.st.DB.Exec(`INSERT OR IGNORE INTO audit_signing_key(id,key_id,public_key) VALUES(1,?,?)`, mine, pub); err != nil {
			return err
		}
		if err := s.st.DB.QueryRow(`SELECT key_id FROM audit_signing_key WHERE id=1`).Scan(&recorded); err != nil {
			return err
		}
		if recorded != mine {
			return fmt.Errorf("audit signing key: another server sharing this database signs with key %s; give this server the same key (VAULTDRIVE_AUDIT_SIGNING_KEY)", recorded)
		}
	case recorded != mine:
		if s.auditKeys[recorded] == nil && !cfg.AuditAcceptNewKey {
			return fmt.Errorf("audit signing key: this server's key %s is not the key %s the database's audit chains are signed with; "+
				"give it that key (VAULTDRIVE_AUDIT_SIGNING_KEY), list the old public key in VAULTDRIVE_AUDIT_TRUSTED_KEYS to rotate, or set VAULTDRIVE_AUDIT_ACCEPT_NEW_KEY=1", mine, recorded)
		}
		if _, err := s.st.DB.Exec(`UPDATE audit_signing_key SET key_id=?, public_key=? WHERE id=1`, mine, pub); err != nil {
			return err
		}
		// The old signatures verify with the old public key, which must
		// come from the old key file (vaultdrive audit pubkey) or from a
		// copy kept outside, never from the database.
		s.log.Warn("audit signing key: changed", "from", recorded, "to", mine)
	}
	keyPath := cfg.AuditSigningKey
	if keyPath == "" {
		keyPath = filepath.Join(cfg.DataDir, auditKeyFile)
	}
	if fi, err := os.Stat(keyPath); err == nil && fi.Mode().Perm()&0o077 != 0 {
		s.log.Warn("audit signing key: others can read the key file; it should be mode 0600", "path", keyPath, "mode", fi.Mode().Perm().String())
	}
	var untrusted int
	rows, err := s.st.DB.Query(`SELECT DISTINCT key_id FROM audit_chain_heads WHERE key_id<>''`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && s.auditKeys[id] == nil {
			untrusted++
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if untrusted > 0 {
		s.log.Error("audit signing key: the database holds audit chains signed by keys this server does not trust; list their public keys in VAULTDRIVE_AUDIT_TRUSTED_KEYS", "keys", untrusted)
	}
	if cfg.DataDir != "" {
		if s.auditWitness, err = OpenAuditWitness(filepath.Join(cfg.DataDir, auditWitnessFile), true); err != nil {
			return err
		}
		if at := ReadAuditAdopted(cfg.DataDir); at > 0 && !cfg.AuditAdopt {
			s.auditAdoptedAt.Store(at)
		}
	}
	if s.auditAdoptedAt.Load() == 0 && !cfg.AuditAdopt {
		// A server that starts when chains were signed already (another
		// server did the upgrade) has nothing to adopt.
		var began int
		if err := s.st.DB.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM audit_chain_heads WHERE signature<>'' LIMIT 1) x`).Scan(&began); err != nil {
			return err
		}
		if began > 0 {
			s.closeAuditAdoption()
		}
	}
	return s.acceptAuditRollbacks()
}

// auditAcceptHashLen is how many hex digits of the hash a rollback
// acceptance names.
const auditAcceptHashLen = 12

// acceptAuditRollbacks takes the operator's word, for each
// TENANT:SEQ:HASH in AuditAcceptRollback, that the tenant's chain went back
// legitimately (a database restored from a backup, or commits lost in a
// crash or failover) from the head this server saw signed, numbered SEQ and
// with a hash starting with HASH (the server logs the setting when it
// refuses the chain): this server's witness is set to the stored signed
// head, or forgets the tenant when it has none, and the acceptance is
// recorded in the chain itself, so the organization sees it. Naming the
// head ties the acceptance to the one rollback the operator looked at: a
// setting left in place accepts nothing later, when the server has seen
// another head signed.
func (s *Server) acceptAuditRollbacks() error {
	ctx := store.System(context.Background(), "audit chain: rollback acceptance")
	for _, item := range strings.Split(s.cfg.AuditAcceptRollback, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		parts := strings.Split(item, ":")
		var seq int64
		var err error
		if len(parts) == 3 {
			seq, err = strconv.ParseInt(parts[1], 10, 64)
		}
		if len(parts) != 3 || parts[0] == "" || err != nil || len(parts[2]) != auditAcceptHashLen {
			return fmt.Errorf("VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK: %q is not TENANT:SEQ:HASH (the head this server saw signed, as it logs the setting when it refuses a chain)", item)
		}
		t := parts[0]
		wseq, whash, witnessed := s.auditWitness.Head(t)
		if !witnessed {
			continue
		}
		if wseq != seq || !strings.HasPrefix(whash, parts[2]) {
			s.log.Warn("audit chain: not accepting a rollback; this server saw another head signed", "tenant", t, "setting", item, "seen_signed", wseq)
			continue
		}
		st, err := auditChainState(ctx, s.st.DB, t)
		if err != nil {
			return err
		}
		if st.signed != nil && s.auditKeys.VerifyCheckpoint(*st.signed) != nil {
			s.log.Error("audit chain: not accepting a rollback; the stored signed head does not verify", "tenant", t)
			continue
		}
		// Does the stored chain still pass through what this server saw,
		// and does retention's record not reach past it?
		wh, _ := s.auditWitness.headAt(t)
		agrees := st.signed != nil && wseq <= st.signed.Seq &&
			(st.anchor == nil || witnessCut(st.anchor, wseq, whash, wh.time) == "" && (st.anchor.Cutoff != 0 || wseq >= st.anchor.Seq))
		if agrees && wseq > anchorSeq(st.anchor) {
			var at string
			s.st.DB.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE tenant_id=? AND seq=?`, t, wseq).Scan(&at)
			agrees = at == whash
		}
		if agrees {
			continue // nothing to accept, or accepted before
		}
		// From the stored signed head on, or, when retention's record is
		// past it, from nothing: the chain is then taken as it is.
		keep := st.signed
		if keep != nil && st.anchor != nil && keep.Seq <= st.anchor.Seq {
			keep = nil
		}
		if err := s.auditWitness.reset(t, keep); err != nil {
			return err
		}
		s.appendAudit(ctx, auditRecord{tenant: t, user: "operator", action: "audit.rollback_accepted",
			target: fmt.Sprintf("signed=%d,stored=%d", wseq, st.headSeq)})
		s.log.Warn("audit chain: rollback accepted by the operator", "tenant", t, "signed", wseq, "stored", st.headSeq)
	}
	return nil
}

// AuditWitness is a server's own record, outside the database, of the
// newest signed head it saw for each tenant: those it signed, and those
// other servers sharing the database signed. A chain may only grow: a
// database whose head is older than, or differs from, what this server saw
// signed was rolled back or rewritten, and the signer will not sign on top
// of it. It is a file of "tenant seq hash time" lines, appended to and compacted
// at start.
type AuditWitness struct {
	mu    sync.Mutex
	path  string
	f     *os.File
	heads map[string]auditHead
	lines int
	// failed is set when a write did not reach the disk; nothing more is
	// signed until a rewrite of the whole file succeeds.
	failed bool
}

// OpenAuditWitness reads the witness at path; with write it is compacted
// and kept open for appending.
func OpenAuditWitness(path string, write bool) (*AuditWitness, error) {
	w := &AuditWitness{path: path, heads: map[string]auditHead{}}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		// "tenant seq hash time"; lines written before the time was kept
		// have three fields.
		f := strings.Split(line, " ")
		if len(f) != 3 && len(f) != 4 || !isSHA256Hex(f[2]) || !auditchain.Plain(f[0]) {
			continue // a torn line
		}
		seq, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil || seq <= 0 {
			continue
		}
		var at int64
		if len(f) == 4 {
			if at, err = strconv.ParseInt(f[3], 10, 64); err != nil {
				continue
			}
		}
		if seq >= w.heads[f[0]].seq {
			w.heads[f[0]] = auditHead{seq, f[2], at}
		}
	}
	if write {
		if err := w.compact(); err != nil {
			return nil, err
		}
	}
	return w, nil
}

func (w *AuditWitness) compact() error {
	var b strings.Builder
	for t, h := range w.heads {
		fmt.Fprintf(&b, "%s %d %s %d\n", t, h.seq, h.hash, h.time)
	}
	tmp := w.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, w.path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(w.path)); err == nil {
		d.Sync()
		d.Close()
	}
	if w.f != nil {
		w.f.Close()
	}
	if f, err = os.OpenFile(w.path, os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		return err
	}
	w.f, w.lines = f, len(w.heads)
	return nil
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// reset sets a tenant's witnessed head to h, or forgets the tenant when h
// is nil, and rewrites the file.
func (w *AuditWitness) reset(tenant string, h *auditchain.Checkpoint) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if h == nil {
		delete(w.heads, tenant)
	} else {
		w.heads[tenant] = auditHead{h.Seq, h.Hash, h.Time}
	}
	return w.compact()
}

// Tenants lists the tenants the witness knows.
func (w *AuditWitness) Tenants() []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.heads))
	for t := range w.heads {
		out = append(out, t)
	}
	return out
}

// headAt is the newest head this server saw signed for tenant, with when
// it was signed (0 when that was not noted).
func (w *AuditWitness) headAt(tenant string) (h auditHead, ok bool) {
	if w == nil {
		return h, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	h, ok = w.heads[tenant]
	return h, ok
}

// AcceptRollbackItem is the TENANT:SEQ:HASH item of
// VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK that accepts tenant's chain going back
// from the newest head this server saw signed, as the server logs it when it
// refuses the chain and `vaultdrive audit verify` prints it after a restore.
func (w *AuditWitness) AcceptRollbackItem(tenant string) (string, bool) {
	seq, hash, ok := w.Head(tenant)
	if !ok || len(hash) < auditAcceptHashLen {
		return "", false
	}
	return fmt.Sprintf("%s:%d:%s", tenant, seq, hash[:auditAcceptHashLen]), true
}

// Head is the newest head this server signed for tenant.
func (w *AuditWitness) Head(tenant string) (seq int64, hash string, ok bool) {
	if w == nil {
		return 0, "", false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	h, ok := w.heads[tenant]
	return h.seq, h.hash, ok
}

func (w *AuditWitness) record(heads map[string]auditHead) error {
	if w == nil || len(heads) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return errors.New("audit witness opened read-only")
	}
	var b strings.Builder
	for t, h := range heads {
		if !auditchain.Plain(t) {
			continue // would break the file's lines; never signed either
		}
		if old := w.heads[t]; h.seq > old.seq || h.seq == old.seq && h.hash == old.hash && old.time == 0 {
			w.heads[t] = h
		}
		fmt.Fprintf(&b, "%s %d %s %d\n", t, h.seq, h.hash, h.time)
		w.lines++
	}
	if _, err := w.f.WriteString(b.String()); err != nil {
		w.failed = true
		return err
	}
	if err := w.f.Sync(); err != nil {
		w.failed = true
		return err
	}
	if w.lines > 4*len(w.heads)+10000 {
		return w.compact()
	}
	return nil
}

// healthy rewrites the file after a failed write, and says whether the
// witness can be relied on again.
func (w *AuditWitness) healthy() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failed {
		return nil
	}
	if err := w.compact(); err != nil {
		return err
	}
	w.failed = false
	return nil
}

// AuditPublicKey is the base64 public key that signs this server's audit
// checkpoints.
func (s *Server) AuditPublicKey() string {
	return base64.StdEncoding.EncodeToString(s.auditSigner.Public())
}

// auditLock serialises the writers of the chains (the sealer, checkpoints
// and retention) across servers that share a Postgres database; on SQLite
// write transactions already run one at a time.

type auditHead struct {
	seq  int64
	hash string
	time int64 // when it was signed
}

// auditState is what audit_chain_heads holds for a tenant: the chain's
// newest event, the newest signed head, and the anchor (the last event
// removed by retention).
type auditState struct {
	exists            bool
	headSeq           int64
	headHash          string
	signed            *auditchain.Checkpoint
	anchor            *auditchain.Anchor
	unsignedAnchorSeq int64 // an anchor from before signing, not signed yet
}

func auditChainState(ctx context.Context, q rowQuerier, tenant string) (auditState, error) {
	var st auditState
	var sg auditchain.Checkpoint
	var a auditchain.Anchor
	err := q.QueryRowContext(ctx, `SELECT seq,hash,signed_seq,signed_hash,signed_time,key_id,signature,
		pruned_seq,pruned_hash,anchor_cutoff,anchor_time,anchor_key_id,anchor_signature FROM audit_chain_heads WHERE tenant_id=?`, tenant).
		Scan(&st.headSeq, &st.headHash, &sg.Seq, &sg.Hash, &sg.Time, &sg.KeyID, &sg.Signature,
			&a.Seq, &a.Hash, &a.Cutoff, &a.Time, &a.KeyID, &a.Signature)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.exists = true
	if sg.Seq > 0 || sg.Signature != "" {
		sg.Tenant = tenant
		st.signed = &sg
	}
	if a.Seq != 0 {
		if a.Signature == "" && sg.Signature == "" {
			st.unsignedAnchorSeq = a.Seq
		}
		st.anchor = &a
	}
	return st, nil
}

func anchorSeq(a *auditchain.Anchor) int64 {
	if a == nil {
		return 0
	}
	return a.Seq
}

func seqOf(c *auditchain.Checkpoint) int64 {
	if c == nil {
		return 0
	}
	return c.Seq
}

// auditRefusedFor is how long the signer leaves a refused tenant alone
// before looking at its chain again.
const auditRefusedFor = time.Minute

// SignAuditHeads signs the head of every chain that grew since it was last
// signed, and returns how many it signed.
func (s *Server) SignAuditHeads(ctx context.Context) (int, error) {
	ctx = store.System(ctx, "audit chain: signing")
	// A server that cannot keep its witness must not sign: after a restart
	// it would not know what it signed.
	if err := s.auditWitness.healthy(); err != nil {
		return 0, fmt.Errorf("audit witness: %w; not signing until it can be written", err)
	}
	skip := s.auditVerify.refusedTenants()
	// Chains that grew, that have an unsigned anchor, or whose signed head
	// is newer than this server has seen (another server sharing the
	// database signed it): the last are checked from where this server saw
	// them, and their head is then noted in its witness.
	rows, err := s.st.DB.QueryContext(ctx, `SELECT tenant_id, signed_seq, seq<>signed_seq OR (pruned_seq>0 AND anchor_signature='')
		FROM audit_chain_heads WHERE seq<>signed_seq OR (pruned_seq>0 AND anchor_signature='') OR signature<>''`)
	if err != nil {
		return 0, err
	}
	var tenants []string
	for rows.Next() {
		var t string
		var signedSeq int64
		var due bool
		if err := rows.Scan(&t, &signedSeq, &due); err != nil {
			rows.Close()
			return 0, err
		}
		if !due {
			wseq, _, witnessed := s.auditWitness.Head(t)
			due = s.auditWitness != nil && (!witnessed || signedSeq > wseq)
		}
		if !auditchain.Plain(t) {
			continue // not an ID the server gives; nothing to sign
		}
		if due && !slices.Contains(skip, t) {
			tenants = append(tenants, t)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, t := range tenants {
		signed, err := s.signAuditHead(ctx, t)
		if signed {
			n++
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	// One pass adopts what there is to adopt, whatever else went wrong:
	// errors that held the window open would let it be held open.
	s.closeAuditAdoption()
	return n, errors.Join(errs...)
}

// closeAuditAdoption notes, in the data directory, that this server went
// once through every chain: retention anchors from before signing were
// adopted then, and one that turns up later was written by someone else.
func (s *Server) closeAuditAdoption() {
	if s.auditAdoptedAt.Load() != 0 {
		return
	}
	now := s.now().Unix()
	if s.cfg.DataDir != "" {
		path := filepath.Join(s.cfg.DataDir, auditAdoptedFile)
		if err := os.WriteFile(path, []byte(strconv.FormatInt(now, 10)+"\n"), 0o600); err != nil {
			s.log.Error("audit chain: noting the adoption", "err", err)
		}
	}
	s.auditAdoptedAt.Store(now)
}

// ReadAuditAdopted is when the server with data directory dir closed the
// adoption of chains from before signing, or 0.
func ReadAuditAdopted(dir string) int64 {
	b, err := os.ReadFile(filepath.Join(dir, auditAdoptedFile))
	if err != nil {
		return 0
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || at <= 0 {
		return 1 // closed, time unknown (written by an earlier version)
	}
	return at
}

// witnessCut says what is wrong when retention's anchor a reaches the head
// this server saw signed (seq, hash, signed at time), or "". That head is
// a checkpoint: removed as expired, it must have been signed by the
// retention cutoff (give or take auditchain.AnchorSlack), and an anchor
// exactly at it must carry its hash.
func witnessCut(a *auditchain.Anchor, seq int64, hash string, time int64) string {
	switch {
	case a == nil || seq > a.Seq:
		return ""
	case seq == a.Seq && a.Hash != hash:
		return fmt.Sprintf("where the log starts (after #%d) does not match the head this server saw signed there: history was rewritten", a.Seq)
	case a.Cutoff > 0 && time > a.Cutoff+auditchain.AnchorSlack:
		return fmt.Sprintf("this server saw #%d signed after the retention cutoff, yet events up to #%d were removed as expired: history was cut off", seq, a.Seq)
	}
	return ""
}

// lateAdoption says whether a is an adoption anchor (cutoff 0) signed well
// after adoption closed at closed: one no upgrade left.
func lateAdoption(a *auditchain.Anchor, closed int64) bool {
	return a != nil && a.Cutoff == 0 && closed > 1 && a.Time > closed+auditchain.AnchorSlack
}

// signAuditHead signs tenant's head if it can vouch for the chain up to it:
// the signed head and anchor it starts from verify, it does not go back
// from what this server signed before (the witness), and every event since
// links and hashes correctly. Otherwise someone wrote to the database
// without the key, and signing would launder that: the chain is refused,
// which verification reports, and logged.
//
// A chain never signed (written before signing existed) is adopted: it is
// verified whole and signed, together with its anchor, unless this server
// already signed it once.
func (s *Server) signAuditHead(ctx context.Context, tenant string) (bool, error) {
	var signed, seen *auditHead
	var problem string
	err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
		signed, seen, problem = nil, nil, ""
		if err := store.Lock(tx, "audit:"+tenant); err != nil {
			return err
		}
		st, err := auditChainState(ctx, tx, tenant)
		if err != nil || !st.exists {
			return err
		}
		if problem, err = s.auditSignProblem(ctx, tx, tenant, st); err != nil || problem != "" {
			return err
		}
		if st.signed != nil {
			seen = &auditHead{st.signed.Seq, st.signed.Hash, st.signed.Time} // checked above
		}
		now := s.now().Unix()
		if st.unsignedAnchorSeq > 0 {
			a := s.auditSigner.Anchor(tenant, st.anchor.Seq, st.anchor.Hash, 0, now)
			if _, err := tx.Exec(`UPDATE audit_chain_heads SET anchor_cutoff=?,anchor_time=?,anchor_key_id=?,anchor_signature=? WHERE tenant_id=?`,
				a.Cutoff, a.Time, a.KeyID, a.Signature, tenant); err != nil {
				return err
			}
		}
		if seqOf(st.signed) == st.headSeq && st.signed != nil && st.signed.Hash == st.headHash {
			return nil
		}
		cp := s.auditSigner.Checkpoint(tenant, st.headSeq, st.headHash, now)
		if _, err := tx.Exec(`UPDATE audit_chain_heads SET signed_seq=?,signed_hash=?,signed_time=?,key_id=?,signature=? WHERE tenant_id=?`,
			cp.Seq, cp.Hash, cp.Time, cp.KeyID, cp.Signature, tenant); err != nil {
			return err
		}
		signed = &auditHead{cp.Seq, cp.Hash, cp.Time}
		return nil
	})
	if err != nil {
		return false, err
	}
	if problem != "" {
		attrs := []any{"tenant", tenant, "problem", problem}
		if wseq, whash, ok := s.auditWitness.Head(tenant); ok {
			attrs = append(attrs, "seen_signed", wseq,
				"if_a_restore_or_crash_lost_events", fmt.Sprintf("VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=%s:%d:%s", tenant, wseq, whash[:auditAcceptHashLen]))
		}
		s.log.Error("audit chain: not signing; the chain was changed without the key", attrs...)
		s.auditVerify.refuse(tenant)
		return false, nil
	}
	note := signed
	if note == nil {
		note = seen
	}
	if note != nil {
		// Only once committed: the witness must never be ahead of a head
		// that a failed transaction did not keep.
		if err := s.auditWitness.record(map[string]auditHead{tenant: *note}); err != nil {
			return signed != nil, fmt.Errorf("audit witness: %w", err)
		}
	}
	return signed != nil, nil
}

// auditSignProblem says why tenant's chain must not be signed, or "".
func (s *Server) auditSignProblem(ctx context.Context, tx *sql.Tx, tenant string, st auditState) (string, error) {
	w, witnessed := s.auditWitness.headAt(tenant)
	wseq, whash := w.seq, w.hash
	start, prev := int64(0), auditchain.Genesis
	if st.anchor != nil {
		start, prev = st.anchor.Seq, st.anchor.Hash
		if st.unsignedAnchorSeq == 0 {
			if s.auditKeys.VerifyAnchor(tenant, *st.anchor) != nil || st.anchor.Seq < 0 {
				return fmt.Sprintf("the record of events removed by retention (through #%d) does not verify", st.anchor.Seq), nil //nolint:nilerr // a bad signature is the answer, not a failure
			}
		}
	}
	if st.anchor != nil && st.unsignedAnchorSeq == 0 && st.anchor.Cutoff == 0 && witnessed && wseq < st.anchor.Seq {
		return fmt.Sprintf("the chain was adopted as starting after #%d, but this server saw #%d signed", st.anchor.Seq, wseq), nil
	}
	if witnessed && st.unsignedAnchorSeq == 0 {
		if p := witnessCut(st.anchor, wseq, whash, w.time); p != "" {
			return p, nil
		}
	}
	if st.unsignedAnchorSeq == 0 && lateAdoption(st.anchor, s.auditAdoptedAt.Load()) {
		return fmt.Sprintf("the chain was adopted as starting after #%d long after the logs from before signing were adopted: history was cut off", st.anchor.Seq), nil
	}
	if st.unsignedAnchorSeq > 0 && s.auditAdoptedAt.Load() != 0 {
		return fmt.Sprintf("the record of events removed by retention (through #%d) is not signed, and this server adopted the chains from before signing already", st.anchor.Seq), nil
	}
	if st.signed == nil {
		if witnessed {
			return fmt.Sprintf("the chain has no signed head, but this server saw #%d signed", wseq), nil
		}
		// A chain from before signing has no signatures at all.
		rows, err := tx.QueryContext(ctx, `SELECT seq,hash,time,key_id,signature FROM audit_checkpoints WHERE tenant_id=?`, tenant)
		if err != nil {
			return "", err
		}
		var cps []auditchain.Checkpoint
		for rows.Next() {
			c := auditchain.Checkpoint{Tenant: tenant}
			if err := rows.Scan(&c.Seq, &c.Hash, &c.Time, &c.KeyID, &c.Signature); err != nil {
				rows.Close()
				return "", err
			}
			cps = append(cps, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", err
		}
		for _, c := range cps {
			if s.auditKeys.VerifyCheckpoint(c) == nil {
				return fmt.Sprintf("the chain has no signed head, but a signed checkpoint at #%d is kept", c.Seq), nil
			}
		}
	} else {
		if err := s.auditKeys.VerifyCheckpoint(*st.signed); err != nil {
			return "the signed head: " + err.Error(), nil //nolint:nilerr // a bad signature is the answer, not a failure
		}
		if witnessed && (wseq > st.signed.Seq || wseq == st.signed.Seq && whash != st.signed.Hash) {
			return fmt.Sprintf("the signed head #%d is older than #%d, which this server signed: the chain was rolled back", st.signed.Seq, wseq), nil
		}
		if st.signed.Seq >= start {
			start, prev = st.signed.Seq, st.signed.Hash
		}
		// A head signed elsewhere since this server last saw the chain
		// must grow from what it saw: checked from there.
		if witnessed && wseq > anchorSeq(st.anchor) && wseq < start {
			start, prev = wseq, whash
		}
	}
	// Every event from start: present, linked, unchanged, in this tenant,
	// up to the head; the witnessed one among them must be as signed.
	if start > 0 && (st.anchor == nil || start > st.anchor.Seq) {
		var at string
		if err := tx.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE tenant_id=? AND seq=?`, tenant, start).Scan(&at); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if at != prev {
			return fmt.Sprintf("event #%d does not match the signed head or this server's record of it: the chain was rewritten", start), nil
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id,prev_hash,hash
		FROM audit_events WHERE tenant_id=? AND seq>? ORDER BY seq`, tenant, start)
	if err != nil {
		return "", err
	}
	v := &auditchain.Verifier{Tenant: tenant, Keys: s.auditKeys}
	v.Resume(start, prev) // checked above
	if witnessed && wseq > start {
		v.Expect(wseq, whash, "this server's own record of the heads it signed")
	}
	if st.signed != nil && st.signed.Seq > start {
		v.Expect(st.signed.Seq, st.signed.Hash, "the signed head")
	}
	for rows.Next() {
		e, err := scanAuditEvent(rows)
		if err != nil {
			rows.Close()
			return "", err
		}
		v.Add(e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	v.Finish(st.headSeq, st.headHash)
	if !v.OK() {
		return v.Problems[0], nil
	}
	return "", nil
}

type rowScanner interface{ Scan(...any) error }

func scanAuditEvent(r rowScanner) (auditchain.Event, error) {
	var e auditchain.Event
	err := r.Scan(&e.Seq, &e.Tenant, &e.Time, &e.ActorUser, &e.ActorSession, &e.Action, &e.Target, &e.IP, &e.RequestID, &e.PrevHash, &e.Hash)
	return e, err
}

func (s *Server) checkpointInterval() time.Duration {
	if s.cfg.AuditCheckpointInterval > 0 {
		return s.cfg.AuditCheckpointInterval
	}
	return time.Hour
}

// CheckpointAudit keeps the signed head of every chain that grew since its
// last checkpoint, if that checkpoint is at least every old. It returns how
// many checkpoints it kept.
func (s *Server) CheckpointAudit(ctx context.Context, every time.Duration) (int, error) {
	ctx = store.WithLocks(store.System(ctx, "audit chain: checkpoints"), "audit-checkpoints")
	var n int
	cutoff := s.now().Add(-every).Unix()
	err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
		n = 0
		rows, err := tx.QueryContext(ctx, `SELECT h.tenant_id,h.signed_seq,h.signed_hash,h.signed_time,h.key_id,h.signature FROM audit_chain_heads h
			WHERE h.signed_seq > COALESCE((SELECT MAX(c.seq) FROM audit_checkpoints c WHERE c.tenant_id=h.tenant_id),0)
			AND COALESCE((SELECT MAX(c.time) FROM audit_checkpoints c WHERE c.tenant_id=h.tenant_id),0) <= ?`, cutoff)
		if err != nil {
			return err
		}
		var cps []auditchain.Checkpoint
		for rows.Next() {
			var c auditchain.Checkpoint
			if err := rows.Scan(&c.Tenant, &c.Seq, &c.Hash, &c.Time, &c.KeyID, &c.Signature); err != nil {
				rows.Close()
				return err
			}
			cps = append(cps, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range cps {
			// Keep only heads this server can vouch for: a head row a
			// database writer forged has no valid signature.
			if err := s.auditKeys.VerifyCheckpoint(c); err != nil {
				s.log.Error("audit chain: the signed head does not verify; not kept as a checkpoint", "tenant", c.Tenant, "seq", c.Seq, "err", err)
				continue
			}
			if _, err := tx.Exec(`INSERT INTO audit_checkpoints(tenant_id,seq,hash,time,key_id,signature) VALUES(?,?,?,?,?,?)`,
				c.Tenant, c.Seq, c.Hash, c.Time, c.KeyID, c.Signature); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// RunAuditChain signs grown chains every interval, and keeps checkpoints,
// until ctx ends.
func (s *Server) RunAuditChain(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.SignAuditHeads(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("audit chain: signing", "err", err)
		}
		if _, err := s.CheckpointAudit(ctx, s.checkpointInterval()); err != nil && ctx.Err() == nil {
			s.log.Error("audit chain: checkpoints", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
