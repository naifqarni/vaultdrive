package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// backup writes a consistent copy of a data directory to another directory
// while the server keeps running. The database is copied first with VACUUM
// INTO, which reads one snapshot; the block files are copied after it. Blocks
// are written once under their id and never changed, so every block the
// snapshot refers to is already on disk, and a block that is deleted during
// the copy is simply skipped. Running it again into the same directory only
// copies new blocks.
func backup(args []string) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fset := flag.NewFlagSet("backup", flag.ExitOnError)
	fset.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fset.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	out := fset.String("out", "", "directory to write the backup to")
	fset.Parse(args)
	if *out == "" {
		return errors.New("backup: -out is required")
	}
	if envString("VAULTDRIVE_DB", "") != "" || envString("VAULTDRIVE_BLOCKS", "") != "" {
		return errors.New("backup: copies the SQLite database and block directory only; with Postgres or S3, back up those services (pg_dump, bucket replication); see docs/storage.md")
	}
	if _, err := os.Stat(filepath.Join(*data, "drive.db")); err != nil {
		return fmt.Errorf("backup: no database in %s: %w", *data, err)
	}
	if err := os.MkdirAll(*out, 0o700); err != nil {
		return err
	}
	st, err := openStore(*data, "")
	if err != nil {
		return err
	}
	defer st.Close()

	tmp := filepath.Join(*out, fmt.Sprintf(".drive.db.%d", time.Now().UnixNano()))
	if _, err := st.DB.Exec("VACUUM INTO ?", tmp); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("backup: copy database: %w", err)
	}
	// Remove a previous copy's WAL files before the rename, so they cannot be
	// replayed over the new snapshot.
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(filepath.Join(*out, "drive.db"+suffix))
	}
	if err := os.Rename(tmp, filepath.Join(*out, "drive.db")); err != nil {
		return err
	}

	copied, kept := 0, 0
	src := filepath.Join(*data, "blocks")
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // deleted while we walked
			}
			return err
		}
		rel, _ := filepath.Rel(src, path)
		dst := filepath.Join(*out, "blocks", rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		info, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // the file was deleted while we walked; skip it
		}
		if have, err := os.Stat(dst); err == nil && have.Size() == info.Size() {
			kept++
			return nil
		}
		ok, err := copyFile(path, dst)
		if ok {
			copied++
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("backup: copy blocks: %w", err)
	}
	fmt.Printf("backup written to %s (%d blocks copied, %d already there)\n", *out, copied, kept)
	return nil
}

// copyFile copies src to dst through a temporary file. It reports false
// without an error when src no longer exists.
func copyFile(src, dst string) (bool, error) {
	in, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".block-*")
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return false, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return false, err
	}
	return true, os.Rename(tmp.Name(), dst)
}
