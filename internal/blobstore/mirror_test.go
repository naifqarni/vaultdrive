package blobstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
)

func newDir(t *testing.T) *blobstore.Dir {
	t.Helper()
	d, err := blobstore.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// mirrorPair is a mirror of two local directories behind fault switches.
func mirrorPair(t *testing.T, degraded bool) (*blobstore.Mirror, *blobtest.Faulty, *blobtest.Faulty) {
	a, b := blobtest.NewFaulty(newDir(t)), blobtest.NewFaulty(newDir(t))
	return blobstore.NewMirror(a, b, blobstore.MirrorOptions{DegradedWrites: degraded}), a, b
}

func put(t *testing.T, s blobstore.Store, id string, data []byte) error {
	t.Helper()
	return s.Put(context.Background(), id, bytes.NewReader(data), int64(len(data)))
}

func readAll(t *testing.T, s blobstore.Store, id string) ([]byte, error) {
	t.Helper()
	o, err := s.Open(context.Background(), id)
	if err != nil {
		return nil, err
	}
	defer o.Close()
	return io.ReadAll(o)
}

func has(t *testing.T, s blobstore.Store, id string) bool {
	t.Helper()
	o, err := s.Open(context.Background(), id)
	if errors.Is(err, blobstore.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	o.Close()
	return true
}

// The mirror behaves as any store does, on every pairing of backends.
func TestMirrorContract(t *testing.T) {
	t.Run("dir+dir", func(t *testing.T) {
		testStore(t, blobstore.NewMirror(newDir(t), newDir(t), blobstore.MirrorOptions{}))
	})
	t.Run("dir+s3", func(t *testing.T) {
		testStore(t, blobstore.NewMirror(newDir(t), blobtest.Fake(t), blobstore.MirrorOptions{}))
	})
	t.Run("s3+dir", func(t *testing.T) {
		testStore(t, blobstore.NewMirror(blobtest.Fake(t), newDir(t), blobstore.MirrorOptions{}))
	})
}

func TestMirrorWritesBoth(t *testing.T) {
	m, a, b := mirrorPair(t, false)
	data := []byte("encrypted block")
	if err := put(t, m, "x", data); err != nil {
		t.Fatal(err)
	}
	for _, s := range []blobstore.Store{a, b} {
		if got, err := readAll(t, s, "x"); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("copy: %q %v", got, err)
		}
	}
	// A reader that cannot read at an offset is read into memory once.
	if err := m.Put(context.Background(), "y", io.MultiReader(strings.NewReader("ab"), strings.NewReader("cd")), 4); err != nil {
		t.Fatal(err)
	}
	if got, _ := readAll(t, b, "y"); string(got) != "abcd" {
		t.Fatalf("streamed copy: %q", got)
	}
	if err := m.Put(context.Background(), "z", strings.NewReader("short"), 9); err == nil {
		t.Fatal("a short reader was stored")
	}
	// A reader part-way through is stored from where it is.
	r := bytes.NewReader([]byte("skip-rest"))
	r.Seek(5, io.SeekStart)
	if err := m.Put(context.Background(), "w", r, 4); err != nil {
		t.Fatal(err)
	}
	if got, _ := readAll(t, b, "w"); string(got) != "rest" {
		t.Fatalf("offset copy: %q", got)
	}
	// Copies and deletes reach both.
	if err := m.Copy(context.Background(), "x", "x2"); err != nil {
		t.Fatal(err)
	}
	if !has(t, a, "x2") || !has(t, b, "x2") {
		t.Fatal("copy did not reach both stores")
	}
	if err := m.Delete(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if has(t, a, "x") || has(t, b, "x") {
		t.Fatal("delete did not reach both stores")
	}
}

// By default a write that one store refuses fails, so a stored block
// always has two copies.
func TestMirrorStrictWrites(t *testing.T) {
	for side := range 2 {
		m, a, b := mirrorPair(t, false)
		down := []*blobtest.Faulty{a, b}[side]
		down.FailWrites.Store(true)
		if err := put(t, m, "x", []byte("data")); !errors.Is(err, blobtest.ErrInjected) {
			t.Fatalf("side %d: put: %v", side, err)
		}
		down.FailWrites.Store(false)
		put(t, m, "x", []byte("data"))
		down.FailWrites.Store(true)
		if err := m.Copy(context.Background(), "x", "y"); !errors.Is(err, blobtest.ErrInjected) {
			t.Fatalf("side %d: copy: %v", side, err)
		}
		if err := m.Delete(context.Background(), "x"); !errors.Is(err, blobtest.ErrInjected) {
			t.Fatalf("side %d: delete: %v", side, err)
		}
		if st := m.Stats()[side]; st.WriteErrors != 3 {
			t.Fatalf("side %d: stats %+v", side, st)
		}
		if st := m.Stats()[1-side]; st.WriteErrors != 0 {
			t.Fatalf("side %d: other side's stats %+v", side, st)
		}
	}
	// Both down: an error naming both.
	m, a, b := mirrorPair(t, true)
	a.FailWrites.Store(true)
	b.FailWrites.Store(true)
	if err := put(t, m, "x", []byte("d")); err == nil {
		t.Fatal("put with both stores down succeeded")
	}
}

// With degraded writes, uploads go on while one store is down.
func TestMirrorDegradedWrites(t *testing.T) {
	m, a, b := mirrorPair(t, true)
	b.Down(true)
	if err := put(t, m, "x", []byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := m.Copy(context.Background(), "x", "y"); err != nil {
		t.Fatal(err)
	}
	if got, err := readAll(t, m, "y"); err != nil || string(got) != "data" {
		t.Fatalf("read with the secondary down: %q %v", got, err)
	}
	b.Down(false)
	if has(t, b, "x") {
		t.Fatal("the store that was down has the block")
	}
	// The listing fails closed while a store is down, so the garbage
	// collector never decides from half the picture.
	b.FailList.Store(true)
	if err := m.List(context.Background(), func(string, time.Time) error { return nil }); err == nil {
		t.Fatal("list with a store down succeeded")
	}
	b.FailList.Store(false)
	a.FailWrites.Store(true)
	if err := m.Delete(context.Background(), "y"); err != nil {
		t.Fatal(err)
	}
	if st := m.Stats(); st[1].WriteErrors != 2 || st[0].WriteErrors != 1 {
		t.Fatalf("stats %+v", st)
	}
}

func TestMirrorReadFallback(t *testing.T) {
	m, a, b := mirrorPair(t, false)
	data := bytes.Repeat([]byte("0123456789"), 10000)
	put(t, m, "x", data)

	// The primary is down: the secondary serves.
	a.FailOpen.Store(true)
	if got, err := readAll(t, m, "x"); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("primary down: %v", err)
	}
	// Both down: an error, not "does not exist".
	b.FailOpen.Store(true)
	if _, err := m.Open(context.Background(), "x"); err == nil || errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("both down: %v", err)
	}
	// One lacks the block and the other is down: still not "does not exist".
	a.FailOpen.Store(false)
	if _, err := m.Open(context.Background(), "nothing"); err == nil || errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("missing and down: %v", err)
	}
	b.FailOpen.Store(false)
	if _, err := m.Open(context.Background(), "nothing"); !errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("missing from both: %v", err)
	}

	// The primary lost the block: the secondary serves.
	a.Delete(context.Background(), "x")
	if got, err := readAll(t, m, "x"); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("missing from the primary: %v", err)
	}
	if st := m.Stats()[0]; st.ReadFallbacks != 2 || st.Missing != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// A read that breaks part-way through goes on from the other store, and
// range reads (Seek, as http.ServeContent does) keep working.
func TestMirrorReadFailsMidway(t *testing.T) {
	m, a, b := mirrorPair(t, false)
	data := bytes.Repeat([]byte("abcdefghij"), 5000)
	put(t, m, "x", data)
	a.FailReadAfter.Store(12345)
	got, err := readAll(t, m, "x")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read across the failure: %d bytes, %v", len(got), err)
	}
	// After a seek too.
	o, err := m.Open(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	o.Seek(20000, io.SeekStart)
	rest, err := io.ReadAll(o)
	o.Close()
	if err != nil || !bytes.Equal(rest, data[20000:]) {
		t.Fatalf("seek then read: %d bytes, %v", len(rest), err)
	}
	// Both break: the error comes through.
	b.FailReadAfter.Store(30000)
	if _, err := readAll(t, m, "x"); !errors.Is(err, blobtest.ErrInjected) {
		t.Fatalf("both broken: %v", err)
	}
	// A copy of another size is not used to go on.
	b.FailReadAfter.Store(0)
	put(t, b, "x", data[:100])
	if _, err := readAll(t, m, "x"); !errors.Is(err, blobtest.ErrInjected) {
		t.Fatalf("fell back to a copy of another size: %v", err)
	}
}

// Copy gives a store that lacks the source the data from the other.
func TestMirrorCopyRepairsMissingSource(t *testing.T) {
	m, a, b := mirrorPair(t, false)
	put(t, m, "x", []byte("data"))
	a.Delete(context.Background(), "x")
	if err := m.Copy(context.Background(), "x", "y"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []blobstore.Store{a, b} {
		if got, _ := readAll(t, s, "y"); string(got) != "data" {
			t.Fatalf("copy: %q", got)
		}
	}
	if err := m.Copy(context.Background(), "nothing", "z"); !errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("copy of a missing block: %v", err)
	}
	// Missing from one store and the other down: not "does not exist".
	b.FailWrites.Store(true)
	if err := m.Copy(context.Background(), "nothing", "z"); err == nil || errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("copy, missing and down: %v", err)
	}
}

func TestMirrorListUnion(t *testing.T) {
	a, b := newDir(t), newDir(t)
	m := blobstore.NewMirror(a, b, blobstore.MirrorOptions{})
	put(t, a, "only-a", []byte("1"))
	put(t, b, "only-b", []byte("2"))
	put(t, m, "both", []byte("3"))
	old := time.Now().Add(-3 * time.Hour)
	os.Chtimes(a.Path("both"), old, old)
	seen := map[string]time.Time{}
	err := m.List(context.Background(), func(id string, mod time.Time) error {
		if _, dup := seen[id]; dup {
			t.Errorf("%s listed twice", id)
		}
		seen[id] = mod
		return nil
	})
	if err != nil || len(seen) != 3 {
		t.Fatalf("list: %v %v", seen, err)
	}
	if time.Since(seen["both"]) > time.Hour {
		t.Fatal("a block in both stores got the older modification time")
	}
	stop := errors.New("stop")
	for _, after := range []int{1, 3} {
		n := 0
		err := m.List(context.Background(), func(string, time.Time) error {
			if n++; n == after {
				return stop
			}
			return nil
		})
		if !errors.Is(err, stop) || n != after {
			t.Fatalf("stop after %d: %v after %d", after, err, n)
		}
	}
}

func sum(b []byte) []byte { s := sha256.Sum256(b); return s[:] }

func TestMirrorRepair(t *testing.T) {
	ctx := context.Background()
	good := []byte("the real block")
	bad := []byte("a corrupted one")
	repair := func(m *blobstore.Mirror, id string, want []byte, opt blobstore.RepairOptions) blobstore.RepairResult {
		t.Helper()
		inv, err := m.Inventory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		res, err := m.Repair(ctx, id, [2]bool{inv[0][id], inv[1][id]}, want, opt)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	t.Run("missing copy", func(t *testing.T) {
		for side := range 2 {
			m, a, b := mirrorPair(t, false)
			stores := []*blobtest.Faulty{a, b}
			put(t, stores[1-side], "x", good)
			if res := repair(m, "x", sum(good), blobstore.RepairOptions{DryRun: true}); res != blobstore.RepairCopied || has(t, stores[side], "x") {
				t.Fatalf("dry run: %v", res)
			}
			if res := repair(m, "x", sum(good), blobstore.RepairOptions{}); res != blobstore.RepairCopied {
				t.Fatalf("repair: %v", res)
			}
			if got, _ := readAll(t, stores[side], "x"); !bytes.Equal(got, good) {
				t.Fatalf("repaired copy: %q", got)
			}
			if res := repair(m, "x", sum(good), blobstore.RepairOptions{Verify: true}); res != blobstore.RepairOK {
				t.Fatalf("after repair: %v", res)
			}
		}
	})
	t.Run("corrupt copy", func(t *testing.T) {
		m, a, b := mirrorPair(t, false)
		put(t, a, "x", bad)
		put(t, b, "x", good)
		// Without Verify a present copy is trusted.
		if res := repair(m, "x", sum(good), blobstore.RepairOptions{}); res != blobstore.RepairOK {
			t.Fatalf("no verify: %v", res)
		}
		if res := repair(m, "x", sum(good), blobstore.RepairOptions{Verify: true}); res != blobstore.RepairCopied {
			t.Fatalf("verify: %v", res)
		}
		if got, _ := readAll(t, a, "x"); !bytes.Equal(got, good) {
			t.Fatalf("corrupt copy not replaced: %q", got)
		}
	})
	t.Run("only copy corrupt", func(t *testing.T) {
		m, a, b := mirrorPair(t, false)
		put(t, a, "x", bad)
		// The corrupt copy is never spread to the other store.
		if res := repair(m, "x", sum(good), blobstore.RepairOptions{}); res != blobstore.RepairLost || has(t, b, "x") {
			t.Fatalf("no verify: %v", res)
		}
		if res := repair(m, "x", sum(good), blobstore.RepairOptions{Verify: true}); res != blobstore.RepairLost || has(t, b, "x") {
			t.Fatalf("verify: %v", res)
		}
	})
	t.Run("conflict without hash", func(t *testing.T) {
		m, a, b := mirrorPair(t, false)
		put(t, a, "x", bad)
		put(t, b, "x", good)
		if res := repair(m, "x", nil, blobstore.RepairOptions{Verify: true}); res != blobstore.RepairConflict {
			t.Fatalf("verify: %v", res)
		}
		if got, _ := readAll(t, a, "x"); !bytes.Equal(got, bad) {
			t.Fatal("a conflict changed a copy")
		}
	})
	t.Run("lost and gone", func(t *testing.T) {
		m, a, _ := mirrorPair(t, false)
		if res := repair(m, "x", nil, blobstore.RepairOptions{}); res != blobstore.RepairLost {
			t.Fatalf("lost: %v", res)
		}
		// Present when listed, deleted before the repair.
		put(t, a, "y", good)
		inv, _ := m.Inventory(ctx)
		a.Delete(ctx, "y")
		for _, verify := range []bool{false, true} {
			res, err := m.Repair(ctx, "y", [2]bool{inv[0]["y"], inv[1]["y"]}, nil, blobstore.RepairOptions{Verify: verify})
			if err != nil || res != blobstore.RepairGone {
				t.Fatalf("gone (verify %v): %v %v", verify, res, err)
			}
		}
		// Written after the inventory: checked again, not called lost.
		inv, _ = m.Inventory(ctx)
		put(t, m, "z", good)
		res, err := m.Repair(ctx, "z", [2]bool{inv[0]["z"], inv[1]["z"]}, sum(good), blobstore.RepairOptions{})
		if err != nil || res != blobstore.RepairOK {
			t.Fatalf("late block: %v %v", res, err)
		}
	})
	t.Run("store down", func(t *testing.T) {
		m, a, b := mirrorPair(t, false)
		put(t, a, "x", good)
		b.FailOpen.Store(true)
		if _, err := m.Repair(ctx, "x", [2]bool{true, false}, nil, blobstore.RepairOptions{}); err == nil {
			t.Fatal("repair with a store down succeeded")
		}
		b.FailOpen.Store(false)
		b.FailWrites.Store(true)
		if _, err := m.Repair(ctx, "x", [2]bool{true, false}, nil, blobstore.RepairOptions{}); err == nil {
			t.Fatal("repair that could not write succeeded")
		}
	})
}

// A store that stops answering (rather than failing) holds neither
// uploads nor downloads beyond the timeouts.
func TestMirrorHungStore(t *testing.T) {
	data := []byte("block")
	for side := range 2 {
		a, b := blobtest.NewFaulty(newDir(t)), blobtest.NewFaulty(newDir(t))
		m := blobstore.NewMirror(a, b, blobstore.MirrorOptions{DegradedWrites: true,
			WriteTimeout: 50 * time.Millisecond, OpenTimeout: 20 * time.Millisecond})
		put(t, m, "x", data)
		hung := []*blobtest.Faulty{a, b}[side]
		hung.Hang.Store(true)
		start := time.Now()
		if err := put(t, m, "y", data); err != nil {
			t.Fatal(err)
		}
		if got, err := readAll(t, m, "x"); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("read with a hung store: %q %v", got, err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("a hung store held requests for %v", d)
		}
		hung.Hang.Store(false)
	}
	a, b := blobtest.NewFaulty(newDir(t)), blobtest.NewFaulty(newDir(t))
	m := blobstore.NewMirror(a, b, blobstore.MirrorOptions{DegradedWrites: true,
		WriteTimeout: 50 * time.Millisecond, OpenTimeout: 20 * time.Millisecond})
	put(t, m, "x", data)
	// The open timeout only adds the secondary: a block missing there is
	// still served by a slow primary.
	b.Delete(context.Background(), "x")
	a.Hang.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := m.Open(ctx, "x"); err == nil || errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("hung primary and missing secondary: %v", err)
	}
	a.Hang.Store(false)
	// Strict mode reports the hung store.
	strict := blobstore.NewMirror(a, b, blobstore.MirrorOptions{WriteTimeout: 20 * time.Millisecond})
	b.Hang.Store(true)
	if err := put(t, strict, "z", data); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("strict put with a hung store: %v", err)
	}
}

// A store that ignores its context (a local disk that hangs) costs one
// timeout, and is then passed over for a while.
func TestMirrorStuckStore(t *testing.T) {
	a, b := blobtest.NewFaulty(newDir(t)), blobtest.NewFaulty(newDir(t))
	// The timeouts bound the healthy store b as well: 20 ms was too little for
	// b's own write on a busy CI runner ("secondary store: context deadline
	// exceeded"). 250 ms still leaves the stuck store's cost far below the
	// limits checked here.
	m := blobstore.NewMirror(a, b, blobstore.MirrorOptions{DegradedWrites: true,
		WriteTimeout: 250 * time.Millisecond, OpenTimeout: 250 * time.Millisecond})
	data := []byte("block")
	put(t, m, "x", data)
	a.Stick()
	defer func() {
		a.Unstick()
		time.Sleep(100 * time.Millisecond) // let the released calls finish before the directory goes
	}()
	start := time.Now()
	if err := put(t, m, "y", data); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("waited %v for a stuck store", d)
	}
	// Passed over now: no waiting at all.
	start = time.Now()
	for range 20 {
		if got, err := readAll(t, m, "x"); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("read: %q %v", got, err)
		}
		if err := put(t, m, "z", data); err != nil {
			t.Fatal(err)
		}
	}
	// Were the stuck store still asked, each read would wait the 250 ms open
	// timeout and each write the 1.25 s write limit: at least 5 s for these
	// 20 rounds. 4 s catches that and leaves room for b's own fsyncs on a
	// busy CI runner, which took 1.6 s once (1 s was too tight).
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("a passed-over store still cost %v", d)
	}
	// Strict mode fails fast while the store is passed over.
	strict := blobstore.NewMirror(a, b, blobstore.MirrorOptions{WriteTimeout: 20 * time.Millisecond})
	if err := put(t, strict, "w", data); err == nil {
		t.Fatal("strict put with a stuck store succeeded")
	}
	if err := put(t, strict, "w", data); err == nil {
		t.Fatal("strict put with a passed-over store succeeded")
	}
	// A cancelled read returns at once.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := strict.Open(ctx, "x"); err == nil {
		t.Fatal("cancelled open succeeded")
	}
}

// Many uploads and downloads at once, for the race detector.
func TestMirrorConcurrent(t *testing.T) {
	m, a, _ := mirrorPair(t, false)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprintf("b%d", i)
			data := bytes.Repeat([]byte{byte(i)}, 1000+i)
			if err := put(t, m, id, data); err != nil {
				t.Error(err)
				return
			}
			if i%2 == 0 {
				a.FailReadAfter.Store(int64(100 + i))
			}
			if got, err := readAll(t, m, id); err != nil || !bytes.Equal(got, data) {
				t.Errorf("%s: %v", id, err)
			}
		}()
	}
	wg.Wait()
}

func TestOpenMirrored(t *testing.T) {
	dir := t.TempDir()
	s, err := blobstore.OpenMirrored("", "", dir, blobstore.MirrorOptions{})
	if _, ok := s.(*blobstore.Dir); err != nil || !ok {
		t.Fatalf("no mirror: %T %v", s, err)
	}
	s, err = blobstore.OpenMirrored("", filepath.Join(dir, "mirror"), dir, blobstore.MirrorOptions{})
	if _, ok := s.(*blobstore.Mirror); err != nil || !ok {
		t.Fatalf("mirror: %T %v", s, err)
	}
	// The same place twice is no mirror, through a symbolic link too.
	os.MkdirAll(filepath.Join(dir, "real"), 0o700)
	os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link"))
	for _, pair := range [][2]string{
		{"", filepath.Join(dir, "blocks")},
		{"", "file://" + dir + "/blocks/"},
		{dir + "/x", dir + "/./x"},
		{dir + "/real", dir + "/link"},
	} {
		if _, err := blobstore.OpenMirrored(pair[0], pair[1], dir, blobstore.MirrorOptions{}); err == nil {
			t.Errorf("%q and %q: no error", pair[0], pair[1])
		}
	}
	if _, err := blobstore.OpenMirrored("", "ftp://x/y", dir, blobstore.MirrorOptions{}); err == nil {
		t.Error("bad mirror spec: no error")
	}
}

// The mirror's S3 credentials come from their own variables, never from the
// first store's.
func TestMirrorS3Credentials(t *testing.T) {
	t.Setenv("VAULTDRIVE_S3_ACCESS_KEY_ID", "first-key")
	t.Setenv("VAULTDRIVE_S3_SECRET_ACCESS_KEY", "first-secret")
	t.Setenv("VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID", "")
	t.Setenv("VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY", "")
	u, _ := url.Parse("s3://bucket/p")
	cfg, err := blobstore.ParseS3URL(u)
	if err != nil || cfg.AccessKey != "first-key" {
		t.Fatalf("first store: %+v %v", cfg, err)
	}
	// Without its own keys the mirror is refused, rather than falling
	// back to the first store's or to the AWS sources.
	t.Setenv("AWS_ACCESS_KEY_ID", "aws-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
	if _, err := blobstore.ParseMirrorS3URL(u); err == nil || !strings.Contains(err.Error(), "VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID") {
		t.Fatalf("mirror without its own keys: %v", err)
	}
	t.Setenv("VAULTDRIVE_S3_MIRROR_ACCESS_KEY_ID", "second-key")
	t.Setenv("VAULTDRIVE_S3_MIRROR_SECRET_ACCESS_KEY", "second-secret")
	cfg, _ = blobstore.ParseMirrorS3URL(u)
	if cfg.AccessKey != "second-key" || cfg.SecretKey != "second-secret" {
		t.Fatalf("mirror keys: %+v", cfg)
	}
	u, _ = url.Parse("s3://k:s@bucket/p")
	if _, err := blobstore.ParseMirrorS3URL(u); err == nil || !strings.Contains(err.Error(), "VAULTDRIVE_S3_MIRROR_") {
		t.Fatalf("credentials in the URL: %v", err)
	}
}
