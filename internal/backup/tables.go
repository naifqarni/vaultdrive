package backup

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// The database half of a snapshot: every table copied out with COPY TO,
// and back in with COPY FROM, in Postgres's text format.

// plainName is what a table or column name in a manifest may be: the
// server's own names are all lower case identifiers. Anything else was not
// written by Snapshot, and is refused before it reaches a path or a
// statement.
var plainName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// check refuses a manifest whose names or sums are not ones Snapshot
// writes.
func (m *Manifest) check() error {
	seen := map[string]bool{}
	for _, t := range m.Tables {
		if !plainName.MatchString(t.Name) || seen[t.Name] {
			return fmt.Errorf("table name %q is not one vaultdrive writes", t.Name)
		}
		seen[t.Name] = true
		if len(t.Columns) == 0 {
			return fmt.Errorf("table %s has no columns", t.Name)
		}
		cols := map[string]bool{}
		for _, c := range t.Columns {
			if !plainName.MatchString(c) || cols[c] {
				return fmt.Errorf("table %s: column name %q is not one vaultdrive writes", t.Name, c)
			}
			cols[c] = true
		}
		if !isSHA256(t.SHA256) || t.Rows < 0 || t.Bytes < 0 {
			return fmt.Errorf("table %s: bad checksum or row count", t.Name)
		}
	}
	if len(m.Tables) == 0 {
		return errors.New("no tables")
	}
	if !isSHA256(m.BlockList) {
		return errors.New("bad block list checksum")
	}
	if (m.Config == "") != (m.ConfigSHA256 == "") || m.Config != "" && (m.Config != ConfigName || !isSHA256(m.ConfigSHA256)) {
		return errors.New("bad config copy entry")
	}
	// The block directory is the snapshot's own, or a backup set's shared
	// one (set.go): never anywhere else on the machine.
	switch m.Blocks {
	case "blocks", "../../blocks":
	default:
		return fmt.Errorf("block directory %q is not one vaultdrive writes", m.Blocks)
	}
	return nil
}

func isSHA256(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && s == strings.ToLower(s)
}

func tablePath(dir, name string) string {
	return filepath.Join(dir, DatabaseDir, name+".copy.gz")
}

// schemaTable is a table of the server's schema and its columns, in order.
type schemaTable struct {
	name string
	cols []string
}

// schemaTables lists the tables of the current schema that hold server
// data (all but the migration bookkeeping), and their columns.
func schemaTables(ctx context.Context, tx pgx.Tx) ([]schemaTable, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname, a.attname
		FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid
		WHERE c.relkind = 'r' AND c.relnamespace = current_schema()::regnamespace
		  AND c.relname <> 'schema_migrations' AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		ORDER BY c.relname, a.attnum`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []schemaTable
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].name != t {
			out = append(out, schemaTable{name: t})
		}
		out[len(out)-1].cols = append(out[len(out)-1].cols, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range out {
		if !plainName.MatchString(t.name) {
			return nil, fmt.Errorf("table %q: the schema has a name vaultdrive does not make", t.name)
		}
		for _, c := range t.cols {
			if !plainName.MatchString(c) {
				return nil, fmt.Errorf("table %s: the schema has a column name vaultdrive does not make: %q", t.name, c)
			}
		}
	}
	return out, nil
}

func schemaVersion(ctx context.Context, tx pgx.Tx) (int64, error) {
	var v *int64
	if err := tx.QueryRow(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("schema version: %w", err)
	}
	if v == nil {
		return 0, errors.New("schema version: the database has no schema")
	}
	return *v, nil
}

// exportDatabase writes every table of st into dir/database and the block
// list into dir, in one repeatable-read transaction, and fills in the
// manifest's database fields. It returns the block list.
func exportDatabase(ctx context.Context, st *store.Store, dir string, m *Manifest) ([]block, error) {
	if st.Dialect != "postgres" {
		return nil, errors.New("backups need the server's Postgres database")
	}
	if err := os.Mkdir(filepath.Join(dir, DatabaseDir), 0o700); err != nil {
		return nil, err
	}
	var blocks []block
	err := st.PostgresTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		if m.SchemaVersion, err = schemaVersion(ctx, tx); err != nil {
			return err
		}
		tables, err := schemaTables(ctx, tx)
		if err != nil {
			return err
		}
		for _, t := range tables {
			info, err := exportTable(ctx, tx, dir, t)
			if err != nil {
				return fmt.Errorf("table %s: %w", t.name, err)
			}
			m.Tables = append(m.Tables, info)
		}
		blocks, m.BlockList, err = exportBlockList(ctx, tx, dir)
		return err
	})
	return blocks, err
}

func exportTable(ctx context.Context, tx pgx.Tx, dir string, t schemaTable) (Table, error) {
	info := Table{Name: t.name, Columns: t.cols}
	f, err := os.OpenFile(tablePath(dir, t.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return info, err
	}
	defer f.Close()
	h := sha256.New()
	zw := gzip.NewWriter(io.MultiWriter(f, h))
	lines := &lineCounter{w: zw}
	// rowid first when the table has one, so the rows come out in the
	// order they were written, as queries that order by it expect.
	order := ""
	if slices.Contains(t.cols, "rowid") {
		order = " ORDER BY rowid"
	}
	q := `COPY (SELECT ` + quotedList(t.cols) + ` FROM ` + quote(t.name) + order + `) TO STDOUT`
	if _, err := tx.Conn().PgConn().CopyTo(ctx, lines, q); err != nil {
		return info, err
	}
	if err := zw.Close(); err != nil {
		return info, err
	}
	if err := f.Sync(); err != nil {
		return info, err
	}
	if err := f.Close(); err != nil {
		return info, err
	}
	info.Rows, info.Bytes = lines.n, lines.bytes
	info.SHA256 = hex.EncodeToString(h.Sum(nil))
	return info, nil
}

func exportBlockList(ctx context.Context, tx pgx.Tx, dir string) ([]block, string, error) {
	rows, err := tx.Query(ctx, `SELECT id, CASE WHEN storage_key <> '' THEN storage_key ELSE id END, size, hash
		FROM blocks WHERE uploaded = 1 ORDER BY 1`)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	f, err := os.OpenFile(filepath.Join(dir, BlockListName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	h := sha256.New()
	w := bufio.NewWriter(io.MultiWriter(f, h))
	enc := json.NewEncoder(w)
	var out []block
	for rows.Next() {
		var b block
		if err := rows.Scan(&b.ID, &b.Key, &b.Size, &b.Hash); err != nil {
			return nil, "", err
		}
		if !plainBlockKey(b.Key) {
			return nil, "", fmt.Errorf("block %q has a storage key that is not a plain name: %q", b.ID, b.Key)
		}
		if err := enc.Encode(b); err != nil {
			return nil, "", err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if err := w.Flush(); err != nil {
		return nil, "", err
	}
	if err := f.Sync(); err != nil {
		return nil, "", err
	}
	return out, hex.EncodeToString(h.Sum(nil)), f.Close()
}

// lineCounter counts the rows COPY writes: in the text format each row
// ends with a newline, and newlines inside values are written as \n.
type lineCounter struct {
	w        io.Writer
	n, bytes int64
}

func (c *lineCounter) Write(p []byte) (int, error) {
	c.n += int64(bytes.Count(p, []byte{'\n'}))
	c.bytes += int64(len(p))
	return c.w.Write(p)
}

// openTable opens a table's file, reading it through gunzip. The caller
// must read it to the end and then call the check function, which compares
// what was read with the manifest.
func openTable(dir string, t Table) (io.Reader, func() error, func(), error) {
	path := tablePath(dir, t.Name)
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, err
	}
	h := sha256.New()
	zr, err := gzip.NewReader(io.TeeReader(f, h))
	if err != nil {
		f.Close()
		return nil, nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	zr.Multistream(false)
	// No more than the manifest's size is read, so an edited file cannot
	// unpack to more than the manifest admits to.
	lines := &lineReader{r: io.LimitReader(zr, t.Bytes+1)}
	check := func() error {
		// Read what gzip left, so the checksum covers the whole file.
		if _, err := io.Copy(io.Discard, io.TeeReader(f, h)); err != nil {
			return err
		}
		if sum := hex.EncodeToString(h.Sum(nil)); sum != t.SHA256 {
			return fmt.Errorf("%s does not match its manifest (SHA-256 %s, manifest %s): the backup is damaged", path, sum, t.SHA256)
		}
		if lines.n != t.Rows || lines.bytes != t.Bytes {
			return fmt.Errorf("%s has %d rows in %d bytes and its manifest says %d in %d: the backup is damaged", path, lines.n, lines.bytes, t.Rows, t.Bytes)
		}
		return nil
	}
	return lines, check, func() { f.Close() }, nil
}

type lineReader struct {
	r        io.Reader
	n, bytes int64
}

func (c *lineReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(bytes.Count(p[:n], []byte{'\n'}))
	c.bytes += int64(n)
	return n, err
}

// checkTable reads a table's file to the end and checks it.
func checkTable(dir string, t Table) error {
	r, check, closeFn, err := openTable(dir, t)
	if err != nil {
		return err
	}
	defer closeFn()
	if _, err := io.Copy(io.Discard, r); err != nil {
		return fmt.Errorf("%s: %w", tablePath(dir, t.Name), err)
	}
	return check()
}

// importDatabase replaces every table of target with the snapshot's rows,
// in one transaction. User triggers are switched off while it runs (the
// rows already carry what they compute, such as used space) and foreign
// keys are dropped and added back at the end, which checks them. Each file
// is checked against the manifest as it is read, and a mismatch rolls the
// whole transaction back.
func importDatabase(ctx context.Context, dir string, m *Manifest, target *store.Store, replace bool) error {
	return target.PostgresTx(ctx, pgx.TxOptions{}, func(tx pgx.Tx) error {
		v, err := schemaVersion(ctx, tx)
		if err != nil {
			return err
		}
		if v != m.SchemaVersion {
			return fmt.Errorf("the target database is at schema version %d and the backup at %d: restore with the vaultdrive that made the backup", v, m.SchemaVersion)
		}
		have, err := schemaTables(ctx, tx)
		if err != nil {
			return err
		}
		if err := sameTables(have, m.Tables); err != nil {
			return err
		}
		// Nothing else reads or writes while the rows are replaced, so a
		// server started too early cannot add rows between the check below
		// and the copy, or see half a restore.
		names := make([]string, len(m.Tables))
		for i, t := range m.Tables {
			names[i] = quote(t.Name)
		}
		if _, err := tx.Exec(ctx, `LOCK TABLE `+strings.Join(names, ", ")+` IN ACCESS EXCLUSIVE MODE NOWAIT`); err != nil {
			return fmt.Errorf("lock the tables (is a server running on this database? stop it first): %w", err)
		}
		if !replace {
			var users int64
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&users); err != nil {
				return err
			}
			if users > 0 {
				return fmt.Errorf("the target database already has %d accounts; restore into an empty one, or pass -replace to overwrite it", users)
			}
		}
		fks, err := dropForeignKeys(ctx, tx)
		if err != nil {
			return err
		}
		for _, t := range m.Tables {
			if err := importTable(ctx, tx, dir, t); err != nil {
				return fmt.Errorf("table %s: %w", t.Name, err)
			}
		}
		for _, fk := range fks {
			if _, err := tx.Exec(ctx, `ALTER TABLE `+fk.table+` ADD CONSTRAINT `+quote(fk.name)+` `+fk.def); err != nil {
				return fmt.Errorf("foreign key %s on %s does not hold for the restored rows: %w", fk.name, fk.table, err)
			}
		}
		return resetIdentities(ctx, tx)
	})
}

// sameTables refuses a backup whose tables and columns are not exactly the
// target's: at the same schema version they always are.
func sameTables(have []schemaTable, want []Table) error {
	byName := map[string][]string{}
	for _, t := range have {
		byName[t.name] = t.cols
	}
	for _, t := range want {
		cols, ok := byName[t.Name]
		if !ok {
			return fmt.Errorf("table %s is in the backup but not in this server's schema", t.Name)
		}
		if !slices.Equal(cols, t.Columns) {
			return fmt.Errorf("table %s has columns %s in the backup and %s in this server's schema", t.Name,
				strings.Join(t.Columns, ","), strings.Join(cols, ","))
		}
		delete(byName, t.Name)
	}
	for name := range byName {
		return fmt.Errorf("table %s is in this server's schema but not in the backup", name)
	}
	return nil
}

func importTable(ctx context.Context, tx pgx.Tx, dir string, t Table) error {
	if _, err := tx.Exec(ctx, `ALTER TABLE `+quote(t.Name)+` DISABLE TRIGGER USER`); err != nil {
		return err
	}
	// Rows the schema seeds (such as the operator audit chain's head) are
	// in the backup too: the backup's copy wins.
	if _, err := tx.Exec(ctx, `DELETE FROM `+quote(t.Name)); err != nil {
		return err
	}
	r, check, closeFn, err := openTable(dir, t)
	if err != nil {
		return err
	}
	defer closeFn()
	q := `COPY ` + quote(t.Name) + ` (` + quotedList(t.Columns) + `) FROM STDIN`
	if _, err := tx.Conn().PgConn().CopyFrom(ctx, r, q); err != nil {
		return err
	}
	// Restore checked the file before the transaction began; checking
	// again covers a file changed since.
	if err := check(); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `ALTER TABLE `+quote(t.Name)+` ENABLE TRIGGER USER`)
	return err
}

type pgConstraint struct{ table, name, def string }

// dropForeignKeys drops the foreign keys of the current schema and returns
// them, to be added back (and so checked) once the rows are in. Unlike
// switching off system triggers, this needs no superuser: the server's
// role owns its tables.
func dropForeignKeys(ctx context.Context, tx pgx.Tx) ([]pgConstraint, error) {
	rows, err := tx.Query(ctx, `SELECT conrelid::regclass::text, conname, pg_get_constraintdef(oid)
		FROM pg_constraint WHERE contype = 'f' AND connamespace = current_schema()::regnamespace ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pgConstraint, error) {
		var c pgConstraint
		err := r.Scan(&c.table, &c.name, &c.def)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	for _, c := range out {
		if _, err := tx.Exec(ctx, `ALTER TABLE `+c.table+` DROP CONSTRAINT `+quote(c.name)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// resetIdentities moves each identity column's sequence past the restored
// rows, so the next insert does not reuse an ID.
func resetIdentities(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND is_identity = 'YES' ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	type col struct{ table, column string }
	cols, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (col, error) {
		var c col
		err := r.Scan(&c.table, &c.column)
		return c, err
	})
	if err != nil {
		return err
	}
	for _, c := range cols {
		q := `SELECT setval(pg_get_serial_sequence($1, $2), COALESCE((SELECT MAX(` + quote(c.column) + `) FROM ` + quote(c.table) + `), 0) + 1, false)`
		if _, err := tx.Exec(ctx, q, quote(c.table), c.column); err != nil {
			return fmt.Errorf("reset identity %s.%s: %w", c.table, c.column, err)
		}
	}
	return nil
}

func quotedList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = quote(n)
	}
	return strings.Join(q, ",")
}
