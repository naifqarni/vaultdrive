package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/ProtonMail/go-srp"

	"github.com/naifqarni/vaultdrive/internal/srpmod"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Pending SRP challenges and failed-attempt counters are kept in the
// database (store/auth_state.go), so a restart forgets neither: a sign-in
// in progress carries on, and a restart does not give an attacker fresh
// guesses. Both are filled by unauthenticated requests: challenges are
// capped, counters expire with their window and are pruned by the
// collector, and the per-address request limits (limit_client.go) bound
// how fast either grows.

// maxPendingSRP caps the SRP challenges waiting for a proof. A challenge
// lives srpSessionTTL; past the cap, new challenges are refused until old
// ones expire. A variable, not a constant, so tests can lower it.
var maxPendingSRP = 50000

// errBusy is a sign-in limit, so it answers 422/2028 rather than 429: an
// automatic retry cannot help and a 429 makes Windows pause every request to
// the host (docs/server-behavior.md 4.6).
var errBusy = errf(422, codeTooManyAttempts, "Too many sign-in attempts in progress. Please try again later")

// authQ is where the sign-in state is read and written: no organization's
// data, so outside any tenant scope. A stalled database fails a sign-in
// after authStateTimeout (closed: limited, not let through) rather than
// holding the request.
func (s *Server) authQ(ctx context.Context) (context.Context, store.Q, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(store.System(ctx, "sign-in state"), authStateTimeout)
	return ctx, s.st.With(ctx), cancel
}

const authStateTimeout = 5 * time.Second

// newSRPServer starts the server side of an SRP exchange for a verifier,
// with a secret ephemeral of its own choosing that putSRP can store: a
// random number in (4096, N-1), as go-srp's NewServer picks it.
func newSRPServer(verifier []byte) (*srp.Server, []byte, error) {
	mod := srpmod.Modulus()
	nMinus1 := new(big.Int).Sub(leInt(mod), big.NewInt(1))
	low := big.NewInt(2 * 2048)
	for {
		x, err := rand.Int(rand.Reader, nMinus1)
		if err != nil {
			return nil, nil, err
		}
		if x.Cmp(low) > 0 {
			secret := leBytes(x, 256)
			srv, err := srp.NewServerWithSecret(mod, verifier, secret, 2048)
			return srv, secret, err
		}
	}
}

// leInt and leBytes convert little endian numbers, as go-srp keeps them.
func leInt(b []byte) *big.Int {
	r := make([]byte, len(b))
	for i := range b {
		r[len(b)-1-i] = b[i]
	}
	return new(big.Int).SetBytes(r)
}

func leBytes(x *big.Int, n int) []byte {
	be := x.FillBytes(make([]byte, n))
	for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
		be[i], be[j] = be[j], be[i]
	}
	return be
}

// srpState is what a stored challenge needs to answer its proof, sealed
// with secrets.key: whoever holds the secret ephemeral could complete the
// exchange in the server's place.
type srpState struct {
	Secret   []byte `json:"s"`
	Verifier []byte `json:"v"`
	// The row's other columns, checked when it is read back, so a row
	// rebound in the database is refused.
	Subject  string `json:"u"`
	Name     string `json:"n"`
	Mnemonic bool   `json:"m"`
	Expires  int64  `json:"e"`
}

// putSRP stores a new SRP challenge, made with newSRPServer.
func (s *Server) putSRP(ctx context.Context, id string, sess *srpSession) error {
	plain, err := json.Marshal(srpState{Secret: sess.secret, Verifier: sess.verifier,
		Subject: sess.user, Name: sess.name, Mnemonic: sess.mnemonic, Expires: sess.expires.Unix()})
	if err != nil {
		return err
	}
	sealed, err := s.st.Seal(store.SealSRPChallenge, id, plain)
	if err != nil {
		return err
	}
	ctx, q, done := s.authQ(ctx)
	defer done()
	err = store.PutSRPChallenge(ctx, q, store.SRPChallenge{
		ID: id, Subject: sess.user, Name: sess.name, Mnemonic: sess.mnemonic, State: sealed, Expires: sess.expires.Unix(),
	}, maxPendingSRP, time.Now().Unix())
	if errors.Is(err, store.ErrLimit) {
		return errBusy
	}
	return err
}

// takeSRP removes and returns an SRP challenge; each can be answered once.
// It returns nil when there is none or it cannot be read back, which the
// callers answer as a wrong password.
func (s *Server) takeSRP(ctx context.Context, id string) *srpSession {
	if id == "" {
		return nil
	}
	ctx, q, done := s.authQ(ctx)
	defer done()
	c, err := store.TakeSRPChallenge(ctx, q, id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("sign-in: read SRP challenge", "err", err)
		}
		return nil
	}
	plain, err := s.st.Open(store.SealSRPChallenge, id, c.State)
	var st srpState
	if err == nil {
		err = json.Unmarshal(plain, &st)
	}
	if err == nil && (st.Subject != c.Subject || st.Name != c.Name || st.Mnemonic != c.Mnemonic || st.Expires != c.Expires) {
		err = errors.New("the challenge's row does not match its sealed state")
	}
	var srv *srp.Server
	if err == nil {
		srv, err = srp.NewServerWithSecret(srpmod.Modulus(), st.Verifier, st.Secret, 2048)
	}
	if err == nil {
		// The same secret gives the same ephemeral the client was sent.
		_, err = srv.GenerateChallenge()
	}
	if err != nil {
		s.log.Error("sign-in: open SRP challenge", "err", err)
		return nil
	}
	return &srpSession{server: srv, user: c.Subject, name: c.Name, mnemonic: c.Mnemonic,
		expires: time.Unix(c.Expires, 0), secret: st.Secret, verifier: st.Verifier}
}

// loginFailKey names the counter a sign-in attempt counts against. Attempts
// on an existing account count against the account, whichever of its names,
// spellings or addresses was typed; others against the normalised name.
func loginFailKey(sess *srpSession, username string) string {
	if sess != nil && sess.user != "" {
		return "user:" + sess.user
	}
	return "name:" + strings.ToLower(strings.TrimSpace(username))
}

// The failed-attempt counters. Each key counts attempts in a window of
// loginFailWindow from its first one. When the database cannot be read or
// written they fail closed: a key counts as limited and an attempt is not
// let through.

func failWindow() int64 { return int64(loginFailWindow / time.Second) }

// blocked reports whether a key has used up its limit failed attempts.
func (s *Server) blocked(key string, limit int) bool {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	n, err := store.FailCount(ctx, q, key, time.Now().Unix(), failWindow())
	if err != nil {
		s.log.Error("sign-in: read failed attempts", "err", err)
		return true
	}
	return n >= limit
}

// failed records a failed attempt against a key whose limit is limit.
func (s *Server) failed(key string, _ int) {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	if err := store.FailAdd(ctx, q, key, time.Now().Unix(), failWindow()); err != nil {
		s.log.Error("sign-in: count failed attempt", "err", err)
	}
}

// reserve counts an attempt as failed before it is checked, unless key has
// used up its limit already: it reports false then, and counts nothing.
// Checking and counting are one step, so parallel attempts cannot all pass
// the check before any of them is counted; an attempt that could not be
// checked gives its reservation back (unreserve), and a correct one clears
// the key (succeeded).
func (s *Server) reserve(key string, limit int) bool {
	_, ok := s.reserveN(key, limit)
	return ok
}

// reserveN is reserve, with the count the attempt was counted as.
func (s *Server) reserveN(key string, limit int) (int, bool) {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	n, ok, err := store.FailReserve(ctx, q, key, limit, time.Now().Unix(), failWindow())
	if err != nil {
		s.log.Error("sign-in: count attempt", "err", err)
		return 0, false
	}
	return n, ok
}

// unreserve takes back a reservation of an attempt that was not checked.
func (s *Server) unreserve(key string) {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	if err := store.FailRelease(ctx, q, key); err != nil {
		s.log.Error("sign-in: give back attempt", "err", err)
	}
}

// succeeded clears the failed attempts of a key.
func (s *Server) succeeded(key string) {
	ctx, q, done := s.authQ(context.Background())
	defer done()
	if err := store.FailClear(ctx, q, key); err != nil {
		s.log.Error("sign-in: clear failed attempts", "err", err)
	}
}
