package backup

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// RestoreOptions change what Restore does.
type RestoreOptions struct {
	// Replace lets Restore overwrite a database that already has accounts.
	// Without it a target with any user is refused.
	Replace bool
	// AllowMissing restores even when blocks the snapshot needs are not in
	// its block directory (beyond those the manifest records as deleted
	// during the backup). The files those blocks belong to cannot be read.
	AllowMissing bool
	Workers      int
	Log          *slog.Logger
}

// Report says what Restore or Verify found.
type Report struct {
	Manifest *Manifest
	// SchemaVersion is the version the data was restored at: the
	// snapshot's, or newer when it was migrated on the way.
	SchemaVersion int64
	Tables        map[string]int64
	Blocks        int // blocks the rows name
	BlocksCopied  int
	// Missing lists blocks the rows name that the backup does not hold.
	Missing []string
	// Corrupt lists blocks whose size or hash does not match (Verify).
	Corrupt []string
}

// Restore puts the snapshot in dir into target, an empty server's database
// (already migrated, as store.Open and store.OpenPostgres leave it), and the
// blocks into dst. Blocks are copied first, so the restored rows never name
// a block that is not there; the rows are written in one transaction, so a
// failed restore leaves the database as it was. The server must not be
// running on target while it runs.
func Restore(ctx context.Context, dir string, target *store.Store, dst blobstore.Store, opt RestoreOptions) (*Report, error) {
	// A restore writes every organization's rows: a named crossing
	// (store/scope.go).
	ctx = store.System(ctx, "restore")
	log := opt.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	snap, cleanup, err := migratedCopy(dir, m)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	rep := &Report{Manifest: m}
	if rep.SchemaVersion, err = snapshotVersion(snap); err != nil {
		return nil, err
	}
	tv, err := target.Version()
	if err != nil {
		return nil, err
	}
	if tv != rep.SchemaVersion {
		return nil, fmt.Errorf("restore: the target database is at schema version %d and the backup at %d", tv, rep.SchemaVersion)
	}
	if !opt.Replace {
		var users int
		if err := target.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
			return nil, err
		}
		if users > 0 {
			return nil, fmt.Errorf("restore: the target database already has %d accounts; restore into an empty one, or pass -replace to overwrite it", users)
		}
	}

	blocks, err := listBlocks(snap)
	if err != nil {
		return nil, err
	}
	rep.Blocks = len(blocks)
	srcDir := m.BlocksDir(dir)
	if m.DatabaseOnly && m.Blocks != "" {
		return nil, errInconsistentDatabaseOnly
	}
	if m.DatabaseOnly {
		// No blocks to copy: dst must hold them all already. Copying from
		// an empty store copies nothing and names every block dst lacks.
		empty, err := os.MkdirTemp("", "vaultdrive-no-blocks-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(empty)
		srcDir = empty
	}
	src, err := blobstore.NewDir(srcDir)
	if err != nil {
		return nil, err
	}
	copied, missing, err := copyBlocks(ctx, blocks, src, dst, opt.Workers)
	if err != nil {
		return nil, fmt.Errorf("restore: copy blocks: %w", err)
	}
	rep.BlocksCopied, rep.Missing = copied, missing
	if m.DatabaseOnly && len(unexpectedMissing(m, missing)) > 0 && !opt.AllowMissing {
		u := unexpectedMissing(m, missing)
		return rep, fmt.Errorf("restore: this backup holds the database only, and %d of the blocks it needs are not in the block store it restores into (first: %s): check that VAULTDRIVE_BLOCKS (or the data volume) is the server's own block store",
			len(u), u[0])
	}
	if unexpected := unexpectedMissing(m, missing); len(unexpected) > 0 && !opt.AllowMissing {
		return rep, fmt.Errorf("restore: %d blocks the backup needs are not in %s (first: %s); pass -allow-missing to restore without them",
			len(unexpected), m.BlocksDir(dir), unexpected[0])
	}
	if len(missing) > 0 {
		log.Warn("restore: some blocks are not in the backup; their files cannot be read", "missing", len(missing))
	}

	if rep.Tables, err = importRows(ctx, snap, target); err != nil {
		return rep, fmt.Errorf("restore: %w", err)
	}
	log.Info("restore finished", "from", dir, "taken", m.Created, "schema_version", rep.SchemaVersion,
		"blocks", rep.Blocks, "blocks_copied", rep.BlocksCopied, "missing", len(rep.Missing))
	return rep, nil
}

// unexpectedMissing is the missing blocks the manifest does not already
// record as deleted during the backup.
func unexpectedMissing(m *Manifest, missing []string) []string {
	if len(missing) <= m.Missing && len(m.MissingIDs) == m.Missing {
		var out []string
		for _, id := range missing {
			if !slices.Contains(m.MissingIDs, id) {
				out = append(out, id)
			}
		}
		return out
	}
	if len(missing) <= m.Missing {
		return nil // the manifest listed only the first; trust its count
	}
	return missing
}

// migratedCopy checks the snapshot's database against its manifest, copies
// it to a temporary directory and brings it to this build's schema version,
// so an older backup restores onto a newer server. The original is left
// untouched.
func migratedCopy(dir string, m *Manifest) (*sql.DB, func(), error) {
	dbPath := filepath.Join(dir, DBName)
	sum, err := fileSHA256(dbPath)
	if err != nil {
		return nil, nil, err
	}
	if sum != m.DBSHA256 {
		return nil, nil, fmt.Errorf("%s does not match its manifest (SHA-256 %s, manifest %s): the backup is damaged", dbPath, sum, m.DBSHA256)
	}
	work, err := os.MkdirTemp("", "vaultdrive-restore-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(work) }
	if err := copyFile(dbPath, filepath.Join(work, DBName)); err != nil {
		cleanup()
		return nil, nil, err
	}
	st, err := store.Open(work)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("restore: open the backup's database: %w", err)
	}
	st.Close()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(work, DBName)+"?_pragma=busy_timeout(10000)")
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	return db, func() { db.Close(); cleanup() }, nil
}

// importRows replaces every table of target with the snapshot's rows, in one
// transaction. Triggers are switched off while it runs (the rows already
// carry what they compute) and foreign keys are checked once at the end.
func importRows(ctx context.Context, snap *sql.DB, target *store.Store) (map[string]int64, error) {
	tables, err := sqliteTables(snap, ctx)
	if err != nil {
		return nil, err
	}
	conn, err := target.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	pg := target.Dialect == "postgres"
	if !pg {
		// Foreign keys can only be switched off outside a transaction.
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
			return nil, err
		}
		defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var restoreTriggers []string
	var fks []pgConstraint
	if pg {
		if fks, err = dropPostgresForeignKeys(ctx, tx); err != nil {
			return nil, err
		}
	} else if restoreTriggers, err = dropSQLiteTriggers(ctx, tx); err != nil {
		return nil, err
	}

	counts := map[string]int64{}
	for _, t := range tables {
		cols, alias, err := sqliteColumns(ctx, snap, t)
		if err != nil {
			return nil, err
		}
		dstTable := t
		if pg {
			dstTable = strings.ToLower(t)
		}
		have, err := resultColumns(ctx, tx, quote(dstTable))
		if err != nil {
			return nil, fmt.Errorf("table %s is in the backup but not in this server's schema: %w", t, err)
		}
		names := make([]string, len(cols))
		dstNames := make([]string, len(cols))
		for i, c := range cols {
			names[i], dstNames[i] = c.name, c.name
			if pg {
				dstNames[i] = strings.ToLower(c.name)
			}
			if !slices.ContainsFunc(have, func(h string) bool { return strings.EqualFold(h, c.name) }) {
				return nil, fmt.Errorf("table %s: column %s is in the backup but not in this server's schema", t, c.name)
			}
		}
		// SQLite's rowid goes into Postgres's rowid column, or into SQLite's
		// own rowid unless the key column already carries it.
		if pg && slices.Contains(have, "rowid") || !pg && !alias {
			names = append([]string{"rowid"}, names...)
			dstNames = append([]string{"rowid"}, dstNames...)
		}
		if pg {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+quote(dstTable)+` DISABLE TRIGGER USER`); err != nil {
				return nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+quote(dstTable)); err != nil {
			return nil, fmt.Errorf("table %s: %w", t, err)
		}
		sel := `SELECT ` + quotedList(names) + ` FROM ` + quote(t)
		ins := `INSERT INTO ` + quote(dstTable) + `(` + quotedList(dstNames) + `) VALUES(` + placeholderList(len(dstNames)) + `)`
		n, err := copyRows(ctx, snap, sel, tx, ins)
		if err != nil {
			return nil, fmt.Errorf("table %s: %w", t, err)
		}
		counts[t] = n
		if pg {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+quote(dstTable)+` ENABLE TRIGGER USER`); err != nil {
				return nil, err
			}
		}
	}

	if pg {
		for _, fk := range fks {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE `+fk.table+` ADD CONSTRAINT `+quote(fk.name)+` `+fk.def); err != nil {
				return nil, fmt.Errorf("foreign key %s on %s does not hold for the restored rows: %w", fk.name, fk.table, err)
			}
		}
		if err := resetPostgresIdentities(ctx, tx); err != nil {
			return nil, err
		}
	} else {
		for _, s := range restoreTriggers {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return nil, err
			}
		}
		if err := sqliteForeignKeyCheck(ctx, tx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return counts, nil
}

func sqliteForeignKeyCheck(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fkid int
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return err
		}
		return fmt.Errorf("restored rows break a foreign key: %s row %d names a missing %s", table, rowid.Int64, parent)
	}
	return rows.Err()
}

type pgConstraint struct{ table, name, def string }

// dropPostgresForeignKeys drops the foreign keys of the current schema and
// returns them, to be added back (and so checked) once the rows are in.
// Unlike switching off system triggers, this needs no superuser: the server's
// role owns its tables.
func dropPostgresForeignKeys(ctx context.Context, tx *sql.Tx) ([]pgConstraint, error) {
	rows, err := tx.QueryContext(ctx, `SELECT conrelid::regclass::text, conname, pg_get_constraintdef(oid)
		FROM pg_constraint WHERE contype='f' AND connamespace=current_schema()::regnamespace ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	var out []pgConstraint
	for rows.Next() {
		var c pgConstraint
		if err := rows.Scan(&c.table, &c.name, &c.def); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, c := range out {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE `+c.table+` DROP CONSTRAINT `+quote(c.name)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// resetPostgresIdentities moves each identity column's sequence past the
// restored rows, so the next insert does not reuse an ID.
func resetPostgresIdentities(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema=current_schema() AND is_identity='YES' ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	type col struct{ table, column string }
	var cols []col
	for rows.Next() {
		var c col
		if err := rows.Scan(&c.table, &c.column); err != nil {
			rows.Close()
			return err
		}
		cols = append(cols, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range cols {
		q := fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('%s', '%s'), COALESCE((SELECT MAX(%s) FROM %s), 0) + 1, false)`,
			strings.ReplaceAll(quote(c.table), "'", "''"), strings.ReplaceAll(c.column, "'", "''"), quote(c.column), quote(c.table))
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("reset identity %s.%s: %w", c.table, c.column, err)
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
