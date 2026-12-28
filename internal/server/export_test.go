package server

import (
	"context"
	"crypto/rsa"
	"database/sql"
	"path/filepath"
	"time"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/officerelay"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// SetMaxPendingSRP lowers the cap on pending SRP challenges for a test and
// returns a function that restores it.
func SetMaxPendingSRP(n int) (restore func()) {
	old := maxPendingSRP
	maxPendingSRP = n
	return func() { maxPendingSRP = old }
}

// SetMaxBuckets lowers the cap on anonymous rate-limit buckets for the
// servers a test makes next, and returns a function that restores it.
func SetMaxBuckets(n int) (restore func()) {
	old := maxBuckets
	maxBuckets = n
	return func() { maxBuckets = old }
}

// AuditedRoutes lists the route patterns the audit log records.
func AuditedRoutes() []string {
	out := make([]string, 0, len(auditActions))
	for p := range auditActions {
		out = append(out, p)
	}
	return out
}

// ClientName exposes clientName to the tests.
var ClientName = clientName

// EnqueueMail stores a message in the mail outbox without sending it.
func (s *Server) EnqueueMail(ctx context.Context, kind, to, subject, body string) (int64, error) {
	return s.enqueueMail(ctx, kind, to, subject, body)
}

// AppendAuditAt adds an event to tenant's audit chain with the given time,
// as an event recorded then would have been.
func (s *Server) AppendAuditAt(tenant string, at int64, action string) error {
	return s.st.TxContext(context.Background(), func(tx *sql.Tx) error {
		return appendAuditTx(tx, auditRecord{tenant: tenant, at: at, action: action})
	})
}

// VerifyAuditChain checks tenant's audit chain.
func (s *Server) VerifyAuditChain(tenant string) (intact bool, firstSeq, lastSeq int64, problem string, err error) {
	r, err := s.verifyAuditChain(context.Background(), tenant, nil, 0)
	return r.Intact, r.FirstSeq, r.LastSeq, r.Problem, err
}

// CheckAudit checks tenant's audit chain as an administrator's check does,
// against extra checkpoints too.
func (s *Server) CheckAudit(tenant string, extra ...auditchain.Checkpoint) (intact bool, problems []string, err error) {
	r, err := s.verifyAuditChain(context.Background(), tenant, extra, 0)
	return r.Intact, r.Problems, err
}

// SyncCalendarSubscription syncs one subscribed calendar now.
func (s *Server) SyncCalendarSubscription(ctx context.Context, calendarID string) error {
	return s.syncCalendarSubscription(ctx, calendarID)
}

// OfficeHub exposes the office co-editing relay, for tests to shorten its
// timings before the first connection.
func (s *Server) OfficeHub() *officerelay.Hub { return s.office }

// DocsHub is the Docs real-time relay, for tests that shorten its rights checks.
func (s *Server) DocsHub() *rts.Hub { return s.rts }

// ActivityEmailBody is the body of an activity email to reader with no
// entries, for tests of its link.
func (s *Server) ActivityEmailBody(reader string) (string, error) {
	_, body, _, err := s.activityEmail(reader, nil, false)
	return body, err
}

// AuditKeyPath is where the server keeps its audit signing key, which a
// backup leaves out: the operator carries it to a restored server.
func (s *Server) AuditKeyPath() string { return filepath.Join(s.cfg.DataDir, auditKeyFile) }

func (s *Server) DataDir() string { return s.cfg.DataDir }

func (s *Server) SecretsKeyPath() string { return filepath.Join(s.cfg.DataDir, store.SecretsKeyFile) }

// SetCTLogListKey replaces Google's CT log list key for a test and returns a
// function that restores it.
func SetCTLogListKey(k *rsa.PublicKey) (restore func()) {
	old := googleCTLogListKey
	googleCTLogListKey = k
	return func() { googleCTLogListKey = old }
}

// FetchKTCTLogList runs one fetch of the CT log list, as RunKTCTLogList
// does, and reloads the stored one.
func (s *Server) FetchKTCTLogList(ctx context.Context) error {
	if _, err := s.fetchKTCTList(ctx); err != nil {
		return err
	}
	return s.loadKTCTList(ctx)
}

// ReloadKTCTLogList reloads the stored CT log list.
func (s *Server) ReloadKTCTLogList(ctx context.Context) error { return s.loadKTCTList(ctx) }

// KTCTStatus is what the operator panel shows of the CT log list.
func (s *Server) KTCTStatus() map[string]any { return s.ktCTStatus() }

// SeedNetworkCache puts an empty allow-list for tenant in the server's
// cache, and NetworkCached says whether one is there (cache_sync_test.go).
func (s *Server) SeedNetworkCache(tenant string) {
	s.networks.mu.Lock()
	if s.networks.policies == nil {
		s.networks.policies = map[string]networkCacheEntry{}
	}
	s.networks.policies[tenant] = networkCacheEntry{loaded: time.Now()}
	s.networks.mu.Unlock()
}

func (s *Server) NetworkCached(tenant string) bool {
	s.networks.mu.Lock()
	defer s.networks.mu.Unlock()
	_, ok := s.networks.policies[tenant]
	return ok
}

// ForgetNetworkPolicy is forgetNetworkPolicy, as an admin's change runs it.
func (s *Server) ForgetNetworkPolicy(tenant string) { s.forgetNetworkPolicy(tenant) }

// DocsShared reports whether this server's live-editing room for the
// document knows another server has one too.
func (s *Server) DocsShared(volumeID, linkID string) bool {
	return s.rts.Shared(rts.Doc{VolumeID: volumeID, LinkID: linkID})
}

// SetSharedCommitGrace changes how old updates must be before a commit folds
// them while another server edits the document too, and returns a function
// that restores it.
func SetSharedCommitGrace(seconds int64) (restore func()) {
	old := sharedCommitGrace
	sharedCommitGrace = seconds
	return func() { sharedCommitGrace = old }
}

// CommitDocUpTo commits a document's pending updates created at or before
// young, as a commit does while another server edits it too.
func (s *Server) CommitDocUpTo(volumeID, linkID string, young int64) (string, int, error) {
	return docsBackend{s}.commitUpTo(rts.Doc{VolumeID: volumeID, LinkID: linkID}, young)
}

// OfficeListening reports whether the office rooms' listener is up.
func (s *Server) OfficeListening() bool { return s.officeRooms.listening.Load() }

// SweepOfficeRooms runs one sweep of the office rooms.
func (s *Server) SweepOfficeRooms() error { return s.officeRooms.sweep() }

// SetOfficeTouchInterval sets how often the office relay touches its
// connections; set it before the first connection.
func (s *Server) SetOfficeTouchInterval(d time.Duration) { s.office.TouchInterval = d }
