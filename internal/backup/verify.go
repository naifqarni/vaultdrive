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
)

// Verify checks the snapshot in dir without restoring it: the database
// matches the manifest's checksum and passes SQLite's integrity check, and
// every block its rows name is in the block directory with the right size.
// With deep it also reads each block and compares its SHA-256 with the hash
// the client sent. A missing block the manifest records as deleted during
// the backup is reported but is not a failure.
func Verify(ctx context.Context, dir string, deep bool) (*Report, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, DBName)
	sum, err := fileSHA256(dbPath)
	if err != nil {
		return nil, err
	}
	if sum != m.DBSHA256 {
		return nil, fmt.Errorf("%s does not match its manifest (SHA-256 %s, manifest %s)", dbPath, sum, m.DBSHA256)
	}
	db, err := openSnapshotDB(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var check string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&check); err != nil {
		return nil, err
	}
	if check != "ok" {
		return nil, fmt.Errorf("%s fails SQLite's integrity check: %s", dbPath, check)
	}
	rep := &Report{Manifest: m}
	if rep.SchemaVersion, err = snapshotVersion(db); err != nil {
		return nil, err
	}
	if rep.Tables, err = countRows(db); err != nil {
		return nil, err
	}
	blocks, err := listBlocks(db)
	if err != nil {
		return nil, err
	}
	rep.Blocks = len(blocks)
	if m.DatabaseOnly {
		if m.Blocks != "" {
			return rep, errInconsistentDatabaseOnly
		}
		// Nothing to check here: restore checks the blocks in place.
		return rep, nil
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
			rep.Missing = append(rep.Missing, b.id)
		case err != nil:
			return rep, err
		case !ok:
			rep.Corrupt = append(rep.Corrupt, b.id)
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
	path := d.Path(b.key)
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if info.Size() != b.size {
		return false, nil
	}
	if !deep || b.hash == "" {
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
	return base64.StdEncoding.EncodeToString(h.Sum(nil)) == b.hash, nil
}

// referencedBlocks lists the stored blocks (storage keys, or IDs) the
// snapshot in dir needs.
func referencedBlocks(dir string, into map[string]bool) error {
	db, err := openSnapshotDB(filepath.Join(dir, DBName))
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT ` + storageKeyColumn(db) + ` FROM blocks WHERE uploaded=1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		into[id] = true
	}
	return rows.Err()
}
