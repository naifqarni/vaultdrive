package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/kt"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Key transparency epochs (docs/key-transparency.md, phase 2).
//
// Every KTEpochEvery the server adds the signed key lists published since
// the last epoch to a sparse Merkle tree, one leaf per (address, revision)
// at VRF(address)[0:28] || revision, and starts a new epoch: the tree's root
// and a hash chain over all epochs. The clients ask for the epochs and for
// proofs that a revision is (or is not) in an epoch's tree, and check them
// against the root, so the server cannot show one person a list it does
// not show everyone else without the chain giving it away.
//
// Leaves are never changed or removed, so the tree of any epoch is the
// leaves added up to it, and its root stays what the epoch says.

const (
	// KTEpochEvery is how often a new epoch starts. Let's Encrypt allows 50
	// certificates per domain a week, and each epoch will need one.
	KTEpochEvery = 8 * time.Hour
	// ktTreeCache is how many epochs' trees stay in memory for proofs.
	ktTreeCache = 4
	// ktEpochPage is the most epochs one page lists.
	ktEpochPage = 100
)

// ktState is the server's key transparency state.
type ktState struct {
	// keyMu guards vrf, loaded once it loads without an error.
	keyMu sync.Mutex
	vrf   *kt.VRFKey

	// mu guards trees and builds.
	mu    sync.Mutex
	trees []ktTree // least recently used first
	// builds are the trees being built, by epoch, closed when done.
	builds map[int64]*ktBuild
	// buildSem lets one tree build run at a time.
	buildSem chan struct{}
}

type ktTree struct {
	epoch int64
	tree  *kt.Tree
}

type ktBuild struct {
	done    chan struct{}
	waiters int // guarded by ktState.mu
	tree    *kt.Tree
	err     error
}

// ktVRF is the server's VRF key, from a persistent secret. A failure is not
// kept: the next call tries again.
func (s *Server) ktVRF() (*kt.VRFKey, error) {
	s.kt.keyMu.Lock()
	defer s.kt.keyMu.Unlock()
	if s.kt.vrf != nil {
		return s.kt.vrf, nil
	}
	k, err := account.LoadVRFKey(s.st.Secret)
	if err != nil {
		return nil, err
	}
	s.kt.vrf = k
	return k, nil
}

var errAddressTaken = errf(http.StatusConflict, codeEmailTaken, "Email address already used")

// checkAddressFree refuses a new address that key transparency would take
// for another spelling of an existing address, or of one that was ever in
// its tree (account.AddressTaken). Run it in the transaction that adds the
// address; the VRF key is loaded when the server starts.
func (s *Server) checkAddressFree(q account.Querier, email string) error {
	k, err := s.ktVRF()
	if err != nil {
		return err
	}
	if tx, ok := q.(*sql.Tx); ok {
		// Two spellings made at once must not both pass: transactions run
		// side by side, so they take one lock per canonical address until
		// they commit.
		if err := store.Lock(tx, "address-canonical:"+kt.CanonicalEmail(email)); err != nil {
			return err
		}
	}
	taken, err := account.AddressTaken(q, k, email)
	if err != nil {
		return err
	}
	if taken {
		return errAddressTaken
	}
	return nil
}

// ktOutput is the VRF output for an address.
func (s *Server) ktOutput(email string) ([]byte, error) {
	k, err := s.ktVRF()
	if err != nil {
		return nil, err
	}
	in, err := kt.VRFInput(email)
	if err != nil {
		return nil, err
	}
	_, out, err := k.Prove(in)
	return out, err
}

// RunKTEpochs starts an epoch whenever the latest one is every old, checking
// each minute, until ctx ends.
func (s *Server) RunKTEpochs(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	// After a failure the next try waits longer each time, up to an hour,
	// so that a certificate authority that refuses is not asked each minute.
	var fails int
	var retryAt time.Time
	for {
		if s.now().Before(retryAt) {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			continue
		}
		due, err := s.ktEpochDue(ctx, every)
		if err == nil && due {
			var id int64
			if id, err = s.KTEpoch(ctx); err == nil {
				s.log.Info("key transparency: new epoch", "epoch", id)
			}
		}
		switch {
		case err == nil || errors.Is(err, errKTBusy):
			fails, retryAt = 0, time.Time{}
		case ctx.Err() == nil:
			fails++
			wait := min(time.Minute<<min(fails-1, 6), time.Hour)
			retryAt = s.now().Add(wait)
			s.log.Error("key transparency: epoch", "err", err, "retry_in", wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) ktEpochDue(ctx context.Context, every time.Duration) (bool, error) {
	sctx := store.System(ctx, "key transparency epochs")
	last, err := store.KTLastClaimed(sctx, s.st.With(sctx))
	if err != nil {
		return false, err
	}
	return !last.Valid || s.now().Sub(time.UnixMilli(last.Int64)) >= every, nil
}

type ktPending struct {
	addressID, email, data string
	revision               int64
}

// errKTRace is a build that another one overtook (another replica started
// the same epoch, or took over the lease): the next run starts over.
var errKTRace = errors.New("kt: the epoch changed while it was being built")

// KTEpoch starts the next epoch and returns its ID.
//
// The tree is worked out before the transaction that writes the epoch, so
// the database's write lock is held only for the writes. The transaction
// then checks that nothing it relied on changed (the latest epoch, the
// identities, each list still waiting) and gives up otherwise.
func (s *Server) KTEpoch(ctx context.Context) (int64, error) {
	if _, err := s.ktVRF(); err != nil {
		return 0, err
	}
	ctx = store.System(ctx, "key transparency epochs")
	q := s.st.With(ctx)
	// With certificates, one replica at a time makes an epoch, so that
	// they do not each get a certificate for it.
	if s.ktCerts != nil {
		ok, err := s.ktCerts.lease(ctx)
		if err != nil {
			return 0, err
		}
		if !ok {
			return 0, errKTBusy
		}
		defer s.ktCerts.release(ctx)
	}

	last, prevChain, err := store.KTLatestEpoch(ctx, q)
	if errors.Is(err, store.ErrNotFound) {
		last, prevChain = 0, hex.EncodeToString(make([]byte, sha256.Size))
	} else if err != nil {
		return 0, err
	}
	next := last + 1
	pending, err := ktPendingLists(ctx, q)
	if err != nil {
		return 0, err
	}

	// The leaves to add, and the canonical addresses taken on the way.
	type include struct {
		addressID string
		revision  int64
		leaf      kt.Leaf
	}
	var adds []include
	claims := map[string]string{} // VRF prefix -> address, new holders
	claimEmails := map[string]string{}
	outputs := map[string][]byte{}
	held := map[string]bool{}
	for _, p := range pending {
		out, seen := outputs[p.addressID]
		if !seen {
			out, err = s.ktOutput(p.email)
			switch {
			case errors.Is(err, kt.ErrNotASCII):
				s.log.Warn("key transparency: a non-ASCII address stays out of the tree", "address", p.addressID)
			case err != nil:
				return 0, err
			default:
				prefix := kt.IdentityPrefix(out)
				holder, err := store.KTHolder(ctx, q, prefix)
				switch {
				case errors.Is(err, store.ErrNotFound):
					if c, ok := claims[prefix]; ok {
						holder = c
					} else {
						claims[prefix], holder = p.addressID, p.addressID
						claimEmails[prefix] = p.email
					}
				case err != nil:
					return 0, err
				}
				held[p.addressID] = holder == p.addressID
				if !held[p.addressID] {
					s.log.Warn("key transparency: another address holds this address's canonical form; its key lists stay out of the tree",
						"address", p.addressID)
				}
			}
			outputs[p.addressID] = out
		}
		if !held[p.addressID] {
			continue
		}
		if p.revision < 1 || p.revision > ktMaxRevision {
			// recordSKL never writes one; skip it rather than stop every epoch.
			s.log.Error("key transparency: revision out of range", "address", p.addressID, "revision", p.revision)
			continue
		}
		adds = append(adds, include{p.addressID, p.revision, kt.Leaf{
			Key: kt.LeafKey(out, uint32(p.revision)), Value: kt.LeafValue([]byte(p.data), uint32(next)),
		}})
	}

	// The new tree: the last epoch's leaves and the new ones.
	var leaves []kt.Leaf
	if last > 0 {
		// Straight from the database when not in memory, not through the
		// proofs' build queue, which callers can fill.
		prevTree := s.ktCached(last)
		if prevTree == nil {
			if prevTree, err = ktLoadTree(ctx, q, last); err != nil {
				return 0, err
			}
		}
		leaves = prevTree.Leaves()
	}
	for _, a := range adds {
		leaves = append(leaves, a.leaf)
	}
	tree, err := kt.NewTree(leaves)
	if err != nil {
		return 0, err
	}
	root := tree.Root()
	prev, err := hex.DecodeString(prevChain)
	if err != nil || len(prev) != sha256.Size {
		return 0, fmt.Errorf("kt: epoch %d has a bad chain hash", last)
	}
	chain := sha256.Sum256(append(prev, root[:]...))
	chainHex := hex.EncodeToString(chain[:])

	// The new holders are written now, before the certificate is got, so
	// that an address made meanwhile with the same canonical form (after
	// its holder was deleted) is refused instead of being shut out of the
	// tree later. A holder whose address is gone by now starts the build
	// over, before any certificate is spent.
	if err := s.ktClaim(ctx, next, claims, claimEmails); err != nil {
		return 0, err
	}

	// The epoch's certificate, got before the epoch is written: an epoch
	// is published with its certificate or not at all.
	cert := ktEpochCert{claimedMS: s.now().UnixMilli()}
	if s.ktCerts != nil {
		if cert, err = s.ktCerts.certify(ctx, next, chainHex); err != nil {
			return 0, err
		}
	}

	err = s.st.TxContext(ctx, func(tx *sql.Tx) error {
		latest, err := store.KTMaxEpoch(context.TODO(), tx)
		if err != nil {
			return err
		}
		if latest != last {
			return errKTRace
		}
		if s.ktCerts != nil {
			if err := s.ktCerts.stillHeld(tx); err != nil {
				return err
			}
		}
		// The holders written above are still these (a primary key stops
		// a second one).
		for prefix, addressID := range claims {
			holder, err := store.KTHolder(context.TODO(), tx, prefix)
			if err != nil || holder != addressID {
				if err == nil || errors.Is(err, store.ErrNotFound) {
					err = errKTRace
				}
				return err
			}
		}
		lists := make([]store.KTEpochList, 0, len(adds))
		for _, a := range adds {
			lists = append(lists, store.KTEpochList{AddressID: a.addressID, Revision: a.revision,
				Leaf: store.KTLeaf{Key: hex.EncodeToString(a.leaf.Key[:]), Value: hex.EncodeToString(a.leaf.Value[:])}})
		}
		// A list gone with its address (deleted meanwhile) keeps its leaf,
		// as a deleted address's leaves do, so that the epoch and its
		// certificate do not depend on what users do while the certificate
		// is being got.
		if err := store.AddKTEpochLists(context.TODO(), tx, next, lists); err != nil {
			return err
		}
		return store.AddKTEpoch(context.TODO(), tx, store.KTEpoch{ID: next, TreeHash: hex.EncodeToString(root[:]), ChainHash: chainHex,
			PrevChainHash: prevChain, ClaimedTime: cert.claimedMS, Certificate: cert.pem, CertificateIssuer: int64(cert.issuer),
			CertificateTime: cert.certTime, Domain: cert.domain})
	})
	if err != nil {
		return 0, err
	}
	s.ktKeepTree(next, tree)
	return next, nil
}

// ktClaim writes an epoch's new holders of canonical addresses (prefix ->
// address, with each address's email) before its certificate is got.
func (s *Server) ktClaim(ctx context.Context, next int64, claims, emails map[string]string) error {
	if len(claims) == 0 {
		return nil
	}
	return s.st.TxContext(ctx, func(tx *sql.Tx) error {
		for prefix, addressID := range claims {
			if err := store.Lock(tx, "address-canonical:"+kt.CanonicalEmail(emails[prefix])); err != nil {
				return err
			}
			ok, err := store.AddressExists(context.TODO(), tx, addressID)
			if err != nil {
				return err
			}
			if !ok {
				return errKTRace
			}
			if err := store.ClaimKTIdentity(context.TODO(), tx, prefix, addressID, next); err != nil {
				return err
			}
			holder, err := store.KTHolder(context.TODO(), tx, prefix)
			if err != nil {
				return err
			}
			if holder != addressID {
				return errKTRace
			}
		}
		return nil
	})
}

// ktPendingLists are the lists published since the last epoch, of
// addresses that are the server's own: not guests, and not outside
// addresses an organization attached without proof, which the server
// cannot speak for. The oldest account's come first, so of two spellings
// of one address in the same epoch the older account holds it.
func ktPendingLists(ctx context.Context, q querier) ([]ktPending, error) {
	rows, err := store.KTPendingLists(ctx, q, guestPrefix+"%")
	if err != nil {
		return nil, err
	}
	pending := make([]ktPending, 0, len(rows))
	for _, r := range rows {
		pending = append(pending, ktPending{addressID: r.AddressID, email: r.Email, data: r.Data, revision: r.Revision})
	}
	return pending, nil
}

// ktMaxRevision is the highest revision a leaf path holds: the client
// writes the revision into 4 bytes, but its second byte as revision >>> 18
// (kt.LeafKey), which drops bits 16 and 17, so paths are only one to one
// below 2^16. recordSKL keeps revisions under it.
const ktMaxRevision = 1<<16 - 1

// ktLoadTree reads the tree of an epoch: every leaf added up to it.
func ktLoadTree(ctx context.Context, q querier, epoch int64) (*kt.Tree, error) {
	rows, err := store.KTLeaves(ctx, q, epoch)
	if err != nil {
		return nil, err
	}
	leaves := make([]kt.Leaf, 0, len(rows))
	for _, r := range rows {
		k, v := r.Key, r.Value
		var l kt.Leaf
		if err := decodeHash(k, &l.Key); err != nil {
			return nil, err
		}
		if err := decodeHash(v, &l.Value); err != nil {
			return nil, err
		}
		leaves = append(leaves, l)
	}
	return kt.NewTree(leaves)
}

func decodeHash(s string, out *[kt.KeyLen]byte) error {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != kt.KeyLen {
		return fmt.Errorf("kt: bad hash %q", s)
	}
	copy(out[:], b)
	return nil
}

// ktKeepTree puts an epoch's tree in the cache as the most recently used.
// The newest epoch's tree is never the one evicted: it is the one almost
// every proof is for.
func (s *Server) ktKeepTree(epoch int64, tree *kt.Tree) {
	s.kt.mu.Lock()
	defer s.kt.mu.Unlock()
	s.ktTouchLocked(epoch, tree)
}

func (s *Server) ktTouchLocked(epoch int64, tree *kt.Tree) {
	trees := s.kt.trees[:0]
	for _, t := range s.kt.trees {
		if t.epoch != epoch {
			trees = append(trees, t)
		}
	}
	trees = append(trees, ktTree{epoch, tree})
	if len(trees) > ktTreeCache {
		newest := 0
		for i, t := range trees {
			if t.epoch > trees[newest].epoch {
				newest = i
			}
		}
		drop := 0
		if newest == 0 {
			drop = 1
		}
		trees = append(trees[:drop], trees[drop+1:]...)
	}
	s.kt.trees = trees
}

// ktCached is an epoch's tree if it is in memory.
func (s *Server) ktCached(epoch int64) *kt.Tree {
	s.kt.mu.Lock()
	defer s.kt.mu.Unlock()
	for _, t := range s.kt.trees {
		if t.epoch == epoch {
			s.ktTouchLocked(epoch, t.tree)
			return t.tree
		}
	}
	return nil
}

// ktBuildTimeout bounds one tree build.
const ktBuildTimeout = 2 * time.Minute

// ktTreeOf is the tree of an epoch that exists, for a proof. A tree not in
// memory is built once however many requests ask for it, one build at a
// time. A request that goes away stops waiting, and a build nobody waits
// for any more is skipped, so asking for old epochs and hanging up queues
// no work.
func (s *Server) ktTreeOf(ctx context.Context, epoch int64) (*kt.Tree, error) {
	if t := s.ktCached(epoch); t != nil {
		return t, nil
	}
	s.kt.mu.Lock()
	if s.kt.builds == nil {
		s.kt.builds = map[int64]*ktBuild{}
		s.kt.buildSem = make(chan struct{}, 1)
	}
	b, building := s.kt.builds[epoch]
	if !building {
		b = &ktBuild{done: make(chan struct{})}
		s.kt.builds[epoch] = b
		go s.ktBuild(epoch, b)
	}
	b.waiters++
	s.kt.mu.Unlock()
	select {
	case <-b.done:
		return b.tree, b.err
	case <-ctx.Done():
		s.kt.mu.Lock()
		b.waiters--
		s.kt.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *Server) ktBuild(epoch int64, b *ktBuild) {
	defer close(b.done)
	s.kt.buildSem <- struct{}{}
	defer func() { <-s.kt.buildSem }()
	s.kt.mu.Lock()
	abandoned := b.waiters == 0
	if abandoned {
		delete(s.kt.builds, epoch)
	}
	s.kt.mu.Unlock()
	if abandoned {
		b.err = context.Canceled
		return
	}
	ctx, cancel := context.WithTimeout(store.System(context.Background(), "key transparency proofs"), ktBuildTimeout)
	defer cancel()
	b.tree, b.err = ktLoadTree(ctx, s.st.With(ctx), epoch)
	s.kt.mu.Lock()
	delete(s.kt.builds, epoch)
	if b.err == nil {
		s.ktTouchLocked(epoch, b.tree)
	}
	s.kt.mu.Unlock()
}

func (s *Server) ktRoutes() {
	// The web client's routes, then Android's (docs/inventory/android.md).
	s.handle("GET /kt/epochs", true, s.getKTEpochs)
	s.handle("GET /kt/epochs/{epochID}", true, s.getKTEpoch)
	s.handle("GET /kt/v1/epochs/{epochID}/proof", true, s.getKTProof)
	s.handle("GET /kt/v1/epochs", true, s.getKTEpochs)
	s.handle("GET /kt/v1/epochs/{epochID}", true, s.getKTEpoch)
	s.handle("GET /kt/v1/epochs/{epochID}/proof/{email}", true, s.getKTProof)
}

const (
	ktPEMBegin = "-----BEGIN CERTIFICATE-----"
	ktPEMEnd   = "-----END CERTIFICATE-----"
)

func ktEpochJ(e store.KTEpoch) J {
	id, tree, chain, prev, claimed, cert, issuer, certTime, domain := e.ID, e.TreeHash, e.ChainHash, e.PrevChainHash,
		e.ClaimedTime, e.Certificate, e.CertificateIssuer, e.CertificateTime, e.Domain
	// The web client splits the chain on a blank line between certificates
	// (parseCertChain), which certificates stored before that was so lack.
	cert = strings.ReplaceAll(cert, ktPEMEnd+"\n"+ktPEMBegin, ktPEMEnd+"\n\n"+ktPEMBegin)
	// ClaimedTime is in milliseconds: the web client reads it as a Date
	// value (fetchEpochByEpochID). CertificateTime is in seconds, as it is
	// written in the certificate's name (verifyAltName).
	return J{
		"EpochID": id, "TreeHash": tree, "ChainHash": chain, "PrevChainHash": prev, "ClaimedTime": claimed,
		"Certificate": cert, "CertificateIssuer": issuer, "CertificateTime": certTime, "Domain": domain,
	}
}

// ktQueryInt reads an optional non-negative integer parameter.
func ktQueryInt(c *ctx, name string, def int64) (int64, error) {
	v := c.r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, errf(http.StatusUnprocessableEntity, codeInvalidValue, name+" must be a whole number")
	}
	return n, nil
}

// getKTEpochs lists epochs, newest first: the clients take the first as the
// latest. SinceEpochID keeps only later ones.
func (s *Server) getKTEpochs(c *ctx) (J, error) {
	since, err := ktQueryInt(c, "SinceEpochID", 0)
	if err != nil {
		return nil, err
	}
	page, err := ktQueryInt(c, "Page", 0)
	if err != nil {
		return nil, err
	}
	size, err := ktQueryInt(c, "PageSize", ktEpochPage)
	if err != nil {
		return nil, err
	}
	if size == 0 || size > ktEpochPage {
		size = ktEpochPage
	}
	if page > 1<<20 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Page is too large")
	}
	q := c.db()
	total, err := store.KTEpochCount(c.Context(), q, since)
	if err != nil {
		return nil, err
	}
	rows, err := store.KTEpochs(c.Context(), q, since, size, page*size)
	if err != nil {
		return nil, err
	}
	epochs := make([]J, 0, len(rows))
	for _, e := range rows {
		epochs = append(epochs, ktEpochJ(e))
	}
	return J{"Total": total, "Epochs": epochs}, nil
}

var errNoEpoch = errf(http.StatusUnprocessableEntity, codeNotExists, "Epoch not found")

func (s *Server) ktEpochParam(c *ctx) (int64, error) {
	id, err := strconv.ParseInt(c.r.PathValue("epochID"), 10, 64)
	if err != nil || id < 1 {
		return 0, errNoEpoch
	}
	if _, err := store.GetKTEpoch(c.Context(), c.db(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return 0, errNoEpoch
		}
		return 0, err
	}
	return id, nil
}

func (s *Server) getKTEpoch(c *ctx) (J, error) {
	id, err := s.ktEpochParam(c)
	if err != nil {
		return nil, err
	}
	e, err := store.GetKTEpoch(c.Context(), c.db(), id)
	if err != nil {
		return nil, notFound(err)
	}
	return ktEpochJ(e), nil
}

// ktIdentifierVisible says whether the caller may ask about identifier (a
// canonical address): the same rule as for the address's public keys. A
// canonical address another address holds is answered for when that
// address is one the caller can reach; one nobody holds, when it is an
// address the caller can reach (often their own, before its first epoch).
// Anything else gets the answer an unknown address gets, so a proof tells
// nobody about addresses they could not look up anyway.
func (s *Server) ktIdentifierVisible(c *ctx, identifier, prefix string) (bool, error) {
	q := c.db()
	holder, err := store.KTHolder(c.Context(), q, prefix)
	switch {
	case err == nil:
		userID, err := store.AddressUser(c.Context(), q, holder)
		if errors.Is(err, store.ErrNotFound) {
			// The address was deleted; its leaves stay, and so does the
			// answer an unknown address gets.
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if userID == c.userID || c.tenantID == "" {
			return true, nil
		}
		return s.userReachable(q, c.tenantID, userID)
	case !errors.Is(err, store.ErrNotFound):
		return false, err
	}
	_, addrID, found, err := s.ktAddressFor(c, identifier)
	return found && addrID != "", err
}

// ktAddressFor finds the address an identifier names, as addressFor does,
// and failing that the caller's own address whose canonical form it is:
// the clients send the canonical form (j.doe@ becomes jdoe@).
func (s *Server) ktAddressFor(c *ctx, identifier string) (userID, addressID string, found bool, err error) {
	userID, addressID, found, err = s.addressFor(c.db(), c.tenantID, identifier)
	if err != nil || found {
		return
	}
	want := kt.CanonicalEmail(identifier)
	addrs, err := store.UserAddressEmails(c.Context(), c.db(), c.userID)
	if err != nil {
		return "", "", false, err
	}
	for _, a := range addrs {
		if kt.CanonicalEmail(a.Email) == want {
			return c.userID, a.ID, true, nil
		}
	}
	return "", "", false, nil
}

var errKTUnknownAddress = errf(http.StatusUnprocessableEntity, 33102, "This address does not exist")

// getKTProof proves that a revision of an address is in an epoch's tree, or
// that it is not.
func (s *Server) getKTProof(c *ctx) (J, error) {
	epoch, err := s.ktEpochParam(c)
	if err != nil {
		return nil, err
	}
	identifier := c.r.PathValue("email")
	if identifier == "" {
		identifier = c.r.URL.Query().Get("Identifier")
	}
	if identifier == "" || len(identifier) > 512 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Identifier is required")
	}
	rev, err := ktQueryInt(c, "Revision", 1)
	if err != nil {
		return nil, err
	}
	if rev > ktMaxRevision {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Revision is too large")
	}
	k, err := s.ktVRF()
	if err != nil {
		return nil, err
	}
	in, err := kt.VRFInput(identifier)
	if errors.Is(err, kt.ErrNotASCII) {
		return nil, errKTUnknownAddress
	}
	if err != nil {
		return nil, err
	}
	vrfProof, out, err := k.Prove(in)
	if err != nil {
		return nil, err
	}
	ok, err := s.ktIdentifierVisible(c, identifier, kt.IdentityPrefix(out))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errKTUnknownAddress
	}
	tree, err := s.ktTreeOf(c.Context(), epoch)
	if err != nil {
		return nil, err
	}
	key := kt.LeafKey(out, uint32(rev))
	p := tree.Prove(key)
	neighbors := make([]any, kt.Depth)
	for i, n := range p.Neighbors {
		if n != nil {
			neighbors[i] = hex.EncodeToString(n[:])
		}
	}
	proofType := 0 // absence
	if p.Found {
		if proofType, err = store.KTLeafKind(c.Context(), c.db(), hex.EncodeToString(key[:])); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				// The tree has it: a missing row is broken data, a 500.
				err = fmt.Errorf("kt: proved leaf %x is not stored", key)
			}
			return nil, err
		}
	}
	return J{"Proof": J{
		"Neighbors": neighbors, "Verifier": hex.EncodeToString(vrfProof), "Type": proofType,
		"ObsolescenceToken": nil, "Revision": rev,
	}}, nil
}
