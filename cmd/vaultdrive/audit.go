package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/auditchain"
	"github.com/naifqarni/vaultdrive/internal/server"
)

// errAuditFailed makes `audit verify` exit 1 after printing its report.
var errAuditFailed = errors.New("the audit log did not verify")

// auditVerify checks the tamper-evident audit log (docs/audit-integrity.md):
// either every chain in the database, or, with -file, an organization's log
// downloaded as JSON lines (GET /account/organization/events/export/
// organization?Format=jsonl).
func auditVerify(args []string, out io.Writer) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("audit verify", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	db := fs.String("db", envString("VAULTDRIVE_DB", ""), "metadata database: empty for SQLite in the data directory, or a postgres:// URL (env VAULTDRIVE_DB)")
	keyFile := fs.String("audit-signing-key", envString("VAULTDRIVE_AUDIT_SIGNING_KEY", ""), "the audit signing key (env VAULTDRIVE_AUDIT_SIGNING_KEY; default DATA/audit-signing.key)")
	trusted := fs.String("audit-trusted-keys", envString("VAULTDRIVE_AUDIT_TRUSTED_KEYS", ""), "more trusted base64 public keys, comma-separated (env VAULTDRIVE_AUDIT_TRUSTED_KEYS)")
	org := fs.String("org", "", "check only this organization (tenant ID)")
	file := fs.String("file", "", "check a downloaded JSON-lines export instead of the database")
	var saved multiFlag
	fs.Var(&saved, "checkpoint", "a signed head kept earlier (JSON) that the chain must still pass through (repeatable)")
	pubkey := fs.String("pubkey", "", "the server's base64 public key, as it was published: required with -file; without it the database check reads the key file")
	fs.Parse(args)

	var extra []auditchain.Checkpoint
	for _, f := range saved {
		c, err := readCheckpoint(f)
		if err != nil {
			return err
		}
		if *org != "" && c.Tenant != *org {
			return fmt.Errorf("%s: a checkpoint of %s, not of -org %s", f, c.Tenant, *org)
		}
		extra = append(extra, c)
	}
	if *file != "" {
		if *pubkey == "" {
			return errors.New("-file needs -pubkey: the key must come from somewhere other than the file being checked")
		}
		keys, err := auditchain.ParseKeys(*pubkey + "," + *trusted)
		if err != nil {
			return err
		}
		return auditVerifyExport(*file, keys, extra, *org, out)
	}

	var keys auditchain.Keys
	var err error
	if *pubkey != "" {
		keys, err = auditchain.ParseKeys(*pubkey + "," + *trusted)
	} else {
		// Only read the key: a verification must never make one up.
		_, keys, _, err = server.LoadAuditKeys(*data, *keyFile, *trusted, false)
	}
	if err != nil {
		return err
	}
	witnessPath := filepath.Join(*data, "audit-witness.log")
	if _, err := os.Stat(witnessPath); err != nil {
		fmt.Fprintf(out, "note: no witness at %s (%v): a log rolled back to an older signed head, or erased, is not caught without kept signed heads\n", witnessPath, err)
	}
	witness, err := server.OpenAuditWitness(witnessPath, false)
	if err != nil {
		return err
	}
	st, err := openStore(*data, *db)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	tenants := []string{*org}
	if *org == "" {
		if tenants, err = server.AuditTenants(ctx, st); err != nil {
			return err
		}
		// An organization whose whole chain is gone must fail, not be
		// skipped: the witness and kept checkpoints name it.
		for _, t := range witness.Tenants() {
			if !slices.Contains(tenants, t) {
				tenants = append(tenants, t)
			}
		}
		for _, c := range extra {
			if !slices.Contains(tenants, c.Tenant) {
				tenants = append(tenants, c.Tenant)
			}
		}
	}
	failed := 0
	var rollbacks []string
	for _, t := range tenants {
		var mine []auditchain.Checkpoint
		for _, c := range extra {
			if c.Tenant == t {
				mine = append(mine, c)
			}
		}
		rep, err := server.VerifyAudit(ctx, st, keys, witness, server.ReadAuditAdopted(*data), t, mine)
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		if !printAuditReport(out, t, rep.Intact, rep.Events, rep.Unsigned, rep.AttestedThrough, rep.Problems) {
			failed++
			if item, ok := witness.AcceptRollbackItem(t); ok && wentBack(rep.Problems) {
				// Only a log that still checks out up to its stored signed
				// head looks like a restore: an event changed below it is
				// tampering that accepting the rollback would not clear.
				if rep.SignedHead == nil || rep.AttestedThrough >= rep.SignedHead.Seq {
					rollbacks = append(rollbacks, item)
				} else {
					fmt.Fprintf(out, "  (the log went back, but it was also changed below its signed head #%d: not offered as a rollback to accept)\n", rep.SignedHead.Seq)
				}
			}
		}
	}
	fmt.Fprintf(out, "%d logs checked, %d failed\n", len(tenants), failed)
	if len(rollbacks) > 0 {
		// After a restore of an older backup onto this data directory the
		// witness remembers newer signed heads; the server refuses those
		// chains until the operator accepts the rollback, once.
		fmt.Fprintf(out, "If restoring a backup (or a crash) took these logs back, and nothing else changed the database, start the server once with\n"+
			"  VAULTDRIVE_AUDIT_ACCEPT_ROLLBACK=%s\n"+
			"and remove the setting again afterwards (docs/backup-restore.md, \"Audit logs after a restore\").\n", strings.Join(rollbacks, ","))
	}
	if failed > 0 {
		return errAuditFailed
	}
	return nil
}

// auditPubkey prints the public key of the audit signing key file, the one
// to keep outside the server and to list in VAULTDRIVE_AUDIT_TRUSTED_KEYS
// after a rotation.
func auditPubkey(args []string, out io.Writer) error {
	if err := loadConfig(configPath(args)); err != nil {
		return err
	}
	fs := flag.NewFlagSet("audit pubkey", flag.ExitOnError)
	fs.String("config", "", "KEY=VALUE config file (env VAULTDRIVE_CONFIG)")
	data := fs.String("data", envString("VAULTDRIVE_DATA", "./data"), "data directory (env VAULTDRIVE_DATA)")
	keyFile := fs.String("audit-signing-key", envString("VAULTDRIVE_AUDIT_SIGNING_KEY", ""), "the audit signing key (env VAULTDRIVE_AUDIT_SIGNING_KEY; default DATA/audit-signing.key)")
	fs.Parse(args)
	signer, _, _, err := server.LoadAuditKeys(*data, *keyFile, "", false)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s  (key ID %s)\n", base64.StdEncoding.EncodeToString(signer.Public()), signer.ID)
	return nil
}

// readCheckpoint reads a kept signed head: the SignedHead of an integrity
// answer, one per file. A file that is something else must not pass as
// checked.
func readCheckpoint(f string) (auditchain.Checkpoint, error) {
	var c auditchain.Checkpoint
	b, err := os.ReadFile(f)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() {
		return c, fmt.Errorf("%s: not a signed head (save the SignedHead of the integrity answer, one per file): %v", f, err)
	}
	if c.Tenant == "" || c.Seq <= 0 || c.Hash == "" || c.Signature == "" {
		return c, fmt.Errorf("%s: not a complete signed head (save the SignedHead of the integrity answer)", f)
	}
	return c, nil
}

// exportHead is the last line of the JSON-lines export.
type exportHead struct {
	Algorithm   string
	Tenant      string
	Seq         int64
	Hash        string
	Signed      *auditchain.Checkpoint
	Anchor      *auditchain.Anchor
	Checkpoints []auditchain.Checkpoint
	// Narrowed is set on a download limited to a time range: only the
	// events in it are checked, from the first one's link on.
	Narrowed bool
}

// maxExportLine bounds one line of an export; the head line, with every
// checkpoint kept, is the longest.
const maxExportLine = 64 << 20

func auditVerifyExport(path string, keys auditchain.Keys, extra []auditchain.Checkpoint, org string, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxExportLine)
	var events []auditchain.Event
	var head *exportHead
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if head != nil {
			return fmt.Errorf("%s:%d: a line after the head", path, n)
		}
		var l struct {
			auditchain.Event
			Head *exportHead
		}
		if err := json.Unmarshal(line, &l); err != nil {
			return fmt.Errorf("%s:%d: %w", path, n, err)
		}
		if l.Head != nil {
			head = l.Head
			continue
		}
		if l.Seq <= 0 {
			return fmt.Errorf("%s:%d: neither an event nor the head", path, n)
		}
		events = append(events, l.Event)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if head == nil {
		return fmt.Errorf("%s: no head line: the download was cut short", path)
	}
	if head.Algorithm != auditchain.Version {
		return fmt.Errorf("%s: algorithm %q, not %s", path, head.Algorithm, auditchain.Version)
	}
	if org != "" && head.Tenant != org {
		return fmt.Errorf("%s holds the log of %s, not of -org %s", path, head.Tenant, org)
	}
	cps := append(head.Checkpoints, extra...)
	if head.Signed != nil {
		cps = append(cps, *head.Signed)
	}
	for i := range cps {
		if cps[i].Tenant == "" {
			cps[i].Tenant = head.Tenant
		}
	}
	v := &auditchain.Verifier{Tenant: head.Tenant, Keys: keys}
	if head.Narrowed {
		// Only the events in the range: from the first one's link to the
		// last one, against the checkpoints in between.
		if len(events) == 0 {
			fmt.Fprintf(out, "%s: no events in the range\n", head.Tenant)
			return nil
		}
		first, last := events[0], events[len(events)-1]
		var inside []auditchain.Checkpoint
		for _, c := range cps {
			if c.Seq <= last.Seq {
				inside = append(inside, c)
			}
		}
		for _, c := range extra {
			if c.Seq < first.Seq || c.Seq > last.Seq {
				fmt.Fprintf(out, "note: the kept signed head at #%d is outside the range and was not compared\n", c.Seq)
			}
		}
		v.Resume(first.Seq-1, first.PrevHash)
		v.AddCheckpoints(inside)
		for _, e := range events {
			v.Add(e)
		}
		v.Finish(-1, "")
		fmt.Fprintf(out, "note: a download of events #%d to #%d only; whether events before or after were changed is not checked\n", first.Seq, last.Seq)
		// Without a signature inside the range nothing ties these events
		// to what the server signed: an edited download would pass.
		if v.Attested() < first.Seq {
			v.Problems = append(v.Problems, fmt.Sprintf("no signed head or checkpoint lies between #%d and #%d, so nothing shows these events are the ones the server signed; download a wider range", first.Seq, last.Seq))
		}
	} else {
		v.Start(head.Anchor, cps)
		for _, e := range events {
			v.Add(e)
		}
		v.Finish(head.Seq, head.Hash)
		if head.Signed == nil {
			v.Problems = append(v.Problems, "the download has no signed head")
		}
	}
	unsigned := max(head.Seq-v.Attested(), 0)
	if !printAuditReport(out, head.Tenant, v.OK(), v.Events, unsigned, v.Attested(), v.Problems) {
		return errAuditFailed
	}
	return nil
}

func printAuditReport(out io.Writer, tenant string, ok bool, events, unsigned, attested int64, problems []string) bool {
	state := "ok"
	if !ok {
		state = "FAILED"
	}
	fmt.Fprintf(out, "%s: %s, %d events, signed through #%d", tenant, state, events, attested)
	if unsigned > 0 {
		fmt.Fprintf(out, ", %d newer not covered by a signature", unsigned)
	}
	fmt.Fprintln(out)
	for _, p := range problems {
		fmt.Fprintln(out, "  -", p)
	}
	return ok
}

// multiFlag is a repeatable string flag.
type multiFlag []string

func (m *multiFlag) String() string     { return fmt.Sprint(*m) }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// wentBack reports whether a failed check found a log older than the head
// this server saw signed, which a restore of an older backup causes, as
// opposed to a log changed in place.
func wentBack(problems []string) bool {
	for _, p := range problems {
		if strings.Contains(p, "rolled back") || strings.Contains(p, "this server saw") {
			return true
		}
	}
	return false
}
