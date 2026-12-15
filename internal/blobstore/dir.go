package blobstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Dir keeps blocks as files in a directory on the local disk, one file per
// block, spread over 256 subdirectories.
type Dir struct {
	root string
}

// NewDir returns a store in root, creating the directory if needed.
func NewDir(root string) (*Dir, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return &Dir{root: root}, nil
}

// Root returns the directory of the store.
func (d *Dir) Root() string { return d.root }

// Path returns the file that holds block id.
func (d *Dir) Path(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(d.root, hex.EncodeToString(sum[:1]), id)
}

func (d *Dir) Put(_ context.Context, id string, r io.Reader, _ int64) error {
	path := d.Path(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

type file struct {
	*os.File
	size int64
	mod  time.Time
}

func (f *file) Size() int64        { return f.size }
func (f *file) ModTime() time.Time { return f.mod }

func (d *Dir) Open(_ context.Context, id string) (Object, error) {
	f, err := os.Open(d.Path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &file{File: f, size: fi.Size(), mod: fi.ModTime()}, nil
}

func (d *Dir) Delete(_ context.Context, id string) error {
	if err := os.Remove(d.Path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Copy hard-links the block file, since block files are never changed in
// place, and copies the data where links are not possible.
func (d *Dir) Copy(_ context.Context, src, dst string) error {
	sp, dp := d.Path(src), d.Path(dst)
	if err := os.MkdirAll(filepath.Dir(dp), 0o700); err != nil {
		return err
	}
	if err := os.Link(sp, dp); err == nil {
		// The copy is a new block: the garbage collector must not take
		// it for an old stray (with the original's time) before its row
		// is committed.
		now := time.Now()
		return os.Chtimes(dp, now, now)
	}
	in, err := os.Open(sp)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotExist
	}
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dp)
	}
	return err
}

// List walks the directory. Files that are not where a block of their name
// would be (temporary uploads, anything an administrator put there) are
// not blocks and are skipped.
func (d *Dir) List(ctx context.Context, fn func(id string, modTime time.Time) error) error {
	err := filepath.WalkDir(d.root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if e.IsDir() || d.Path(e.Name()) != path {
			return nil
		}
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return fn(e.Name(), info.ModTime())
	})
	return err
}
