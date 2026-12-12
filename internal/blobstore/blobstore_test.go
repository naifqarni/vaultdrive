package blobstore_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/blobstore/blobtest"
)

// testStore checks the behaviour the server relies on from every store.
func testStore(t *testing.T, s blobstore.Store) {
	ctx := context.Background()
	if _, err := s.Open(ctx, "missing"); !errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("open missing block: %v", err)
	}
	if err := s.Delete(ctx, "missing"); err != nil {
		t.Fatalf("delete missing block: %v", err)
	}
	if err := s.Copy(ctx, "missing", "other"); !errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("copy missing block: %v", err)
	}

	data := bytes.Repeat([]byte("0123456789abcdef"), 4096+3)
	if err := s.Put(ctx, "a", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	read := func(id string) []byte {
		t.Helper()
		o, err := s.Open(ctx, id)
		if err != nil {
			t.Fatalf("open %s: %v", id, err)
		}
		defer o.Close()
		if o.Size() != int64(len(data)) {
			t.Fatalf("size %d, want %d", o.Size(), len(data))
		}
		if o.ModTime().IsZero() {
			t.Fatal("no modification time")
		}
		// Range reads go through Seek (http.ServeContent).
		if _, err := o.Seek(10, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		head := make([]byte, 6)
		if _, err := io.ReadFull(o, head); err != nil || !bytes.Equal(head, data[10:16]) {
			t.Fatalf("seek and read: %q %v", head, err)
		}
		if _, err := o.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(o)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Equal(read("a"), data) {
		t.Fatal("read back different data")
	}

	// A retry replaces the data.
	data = bytes.Repeat([]byte("fedcba9876543210"), 100)
	if err := s.Put(ctx, "a", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read("a"), data) {
		t.Fatal("rewrite not visible")
	}

	if err := s.Copy(ctx, "a", "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(ctx, "a"); !errors.Is(err, blobstore.ErrNotExist) {
		t.Fatalf("open deleted block: %v", err)
	}
	if !bytes.Equal(read("b"), data) {
		t.Fatal("copy lost its data when the original was deleted")
	}

	if err := s.Put(ctx, "c", bytes.NewReader(data[:5]), 5); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	err := s.List(ctx, func(id string, mod time.Time) error {
		if mod.IsZero() || time.Since(mod) > time.Hour {
			t.Errorf("%s: modification time %v", id, mod)
		}
		seen[id] = true
		return nil
	})
	if err != nil || len(seen) != 2 || !seen["b"] || !seen["c"] {
		t.Fatalf("list: %v %v", seen, err)
	}
	stop := errors.New("stop")
	n := 0
	if err := s.List(ctx, func(string, time.Time) error { n++; return stop }); !errors.Is(err, stop) || n != 1 {
		t.Fatalf("list did not stop: %v after %d", err, n)
	}
}

func TestDir(t *testing.T) {
	s, err := blobstore.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Files that are not blocks are not listed.
	os.WriteFile(filepath.Join(s.Root(), "README"), []byte("x"), 0o600)
	os.MkdirAll(filepath.Join(s.Root(), "00"), 0o700)
	os.WriteFile(filepath.Join(s.Root(), "00", "upload-123"), []byte("x"), 0o600)
	testStore(t, s)
}

// A copy is a new block: it does not inherit the original's age, or the
// garbage collector could take it for an old stray before its row commits.
func TestDirCopyIsFresh(t *testing.T) {
	s, err := blobstore.NewDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s.Put(ctx, "a", bytes.NewReader([]byte("x")), 1)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(s.Path("a"), old, old)
	if err := s.Copy(ctx, "a", "b"); err != nil {
		t.Fatal(err)
	}
	o, err := s.Open(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if time.Since(o.ModTime()) > time.Hour {
		t.Fatalf("copy has the original's time %v", o.ModTime())
	}
}

func TestS3Fake(t *testing.T) { testStore(t, blobtest.Fake(t)) }

// TestS3 runs against the service in VAULTDRIVE_TEST_S3, when it names one.
func TestS3(t *testing.T) {
	s := blobtest.Store(t)
	if s == nil {
		t.Skip("VAULTDRIVE_TEST_S3 is not set")
	}
	testStore(t, s)
}

func TestOpenSpec(t *testing.T) {
	dir := t.TempDir()
	for _, spec := range []string{"", dir + "/x", "file://" + dir + "/y"} {
		if _, err := blobstore.Open(spec, dir); err != nil {
			t.Errorf("%q: %v", spec, err)
		}
	}
	for _, spec := range []string{"s3:///nobucket", "s3://u:p@bucket/", "ftp://host/x"} {
		if _, err := blobstore.Open(spec, dir); err == nil {
			t.Errorf("%q: no error", spec)
		}
	}
}
