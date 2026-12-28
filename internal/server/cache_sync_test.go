package server_test

import (
	"context"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/server"
)

// A setting changed on one server drops the other servers' copies at once,
// not after their TTL.
func TestCacheDropReachesOtherServers(t *testing.T) {
	dir := t.TempDir()
	st := openTestStore(t, dir)
	newSrv := func() *server.Server {
		srv, err := server.New(testConfig(t, server.Config{DataDir: dir}), st)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	a, b := newSrv(), newSrv()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.RunCacheSync(ctx)
	// Until b listens, a message could be missed; its first connection
	// drops everything, so seed after that.
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.SeedNetworkCache("t1")
		a.ForgetNetworkPolicy("t1")
		time.Sleep(50 * time.Millisecond)
		if !b.NetworkCached("t1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the other server kept its copy")
		}
	}
	// And once listening, a single change is enough.
	b.SeedNetworkCache("t2")
	a.ForgetNetworkPolicy("t2")
	for start := time.Now(); b.NetworkCached("t2"); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 3*time.Second {
			t.Fatal("the other server kept its copy of t2")
		}
	}
}
