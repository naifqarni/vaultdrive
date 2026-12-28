package server_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/account"
	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
	"github.com/naifqarni/vaultdrive/internal/rts"
	"github.com/naifqarni/vaultdrive/internal/server"
	"github.com/naifqarni/vaultdrive/internal/store"
	"github.com/naifqarni/vaultdrive/internal/store/pgtest"
)

// lb is a round-robin load balancer over servers, as a real one in front of
// several vaultdrive servers would be: no sticky sessions, and a stopped
// server is taken out of rotation.
type lb struct {
	mu       sync.Mutex
	backends []*backend
	next     int
	hits     []string // which backend took each request, in order
}

type backend struct {
	name  string
	proxy *httputil.ReverseProxy
	up    atomic.Bool
}

func (l *lb) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	var b *backend
	for range l.backends {
		c := l.backends[l.next%len(l.backends)]
		l.next++
		if c.up.Load() {
			b = c
			break
		}
	}
	if b != nil {
		l.hits = append(l.hits, b.name)
	}
	l.mu.Unlock()
	if b == nil {
		http.Error(w, "no backend", http.StatusBadGateway)
		return
	}
	b.proxy.ServeHTTP(w, r)
}

func (l *lb) lastHits(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.hits[len(l.hits)-n:]...)
}

// twoServer is one server of the pair: its own data directory, database
// connections and background loops.
type twoServer struct {
	srv    *server.Server
	st     *store.Store
	hs     *httptest.Server
	conns  *trackedListener
	cancel context.CancelFunc
	done   sync.WaitGroup
	once   sync.Once
}

// trackedListener remembers every connection it accepts, so that stopping
// the server cuts them all, websockets included, as a crash would.
type trackedListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *trackedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

func (l *trackedListener) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		c.Close()
	}
}

// The whole multi-server set-up: two servers behind a round-robin load
// balancer, on one Postgres database and one S3-compatible block store.
// People sign in, upload, download, and edit a document and an office file
// together while their requests land on either server; then one server
// stops in the middle, and everything goes on through the other.
func TestTwoServersBehindLoadBalancer(t *testing.T) {
	dsn := pgtest.URL(t)
	var blocks blobstore.Store = blobtest.Store(t)
	if blocks == nil {
		blocks = blobtest.Fake(t) // VAULTDRIVE_TEST_S3 picks a real one
	}
	dirA, dirB := t.TempDir(), t.TempDir()
	start := func(dir string) *twoServer {
		st, err := store.OpenPostgres(dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir, Blocks: blocks}), st)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		hs := httptest.NewUnstartedServer(srv)
		tl := &trackedListener{Listener: hs.Listener}
		hs.Listener = tl
		hs.Start()
		ts := &twoServer{srv: srv, st: st, hs: hs, conns: tl, cancel: cancel}
		for _, run := range []func(context.Context){srv.RunCacheSync, srv.RunDocsSync, srv.RunOfficeSync} {
			ts.done.Add(1)
			go func() { defer ts.done.Done(); run(ctx) }()
		}
		t.Cleanup(func() { ts.stop() })
		for start := time.Now(); !srv.OfficeListening(); time.Sleep(5 * time.Millisecond) {
			if time.Since(start) > 10*time.Second {
				t.Fatal("the office listener did not start")
			}
		}
		return ts
	}
	a := start(dirA)
	// The second server gets the first one's keys, as docs/multiple-servers.md
	// says to: it refuses to start with others.
	for _, f := range []string{"secrets.key", "audit-signing.key"} {
		b, err := os.ReadFile(filepath.Join(dirA, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dirB, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := start(dirB)
	time.Sleep(300 * time.Millisecond) // both listeners up: a hello is not missed

	bal := &lb{}
	for name, s := range map[string]*twoServer{"a": a, "b": b} {
		u, _ := url.Parse(s.hs.URL)
		be := &backend{name: name, proxy: httputil.NewSingleHostReverseProxy(u)}
		be.up.Store(true)
		bal.backends = append(bal.backends, be)
	}
	front := httptest.NewServer(bal)
	t.Cleanup(front.Close)

	// Signing in: the SRP handshake's two requests land on different servers.
	if _, err := account.Create(a.st, account.Params{Name: "alice", Email: "alice@example.test", Password: []byte("correct horse"), MaxSpace: 64 << 20}); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, base: front.URL}
	if status, res := c.login("alice", "correct horse"); status != 200 {
		t.Fatalf("sign-in across two servers: %d %v", status, res)
	}
	if h := bal.lastHits(2); h[0] == h[1] {
		t.Fatalf("the handshake stayed on one server: %v", h)
	}
	v, root := c.bootstrap()

	// A file uploaded through one server downloads through either.
	file, rev, content := c.smallFile(v, root, "notes.txt")
	download := func() {
		t.Helper()
		blocksList := c.ok("GET", "/drive/v2/volumes/"+v+"/files/"+file+"/revisions/"+rev, nil)["Revision"].(J)["Blocks"].([]any)
		blk := blocksList[0].(J)
		status, data := c.storage("GET", blk["BareURL"].(string), blk["Token"].(string), nil)
		if status != 200 || !bytes.Equal(data, content) {
			t.Fatalf("download: %d, %d bytes", status, len(data))
		}
	}
	for range 4 {
		download()
	}

	// A document edited by two people, one on each server.
	doc := c.createDoc(v, root, 1)
	dp := "/docs/volumes/" + v + "/documents/" + doc
	// Requests alternate between the servers; one more request in between
	// puts the second editor on the other server.
	ed1 := connect(t, front.URL, token(t, c, dp, nil))
	ed1.joined(0)
	first := bal.lastHits(1)[0]
	c.ok("GET", "/core/v4/users", nil)
	ed2 := connect(t, front.URL, token(t, c, dp, nil))
	ed2.joined(0)
	if bal.lastHits(1)[0] == first {
		t.Fatalf("both editors on server %s", first)
	}
	for start := time.Now(); !a.srv.DocsShared(v, doc) || !b.srv.DocsShared(v, doc); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the two servers' rooms never found each other")
		}
	}
	upd, _ := newUpdate("alice@example.test")
	ed1.send(rts.MarshalClientUpdates([][]byte{upd}))
	if m := ed1.read(); m.Type != rts.ServerMessageAck {
		t.Fatalf("ack: %+v", m)
	}
	if m := ed2.read(); m.Type != rts.ServerRelayDocumentUpdates || !bytes.Equal(m.Updates[0], upd) {
		t.Fatalf("update across servers: %+v", m)
	}

	// An office file edited by two people, one on each server.
	sheet, _, _ := c.smallFile(v, root, "sheet.xlsx")
	tokO1, _ := officeToken(t, c, v, sheet)
	o1 := dialOffice(t, front.URL, "/drive/v2/office/ws", tokO1)
	o1.expect(J{"t": "welcome", "you": 1.0})
	o1Server := bal.lastHits(1)[0]
	c.ok("GET", "/core/v4/users", nil)
	tokO2, _ := officeToken(t, c, v, sheet)
	o2 := dialOffice(t, front.URL, "/drive/v2/office/ws", tokO2)
	o2.expect(J{"t": "welcome", "you": 2.0})
	if bal.lastHits(1)[0] == o1Server {
		t.Fatalf("both office editors on server %s", o1Server)
	}
	o1.expect(J{"t": "join"})
	o1.send(J{"t": "m", "d": "QUFB"})
	o1.expect(J{"t": "m", "seq": 1.0})
	o2.expect(J{"t": "m", "seq": 1.0, "d": "QUFB"})

	// Server A stops in the middle of all this: out of the balancer, its
	// connections cut, its loops ended.
	for _, be := range bal.backends {
		if be.name == "a" {
			be.up.Store(false)
		}
	}
	a.stop()

	// The session, made on either server, still works; so do downloads,
	// and signing in again.
	c.ok("GET", "/core/v4/users", nil)
	download()
	c2 := &client{t: t, base: front.URL}
	if status, res := c2.login("alice", "correct horse"); status != 200 {
		t.Fatalf("sign-in with one server left: %d %v", status, res)
	}

	// The document editor that was on A reconnects through the balancer,
	// lands on B, and gets the update that is not committed yet.
	re := connect(t, front.URL, token(t, c, dp, nil))
	re.joined(1)

	// The office editor on B sees A's editor leave once nobody has touched
	// it (the sweep, here at once instead of after 45 s).
	gone := 1.0
	if o1Server == "b" {
		gone = 2.0
	}
	if _, err := b.st.SystemQ("test").Exec(`UPDATE office_members SET seen=0 WHERE id=?`, int(gone)); err != nil {
		t.Fatal(err)
	}
	if err := b.srv.SweepOfficeRooms(); err != nil {
		t.Fatal(err)
	}
	survivor := o2
	if gone == 2.0 {
		survivor = o1
	}
	survivor.expect(J{"t": "leave", "id": gone})
	survivor.send(J{"t": "m", "d": "QkJC"})
	survivor.expect(J{"t": "m", "seq": 2.0})
}

func (s *twoServer) stop() {
	s.once.Do(func() {
		s.cancel()
		s.conns.cut()
		s.hs.Close()
		s.done.Wait()
	})
}
