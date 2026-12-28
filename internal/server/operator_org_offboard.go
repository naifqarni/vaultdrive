package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Closing an organization from the operator panel (docs/admin.md, "Export
// and delete an organization").
//
// Export hands the operator one .tar.gz with everything the server keeps
// for an organization: its rows (users, keys, addresses, volumes, links,
// revisions, shares, calendars, contacts, the audit log) as JSON lines, one
// file per table, and every encrypted block of its files. The data stays as
// the server holds it, encrypted with the members' keys; the keys travel
// encrypted with the members' passwords, as they are stored. Credentials of
// the server's own (sessions, tokens, second factors, the identity provider
// secret) are left out.
//
// Delete is scheduled: the organization is suspended at once and deleted
// for good when its grace period ends (deleteDueOrganizations, run with the
// garbage collector), unless the operator cancels first. Its blocks become
// stray files that the garbage collector removes; its realm in our single
// sign-on is deleted with it. A legal hold refuses the delete, and one put
// in place during the grace period stops it.

const (
	orgExportFormat     = "vaultdrive-organization-export"
	orgExportVersion    = 1
	defaultDeletionDays = 7
	maxDeletionDays     = 90
)

// orgExportSkip are tables an export leaves out: the server's credentials
// and short-lived state, which mean nothing anywhere else and would let
// whoever holds the file act as the members.
var orgExportSkip = map[string]bool{
	"rate_limits": true, // shared rate limit buckets, seconds long
	// Sign-in state (store/auth_state.go): minutes long, keyed by server secrets.
	"auth_fail_counters": true, "srp_challenges": true, "auth_used_challenges": true, "auth_codes": true, "sms_budget": true,
	"sessions": true, "session_info": true, "session_limits": true, "session_scope_2fa": true,
	"session_recovery": true, "session_forks": true, "totp": true, "totp_recovery_codes": true,
	"fido2_keys": true, "auth_devices": true, "sso_logins": true, "sso_providers": true,
	"scim_tokens": true, "org_join_tokens": true, "share_url_codes": true, "public_sessions": true,
	"search_leases": true, "doc_locks": true, "guest_sessions": true, "operator_sessions": true,
	"operator_tokens": true, "mail_outbox": true, "share_url_grants": true,
	// Office co-editing rooms: who is connected now, and edits until the
	// next save.
	"office_rooms": true, "office_log": true, "office_members": true,
	// A calendar's public links: each holds the calendar's passphrase,
	// encrypted to a key that only the link's URL carries.
	"calendar_urls": true,
	// Recovery contacts: copies of a member's user keys locked with a
	// token, and that token encrypted to the contact. Both halves are in
	// one table, and an access means nothing on another server.
	"delegated_accesses": true,
}

// orgExportColumns maps "table.column" to the id set that selects a
// table's rows for an export, beside the account columns DeleteUser clears
// (userColumns) and every org_id and tenant_id column. A test checks that
// every table is exported, skipped (orgExportSkip) or not the
// organization's (orgExportNotOrg), so a new table cannot be forgotten.
var orgExportColumns = map[string]string{
	"calendars.id": "calendar", "calendar_members.calendar_id": "calendar", "calendar_events.calendar_id": "calendar",
	"calendar_keys.calendar_id": "calendar", "calendar_passphrases.calendar_id": "calendar",
	"calendar_settings.calendar_id": "calendar", "calendar_shared_events.organizer_calendar_id": "calendar",
	"calendar_event_personal.calendar_id": "calendar", "calendar_model_events.calendar_id": "calendar",
	"calendar_invitations.calendar_id":      "calendar",
	"calendar_member_passphrases.member_id": "calmember", "calendar_event_attendees.shared_event_id": "sharedevent",
	"contact_group_members.label_id": "label",
	"org_member_keys.key_id":         "key", "org_address_keys.key_id": "key",
	"org_role_assignments.member_id": "member", "org_unprivatizations.member_id": "member",
	"org_invited_members.member_id": "member",
	"org_links.org_a":               "org", "org_links.org_b": "org", "watermark_policies.scope_id": "org",
	"licenses.scope":                     "org",
	"calendar_subscriptions.calendar_id": "calendar", "calendar_subscription_events.calendar_id": "calendar",
	"calendar_holiday_offers.user_id": "user",
	"chat_names.holder":               "user",
}

// orgExportForeign are account columns whose rows can belong to another
// organization: a member's place in someone else's share, calendar or
// document. The organization's own rows of those tables come through
// their share, calendar or volume instead.
var orgExportForeign = map[string]bool{
	"members.user_id": true, "members.address_id": true,
	"invitations.invitee_user_id": true, "invitations.invitee_address_id": true,
	"calendar_members.user_id": true, "calendar_members.address_id": true,
	"calendar_invitations.invitee_user_id": true, "calendar_invitations.invitee_address_id": true,
	"calendar_invitations.inviter_address_id": true, "doc_comments.author_user_id": true,
	// An invitation held for someone (calendar_held_invites.go) is exported
	// with its sender; one held for a member comes with its organizer's.
	"calendar_held_invites.invitee_user_id": true, "calendar_held_invites.invitee_address_id": true,
}

// orgExportColumn says which id set selects a table's rows for an export
// by this column, or "".
func orgExportColumn(table, col string) string {
	tc := table + "." + col
	if set, ok := orgExportColumns[tc]; ok {
		return set
	}
	if orgExportForeign[tc] {
		return ""
	}
	if set, ok := userColumns[tc]; ok && set != "session" {
		return set
	}
	switch {
	case table == "organizations" && col == "id", col == "org_id", col == "tenant_id":
		return "org"
	}
	return ""
}

// orgExportedTable reports whether an export holds rows of table, given
// its columns.
func orgExportedTable(table string, cols []string) bool {
	if orgExportSkip[table] {
		return false
	}
	for _, c := range cols {
		if orgExportColumn(table, c) != "" {
			return true
		}
	}
	return false
}

// OrgExportCovered reports whether a table is exported, skipped on
// purpose, or not the organization's (for the schema test).
func OrgExportCovered(table string, cols []string) bool {
	return orgExportedTable(table, cols) || orgExportSkip[table] || orgExportNotOrg[table]
}

// orgExportNotOrg are tables that hold nothing of one organization's: the
// server's own settings, operators and bookkeeping.
var orgExportNotOrg = map[string]bool{
	"event_floors": true, "meta": true, "operator_audit": true, "operator_audit_head": true,
	"operator_settings": true, "operators": true, "schema_migrations": true, "signup_invites": true,
	// The key-transparency log is the server's, one chain for every
	// account; it holds hashes and VRF prefixes, no plaintext addresses.
	"kt_epochs": true, "kt_leaves": true, "kt_identities": true, "kt_acme_challenges": true, "kt_lease": true,
	"kt_issued": true, "kt_ct_log_list": true,
	// The audit log's signing key record (a public key) and the watermark
	// of rows from before signing are the server's.
	"audit_signing_key": true, "audit_legacy_watermark": true,
}

// tableColumns lists every table of the database with its columns.
func (s *Server) tableColumns(ctx context.Context) (map[string][]string, error) {
	q := `SELECT table_name, column_name FROM information_schema.columns WHERE table_schema=current_schema()`
	rows, err := s.st.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var t, c string
		if err := rows.Scan(&t, &c); err != nil {
			return nil, err
		}
		out[t] = append(out[t], c)
	}
	return out, rows.Err()
}

// orgIDSets gathers the ids an organization's rows hang on: the
// organization, its accounts, and what each account owns (userOwned).
func (s *Server) orgIDSets(ctx context.Context, orgID string) (map[string][]any, error) {
	sets := map[string][]any{"org": {orgID}}
	seen := map[string]bool{}
	add := func(set, id string) {
		if !seen[set+"\x00"+id] {
			seen[set+"\x00"+id] = true
			sets[set] = append(sets[set], id)
		}
	}
	users, err := queryStrings(ctx, s.st.DB, `SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		add("user", u)
		for _, o := range userOwned {
			if o.set == "session" {
				continue
			}
			args := make([]any, strings.Count(o.query, "?"))
			for i := range args {
				args[i] = u
			}
			ids, err := queryStrings(ctx, s.st.DB, o.query, args...)
			if err != nil {
				return nil, fmt.Errorf("%s ids: %w", o.set, err)
			}
			for _, id := range ids {
				add(o.set, id)
			}
		}
	}
	for _, o := range []struct{ set, query string }{
		{"member", `SELECT id FROM org_members WHERE org_id=?`},
		{"calendar", `SELECT c.id FROM calendars c JOIN org_members m ON m.user_id=c.owner_user_id WHERE m.org_id=?`},
		{"calmember", `SELECT cm.id FROM calendar_members cm JOIN calendars c ON c.id=cm.calendar_id JOIN org_members m ON m.user_id=c.owner_user_id WHERE m.org_id=?`},
		{"sharedevent", `SELECT e.shared_event_id FROM calendar_events e JOIN calendars c ON c.id=e.calendar_id JOIN org_members m ON m.user_id=c.owner_user_id WHERE m.org_id=?`},
		{"label", `SELECT l.id FROM labels l JOIN org_members m ON m.user_id=l.user_id WHERE m.org_id=?`},
	} {
		ids, err := queryStrings(ctx, s.st.DB, o.query, orgID)
		if err != nil {
			return nil, fmt.Errorf("%s ids: %w", o.set, err)
		}
		for _, id := range ids {
			add(o.set, id)
		}
	}
	return sets, nil
}

func queryStrings(ctx context.Context, db *sql.DB, q string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// exportValue makes a database value JSON: text as a string, other bytes
// as {"base64": ...}.
func exportValue(v any) any {
	switch b := v.(type) {
	case []byte:
		if utf8.Valid(b) {
			return string(b)
		}
		return map[string]string{"base64": base64.StdEncoding.EncodeToString(b)}
	case time.Time:
		return b.Unix()
	}
	return v
}

// exportTable writes the rows of table that hang on the given ids to w as
// JSON lines, each row once, and returns how many it wrote. blockIDs
// collects the ids of the blocks table's rows.
func (s *Server) exportTable(ctx context.Context, w io.Writer, table string, cols []string, sets map[string][]any, blockIDs *[][2]string) (int, error) {
	seen := map[[32]byte]bool{}
	n := 0
	enc := json.NewEncoder(w)
	for _, col := range cols {
		ids := sets[orgExportColumn(table, col)]
		for len(ids) > 0 {
			k := min(len(ids), 500)
			q := fmt.Sprintf(`SELECT * FROM %s WHERE %s IN (?%s)`, table, col, strings.Repeat(",?", k-1))
			rows, err := s.st.DB.QueryContext(ctx, q, ids[:k]...)
			if err != nil {
				return n, fmt.Errorf("%s.%s: %w", table, col, err)
			}
			names, err := rows.Columns()
			if err != nil {
				rows.Close()
				return n, err
			}
			vals := make([]any, len(names))
			ptrs := make([]any, len(names))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			for rows.Next() {
				if err := rows.Scan(ptrs...); err != nil {
					rows.Close()
					return n, err
				}
				row := make(map[string]any, len(names))
				for i, name := range names {
					row[name] = exportValue(vals[i])
				}
				line, err := json.Marshal(row)
				if err != nil {
					rows.Close()
					return n, err
				}
				h := sha256.Sum256(line)
				if seen[h] {
					continue
				}
				seen[h] = true
				if err := enc.Encode(json.RawMessage(line)); err != nil {
					rows.Close()
					return n, err
				}
				n++
				if table == "blocks" {
					if id, ok := row["id"].(string); ok {
						key, _ := row["storage_key"].(string)
						*blockIDs = append(*blockIDs, [2]string{id, blockKey(id, key)})
					}
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return n, err
			}
			ids = ids[k:]
		}
	}
	return n, nil
}

// exportFile is one file of an export, for its manifest.
type exportFile struct {
	Path   string
	Size   int64
	SHA256 string
	Rows   int `json:",omitempty"`
}

// writeOrgExport writes an organization's export to w as a gzipped tar.
func (s *Server) writeOrgExport(ctx context.Context, w io.Writer, orgID, orgName string) error {
	tables, err := s.tableColumns(ctx)
	if err != nil {
		return err
	}
	sets, err := s.orgIDSets(ctx, orgID)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	now := s.now()
	var files []exportFile
	put := func(path string, r io.Reader, size int64, rows int) error {
		if err := tw.WriteHeader(&tar.Header{Name: path, Mode: 0o600, Size: size, ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		h := sha256.New()
		if n, err := io.Copy(tw, io.TeeReader(r, h)); err != nil {
			return err
		} else if n != size {
			return fmt.Errorf("%s: wrote %d of %d bytes", path, n, size)
		}
		files = append(files, exportFile{Path: path, Size: size, SHA256: hex.EncodeToString(h.Sum(nil)), Rows: rows})
		return nil
	}
	readme := fmt.Sprintf(`This is an export of the organization %q (%s) from %s, made %s.

tables/<table>.jsonl  the organization's rows, one JSON object per line. Bytes
                      that are not text are {"base64": "..."}.
blocks/<id>           the encrypted blocks of its files, named by blocks.id.
manifest.json         what is in here, with each file's size and SHA-256.

Files, file names and keys are encrypted as the server keeps them: with the
members' keys, which are themselves encrypted with the members' passwords.
Whoever holds this file cannot read the files without those passwords, but
keep it as safe as the data itself.
`, orgName, orgID, s.brand(), now.UTC().Format(time.RFC3339))
	if err := put("README.txt", strings.NewReader(readme), int64(len(readme)), 0); err != nil {
		return err
	}
	names := make([]string, 0, len(tables))
	for t := range tables {
		names = append(names, t)
	}
	slices.Sort(names)
	var blockIDs [][2]string // block ID, and the key its data is stored under
	tmp, err := os.CreateTemp("", "vaultdrive-export-*.jsonl")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	counts := map[string]int{}
	for _, t := range names {
		if !orgExportedTable(t, tables[t]) {
			continue
		}
		var cols []string
		for _, c := range tables[t] {
			if orgExportColumn(t, c) != "" {
				cols = append(cols, c)
			}
		}
		if len(cols) == 0 {
			continue
		}
		slices.Sort(cols)
		if err := tmp.Truncate(0); err != nil {
			return err
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		n, err := s.exportTable(ctx, tmp, t, cols, sets, &blockIDs)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		counts[t] = n
		size, err := tmp.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := put("tables/"+t+".jsonl", tmp, size, n); err != nil {
			return err
		}
	}
	var blockBytes int64
	var missing []string
	for _, b := range blockIDs {
		id := b[0]
		if strings.ContainsAny(id, "/\\") || id == "" || id == "." || id == ".." {
			continue
		}
		obj, err := s.blocks.Open(ctx, b[1])
		if errors.Is(err, blobstore.ErrNotExist) {
			missing = append(missing, id) // an upload never finished, or deleted meanwhile
			continue
		}
		if err != nil {
			return fmt.Errorf("block %s: %w", id, err)
		}
		err = put("blocks/"+id, obj, obj.Size(), 0)
		blockBytes += obj.Size()
		obj.Close()
		if err != nil {
			return err
		}
	}
	manifest, err := json.MarshalIndent(J{
		"Format": orgExportFormat, "Version": orgExportVersion,
		"OrganizationID": orgID, "OrganizationName": orgName,
		"Exported": now.Unix(), "Server": s.brand(), "SchemaVersion": s.schemaVersion(ctx),
		"Tables": counts, "Blocks": len(blockIDs) - len(missing), "BlockBytes": blockBytes,
		"MissingBlocks": missing, "Files": files,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(manifest)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(manifest); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// schemaVersion is the newest migration applied, or 0 when it cannot be read.
func (s *Server) schemaVersion(ctx context.Context) int64 {
	var v int64
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v); err != nil {
		return 0
	}
	return v
}

// handleStream registers an operator route that writes its own answer, as
// a download does. Errors before the first byte are JSON, as elsewhere.
func (a *adminAPI) handleStream(mux *adminMux, pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		op, msg := a.authorize(r)
		if op == nil {
			writeJSON(w, http.StatusUnauthorized, J{"Error": msg})
			return
		}
		r = r.WithContext(store.System(withOperator(r.Context(), op), "operator console"))
		if err := h(w, r); err != nil {
			var ae *adminError
			if errors.As(err, &ae) {
				writeJSON(w, ae.status, J{"Error": ae.msg})
				return
			}
			a.s.log.Error("admin: internal error", "method", r.Method, "path", redactPath(r.URL.Path), "err", err)
			// The answer has begun: cut it off, so the download fails
			// rather than ending short without a sign.
			panic(http.ErrAbortHandler)
		}
	})
}

// exportOrg streams an organization's export (writeOrgExport).
func (a *adminAPI) exportOrg(w http.ResponseWriter, r *http.Request) error {
	id, name, err := a.orgName(r)
	if err != nil {
		return err
	}
	a.record(r, id, "operator.org_export", "organization="+id)
	file := "organization-" + id + "-" + a.s.now().UTC().Format("20060102") + ".tar.gz"
	h := w.Header()
	h.Set("Content-Type", "application/gzip")
	h.Set("Content-Disposition", `attachment; filename="`+file+`"`)
	return a.s.writeOrgExport(r.Context(), w, id, name)
}

// scheduleOrgDelete schedules an organization's deletion after a grace
// period (GraceDays, 7 when left out) and suspends it meanwhile. Its name
// (its ID while it has none) must be confirmed.
func (a *adminAPI) scheduleOrgDelete(r *http.Request) (any, error) {
	id, name, err := a.orgName(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		Confirm   string
		GraceDays *int
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&req); err != nil {
		return nil, adminErr(http.StatusBadRequest, "Invalid request")
	}
	want := name
	if want == "" {
		want = id
	}
	if req.Confirm != want {
		return nil, adminErr(http.StatusBadRequest, "Confirm the deletion with the organization's name")
	}
	days := defaultDeletionDays
	if req.GraceDays != nil {
		days = *req.GraceDays
	}
	if days < 1 || days > maxDeletionDays {
		return nil, adminErr(http.StatusBadRequest, "GraceDays must be between 1 and "+strconv.Itoa(maxDeletionDays))
	}
	now := a.s.now()
	at := now.Add(time.Duration(days) * 24 * time.Hour).Unix()
	by := ""
	if op := operatorOf(r.Context()); op != nil {
		by = op.name
	}
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		var deleteAt int64
		var suspended bool
		if err := tx.QueryRow(`SELECT delete_at, suspended FROM organizations WHERE id=?`, id).Scan(&deleteAt, &suspended); err != nil {
			return err
		}
		if deleteAt != 0 {
			return adminErr(http.StatusConflict, "This organization is already scheduled for deletion")
		}
		var holds int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM legal_holds WHERE org_id=? AND released=0`, id).Scan(&holds); err != nil {
			return err
		}
		if holds > 0 {
			return adminErr(http.StatusConflict, "This organization has a legal hold. It cannot be deleted until its administrators release it")
		}
		if _, err := tx.Exec(`UPDATE organizations SET delete_at=?, delete_requested=?, delete_by=?, delete_was_suspended=?, delete_error='' WHERE id=?`,
			at, now.Unix(), by, boolInt(suspended), id); err != nil {
			return err
		}
		return suspendOrgTx(tx, id, true)
	})
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_delete_scheduled", "organization="+id+",delete_at="+strconv.FormatInt(at, 10))
	a.s.notifyOrgDeletion(r.Context(), id, name, at)
	return J{"DeleteTime": at}, nil
}

// cancelOrgDelete cancels a scheduled deletion. The organization is
// unsuspended again unless it was suspended before.
func (a *adminAPI) cancelOrgDelete(r *http.Request) (any, error) {
	id, _, err := a.orgName(r)
	if err != nil {
		return nil, err
	}
	err = a.s.st.TxContext(r.Context(), func(tx *sql.Tx) error {
		var deleteAt int64
		var was bool
		if err := tx.QueryRow(`SELECT delete_at, delete_was_suspended FROM organizations WHERE id=?`, id).Scan(&deleteAt, &was); err != nil {
			return err
		}
		if deleteAt == 0 {
			return adminErr(http.StatusNotFound, "This organization is not scheduled for deletion")
		}
		if _, err := tx.Exec(`UPDATE organizations SET delete_at=0, delete_requested=0, delete_by='', delete_was_suspended=0, delete_error='' WHERE id=?`, id); err != nil {
			return err
		}
		if was {
			return nil
		}
		return suspendOrgTx(tx, id, false)
	})
	if err != nil {
		return nil, err
	}
	a.record(r, id, "operator.org_delete_cancelled", "organization="+id)
	return J{}, nil
}

// notifyOrgDeletion tells an organization's owners when it will be deleted,
// so they can ask for their data or for more time.
func (s *Server) notifyOrgDeletion(ctx context.Context, orgID, orgName string, at int64) {
	owners, err := queryStrings(ctx, s.st.DB, `SELECT a.email FROM org_members m JOIN addresses a ON a.user_id=m.user_id
		WHERE m.org_id=? AND m.role=2 AND a.ord=(SELECT MIN(ord) FROM addresses b WHERE b.user_id=m.user_id)`, orgID)
	if err != nil {
		s.log.Error("organization deletion: owner addresses", "org", orgID, "err", err)
		return
	}
	if orgName == "" {
		orgName = orgID
	}
	for _, addr := range owners {
		subject, body := orgDeletionMail(s.mailLang(s.st.DB, addr, ""), s.brand(), orgName, time.Unix(at, 0))
		s.queueMail(mailOrgDeletion, addr, subject, body)
	}
}

// deleteOrganization deletes an organization for good: its accounts and
// their data (deleteOrganizationTx), and its realm in our single sign-on. A
// realm the infra team attached is not ours: it stays, and only Drive's
// client is removed from it, by the ID it had when we added it.
func (s *Server) deleteOrganization(ctx context.Context, id string) error {
	var realm, clientID string
	var attached bool
	if err := s.st.DB.QueryRowContext(ctx, `SELECT realm, attached, kc_client_id FROM org_realms WHERE org_id=?`, id).Scan(&realm, &attached, &clientID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := s.st.TxContext(ctx, func(tx *sql.Tx) error { return deleteOrganizationTx(tx, id) }); err != nil {
		return err
	}
	if realm != "" && s.cfg.Keycloak != nil {
		kctx := context.WithoutCancel(ctx)
		if attached {
			if clientID != "" {
				if err := s.cfg.Keycloak.DeleteClientByID(kctx, realm, clientID); err != nil {
					s.log.Error("our single sign-on: removing Drive's client from a deleted organization's realm", "realm", realm, "err", err)
				}
			}
		} else if err := s.cfg.Keycloak.DeleteRealm(kctx, realm); err != nil {
			s.log.Error("our single sign-on: deleting a deleted organization's realm", "realm", realm, "err", err)
		}
	}
	return nil
}

// DeleteDueOrganizations deletes the organizations whose grace period has
// ended and returns how many it deleted. One that cannot be deleted (a
// legal hold) keeps its schedule and the reason, for the operator to see.
func (s *Server) DeleteDueOrganizations(ctx context.Context) (int, error) {
	ctx = store.System(ctx, "scheduled organization deletion")
	ids, err := queryStrings(ctx, s.st.DB, `SELECT id FROM organizations WHERE delete_at>0 AND delete_at<=? ORDER BY delete_at`, s.now().Unix())
	if err != nil {
		return 0, err
	}
	done := 0
	for _, id := range ids {
		if err := s.deleteOrganization(ctx, id); err != nil {
			msg := err.Error()
			var ae *apiError
			if errors.As(err, &ae) {
				msg = ae.Error()
			}
			s.log.Error("scheduled organization deletion", "org", id, "err", err)
			if _, uerr := s.st.DB.ExecContext(ctx, `UPDATE organizations SET delete_error=? WHERE id=?`, truncate(msg, 300), id); uerr != nil {
				return done, uerr
			}
			continue
		}
		s.appendAudit(ctx, auditRecord{tenant: id, user: "operator", action: "operator.org_delete", target: "organization=" + id + ",scheduled=true"})
		done++
	}
	return done, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
