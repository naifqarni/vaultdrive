package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// BenchmarkStraySweep is the collector's sweep for stray block files over a
// store of 5,000 blocks that rows know (go test -run '^$' -bench StraySweep
// ./internal/server/). With one query per listed file it took three times
// as long (125 ms against 41 ms on a 4-core Xeon).
func BenchmarkStraySweep(b *testing.B) {
	dir := b.TempDir()
	st, err := store.OpenURL("", dir)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	blocks, err := blobstore.NewDir(dir + "/blocks")
	if err != nil {
		b.Fatal(err)
	}
	s := &Server{st: st, blocks: blocks}
	const n = 5000
	for i := range n {
		id := fmt.Sprintf("block-%05d", i)
		if _, err := st.SystemQ("bench").Exec(`INSERT INTO blocks(id,revision_id,volume_id,kind,idx,uploaded) VALUES(?,'r','v',0,?,1)`, id, i); err != nil {
			b.Fatal(err)
		}
		if err := blocks.Put(context.Background(), id, strings.NewReader("x"), 1); err != nil {
			b.Fatal(err)
		}
	}
	cutoff := time.Now().Add(time.Hour) // every file is old enough
	b.ResetTimer()
	for b.Loop() {
		if removed, err := s.removeStrayFiles(cutoff); err != nil || removed != 0 {
			b.Fatal(removed, err)
		}
	}
}
