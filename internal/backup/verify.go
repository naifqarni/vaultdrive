package backup

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Verify checks the snapshot in dir without restoring it: every table's
// file and the block list match the manifest's checksums and row counts,
// and every block the rows name is in the block directory with the right
// size. With deep it also reads each block and compares its SHA-256 with
// the hash the client sent. A missing block the manifest records as
// deleted during the backup is reported but is not a failure. With keys,
// the server's secrets key, it checks the manifest's signature too; without,
// the report says it did not.
func Verify(ctx context.Context, dir string, deep bool, keys *store.SecretsKeys) (*Report, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	if keys != nil {
		if err := m.CheckSignature(keys); err != nil {
			return nil, err
		}
	}
	for _, t := range m.Tables {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := checkTable(dir, t); err != nil {
			return nil, err
		}
	}
	if m.Config != "" {
		sum, err := fileSHA256(filepath.Join(dir, m.Config))
		if err != nil {
			return nil, err
		}
		if sum != m.ConfigSHA256 {
			return nil, fmt.Errorf("%s does not match its manifest: the backup is damaged or was changed", m.Config)
		}
	}
	rep := &Report{Manifest: m, SchemaVersion: m.SchemaVersion, Tables: m.Rows(), Unsigned: keys == nil}
	blocks, err := readBlockList(dir, m)
	if err != nil {
		return nil, err
	}
	rep.Blocks = len(blocks)
	if int64(len(blocks)) != m.BlockCount {
		return rep, fmt.Errorf("the block list has %d blocks and the manifest says %d: the backup is damaged", len(blocks), m.BlockCount)
	}
	bdir, err := blobstore.NewDir(m.BlocksDir(dir))
	if err != nil {
		return nil, err
	}
	for _, b := range blocks {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		ok, err := checkBlock(bdir, b, deep)
		switch {
		case os.IsNotExist(err):
			rep.Missing = append(rep.Missing, b.ID)
		case err != nil:
			return rep, err
		case !ok:
			rep.Corrupt = append(rep.Corrupt, b.ID)
		}
	}
	if len(rep.Corrupt) > 0 {
		return rep, fmt.Errorf("%d blocks do not match their size or hash (first: %s)", len(rep.Corrupt), rep.Corrupt[0])
	}
	if u := unexpectedMissing(m, rep.Missing); len(u) > 0 {
		return rep, fmt.Errorf("%d blocks are not in %s (first: %s)", len(u), m.BlocksDir(dir), u[0])
	}
	return rep, nil
}

func checkBlock(d *blobstore.Dir, b block, deep bool) (bool, error) {
	path := d.Path(b.Key)
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if info.Size() != b.Size {
		return false, nil
	}
	if !deep || b.Hash == "" {
		return true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return base64.StdEncoding.EncodeToString(h.Sum(nil)) == b.Hash, nil
}

// referencedBlocks lists the stored blocks (storage keys, or IDs) the
// snapshot in dir needs.
func referencedBlocks(dir string, into map[string]bool) error {
	m, err := ReadManifest(dir)
	if err != nil {
		return err
	}
	blocks, err := readBlockList(dir, m)
	if err != nil {
		return err
	}
	for _, b := range blocks {
		into[b.Key] = true
	}
	return nil
}
