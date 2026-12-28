package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// DeleteUser removes an account and everything it owns: keys, addresses,
// sessions, volumes with their files, shares and public links, and its
// memberships, invitations and bookmarks in other people's shares. The
// encrypted blocks become stray files that the garbage collector deletes
// (removeStrayFiles). A member of an organization is refused: remove them
// from the organization first.
//
// It is the operator's command (vaultdrive user delete / user prune), used
// among other things to clean up the throwaway accounts that client test
// runs sign up.
func DeleteUser(st *store.Store, userName string) error {
	var userID, tenant string
	if err := st.DB.QueryRow(`SELECT id, tenant_id FROM users WHERE name=?`, userName).Scan(&userID, &tenant); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("no user %q", userName)
		}
		return err
	}
	if err := st.TxContext(store.System(context.Background(), "operator: delete an account"), func(tx *sql.Tx) error { return deleteAccountTx(tx, userID) }); err != nil {
		return err
	}
	return logCLIAction(st, tenant, "operator.user_delete", "user="+userID+",name="+logName(userName))
}

// errInOrganization refuses to delete a user who shares an organization with
// others: an organization admin removes them first.
var errInOrganization = errors.New("the user is in an organization with other users; an organization admin must remove them first")

// deleteAccountTx deletes an account. Every account that has used the apps
// has an organization of its own (orgOf makes one, with the account as its
// only member); that organization is deleted with it. An account that
// shares its organization with other users is refused.
func deleteAccountTx(tx *sql.Tx, userID string) error {
	if err := refuseIfUserHeld(tx, userID); err != nil { // org_holds.go
		return err
	}
	var orgID, memberID string
	err := tx.QueryRow(`SELECT org_id, id FROM org_members WHERE user_id=?`, userID).Scan(&orgID, &memberID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		var others int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=? AND id<>?`, orgID, memberID).Scan(&others); err != nil {
			return err
		}
		if others > 0 {
			return errInOrganization
		}
		// The account's data goes first, while it still has the
		// organization's tenant: removing its membership moves the account
		// and its volumes to a tenant of their own (org_members_tenant_delete),
		// which a request scoped to the organization (an administrator
		// removing a guest) no longer sees under row-level security.
		// Its keys' organization copies are found through its key rows, so
		// they go before deleteUserData deletes those.
		for _, q := range []string{
			`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id=?)`,
			`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=?)`,
		} {
			if _, err := tx.Exec(q, userID); err != nil {
				return err
			}
		}
		if err := deleteUserData(tx, userID, true); err != nil {
			return err
		}
		for _, q := range []struct{ sql, arg string }{
			{`DELETE FROM org_role_assignments WHERE member_id=?`, memberID},
			{`DELETE FROM org_invited_members WHERE member_id=?`, memberID},
			{`DELETE FROM org_unprivatizations WHERE member_id=?`, memberID},
			{`DELETE FROM org_join_tokens WHERE member_id=?`, memberID},
			{`DELETE FROM sso_logins WHERE org_id=?`, orgID},
			{`DELETE FROM sso_providers WHERE org_id=?`, orgID},
			{`DELETE FROM sso_subjects WHERE org_id=?`, orgID},
			{`DELETE FROM org_realms WHERE org_id=?`, orgID},
			{`DELETE FROM scim_users WHERE org_id=?`, orgID},
			{`DELETE FROM scim_tokens WHERE org_id=?`, orgID},
			{`DELETE FROM org_members WHERE org_id=?`, orgID},
			{`DELETE FROM organizations WHERE id=?`, orgID},
		} {
			if _, err := tx.Exec(q.sql, q.arg); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM users WHERE id=?`, userID)
		return err
	}
	return deleteUserTx(tx, userID)
}

// deleteOrganizationTx deletes an organization with every account in it and
// everything those accounts own, and its pending invitations. It is the
// operator's way to close an organization (operator_panel.go).
func deleteOrganizationTx(tx *sql.Tx, orgID string) error {
	// Checked first: once its members are gone, a hold on the organization
	// no longer reaches their accounts (refuseIfUserHeld).
	var holds int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM legal_holds WHERE org_id=? AND released=0`, orgID).Scan(&holds); err != nil {
		return err
	}
	if holds > 0 {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This organization is under a legal hold and cannot be deleted until its administrators release it")
	}
	rows, err := tx.Query(`SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL`, orgID)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	const members = `(SELECT id FROM org_members WHERE org_id=?)`
	const memberUsers = `(SELECT user_id FROM org_members WHERE org_id=? AND user_id IS NOT NULL)`
	for _, q := range []string{
		`DELETE FROM org_role_assignments WHERE member_id IN ` + members,
		`DELETE FROM org_invited_members WHERE member_id IN ` + members,
		`DELETE FROM org_unprivatizations WHERE member_id IN ` + members,
		`DELETE FROM org_join_tokens WHERE member_id IN ` + members,
		`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id IN ` + memberUsers + `)`,
		`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id IN ` + memberUsers + `)`,
		`DELETE FROM sso_logins WHERE org_id=?`,
		`DELETE FROM sso_providers WHERE org_id=?`,
		`DELETE FROM sso_subjects WHERE org_id=?`,
		`DELETE FROM org_realms WHERE org_id=?`,
		`DELETE FROM scim_users WHERE org_id=?`,
		`DELETE FROM scim_tokens WHERE org_id=?`,
		`DELETE FROM org_domains WHERE org_id=?`,
		`DELETE FROM org_members WHERE org_id=?`,
		`DELETE FROM organizations WHERE id=?`,
	} {
		if _, err := tx.Exec(q, orgID); err != nil {
			return err
		}
	}
	for _, u := range users {
		if err := deleteUserTx(tx, u); err != nil {
			return err
		}
	}
	return nil
}

// PruneUsers deletes every account whose name starts with prefix and that was
// created more than olderThan ago, and returns their names. The prefix may
// not be empty.
func PruneUsers(st *store.Store, prefix string, olderThan time.Duration) ([]string, error) {
	if strings.TrimSpace(prefix) == "" {
		return nil, errors.New("a name prefix is required")
	}
	cutoff := store.Now() - int64(olderThan/time.Second)
	pattern := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix) + "%"
	rows, err := st.DB.Query(`SELECT name FROM users WHERE name COLLATE "C" ILIKE ? ESCAPE '\' AND created<=? ORDER BY name`, pattern, cutoff)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		// LIKE ignores case; the prefix must match exactly.
		if strings.HasPrefix(n, prefix) {
			names = append(names, n)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var deleted []string
	for _, n := range names {
		if err := DeleteUser(st, n); err != nil {
			return deleted, fmt.Errorf("delete %s: %w", n, err)
		}
		deleted = append(deleted, n)
	}
	return deleted, nil
}

// ownedIDs is a kind of id (a set of userColumns) and the query that lists
// the ids of that kind something owns, given its id in every "?".
type ownedIDs struct{ set, query string }

// userOwned names, for each kind of id an account owns, the query that lists
// them. Every table column listed in userColumns is then cleared of those ids.
var userOwned = []ownedIDs{
	{"volume", `SELECT id FROM volumes WHERE user_id=?`},
	{"share", `SELECT id FROM shares WHERE volume_id IN (SELECT id FROM volumes WHERE user_id=?)`},
	{"shareurl", `SELECT id FROM share_urls WHERE share_id IN (SELECT id FROM shares WHERE volume_id IN (SELECT id FROM volumes WHERE user_id=?))`},
	{"address", `SELECT id FROM addresses WHERE user_id=?`},
	{"key", `SELECT id FROM user_keys WHERE user_id=? UNION SELECT id FROM address_keys WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`},
	{"session", `SELECT uid FROM sessions WHERE user_id=?`},
	{"revision", `SELECT id FROM revisions WHERE volume_id IN (SELECT id FROM volumes WHERE user_id=?)`},
	{"link", `SELECT id FROM links WHERE volume_id IN (SELECT id FROM volumes WHERE user_id=?)`},
	{"docthread", `SELECT id FROM doc_threads WHERE volume_id IN (SELECT id FROM volumes WHERE user_id=?)`},
}

// deleteRank orders the deletes so that a row goes before the rows its
// foreign keys point at (Postgres checks them per statement). Unlisted
// tables reference nothing that is deleted later.
var deleteRank = map[string]int{
	"links": 5, "share_urls": 5, "address_keys": 5, "user_keys": 5, "sessions": 5,
	"shares": 6, "addresses": 7, "volumes": 8, "users": 9,
	// Not a foreign key: row-level security reaches upload_activity through
	// its revision, so under a tenant scope it must go first.
	"upload_activity": -1,
}

// userColumns maps "table.column" to the id set whose rows are removed. A
// test checks that every table with one of these column names is listed, so
// a new table can't be forgotten.
var userColumns = map[string]string{
	"users.id": "user", "user_keys.user_id": "user", "addresses.user_id": "user", "sessions.user_id": "user",
	"volumes.user_id": "user", "bookmarks.user_id": "user", "labels.user_id": "user", "contacts.user_id": "user",
	"contact_emails.user_id": "user", "user_events.user_id": "user", "user_snapshots.user_id": "user",
	"devices.user_id": "user", "drive_settings.user_id": "user", "recently_accessed.user_id": "user",
	"search_keys.user_id": "user", "search_extracts.user_id": "user", "search_issues.user_id": "user",
	"search_leases.user_id": "user", "photo_volumes.user_id": "user", "session_forks.user_id": "user",
	"user_settings.user_id": "user", "totp.user_id": "user", "totp_recovery_codes.user_id": "user",
	"fido2_keys.user_id": "user", "mnemonics.user_id": "user", "mnemonic_keys.user_id": "user",
	"recovery_secrets.user_id": "user", "session_recovery.user_id": "user", "doc_recents.user_id": "user",
	"members.user_id": "user", "invitations.invitee_user_id": "user", "org_join_tokens.user_id": "user", "doc_comments.author_user_id": "user",
	"activity_settings.user_id": "user", "favorites.user_id": "user", "auth_devices.user_id": "user", "sso_logins.user_id": "user",
	"nextcloud_migrations.user_id": "user", "chat_recovery.user_id": "user", "sso_subjects.user_id": "user",
	"calendar_holiday_offers.user_id": "user", "password_reset_codes.user_id": "user",
	"delegated_accesses.source_user_id": "user", "delegated_accesses.target_user_id": "user",
	"calendars.owner_user_id": "user", "calendar_members.user_id": "user", "calendar_user_settings.user_id": "user",
	"calendar_members.address_id": "address", "calendar_invitations.invitee_user_id": "user",
	"calendar_invitations.invitee_address_id": "address", "calendar_invitations.inviter_address_id": "address",
	"calendar_held_invites.invitee_user_id": "user", "calendar_held_invites.sender_user_id": "user",
	"calendar_held_invites.invitee_address_id": "address",

	"volumes.id": "volume", "shares.volume_id": "volume", "links.volume_id": "volume", "revisions.volume_id": "volume",
	"blocks.volume_id": "volume", "events.volume_id": "volume", "devices.volume_id": "volume",
	"recently_accessed.volume_id": "volume", "search_extracts.volume_id": "volume", "search_issues.volume_id": "volume",
	"search_leases.volume_id": "volume", "photo_volumes.volume_id": "volume", "photos.volume_id": "volume",
	"albums.volume_id": "volume", "photo_tag_migrations.volume_id": "volume", "doc_commits.volume_id": "volume",
	"doc_updates.volume_id": "volume", "doc_locks.volume_id": "volume", "doc_threads.volume_id": "volume",
	"doc_recents.volume_id": "volume", "volume_usage.volume_id": "volume", "activity.volume_id": "volume",
	"favorites.volume_id": "volume", "office_rooms.volume_id": "volume", "office_log.volume_id": "volume",
	"office_members.volume_id": "volume",

	"invitations.share_id": "share", "external_invitations.share_id": "share", "members.share_id": "share",
	"share_urls.share_id": "share", "devices.share_id": "share",
	"public_sessions.share_url_id": "shareurl", "bookmarks.share_url_id": "shareurl",
	"share_url_emails.share_url_id": "shareurl", "share_url_codes.share_url_id": "shareurl", "share_url_grants.share_url_id": "shareurl",

	"address_keys.address_id": "address", "address_settings.address_id": "address", "kt_verified_epochs.address_id": "address",
	"signed_key_lists.address_id": "address", "delegated_accesses.source_address_id": "address",
	"delegated_accesses.target_address_id": "address",
	"members.address_id":                   "address", "invitations.invitee_address_id": "address", "bookmarks.address_id": "address",

	"inactive_address_keys.key_id": "key", "recovery_secrets.key_id": "key", "mnemonic_keys.key_id": "key",
	"delegated_accesses.signature_key_id": "key",

	"session_info.uid": "session", "session_limits.uid": "session", "session_scope_2fa.uid": "session",
	"session_recovery.uid": "session",

	"upload_activity.revision_id": "revision", "blocks.revision_id": "revision", "search_extracts.revision_id": "revision",
	"photo_tags.link_id": "link", "public_created.link_id": "link", "album_photos.album_id": "link",
	"album_photos.link_id": "link", "photos.link_id": "link", "photos.main_link_id": "link", "albums.link_id": "link",
	"albums.cover_link_id": "link", "doc_comments.thread_id": "docthread",
}

// userColumnsIgnored are columns with a checked name that never hold an id
// of the deleted account's (or hold ids that are not the account's to delete).
var userColumnsIgnored = map[string]bool{
	// A session's sign-in (org_session_limits.go): another session of the
	// same account, whose session_info row goes with session_info.uid.
	"session_info.sign_in_uid": true,
	// The ids of the keys that sign the audit log (audit_sign.go).
	"audit_chain_heads.key_id":        true,
	"audit_chain_heads.anchor_key_id": true,
	"audit_checkpoints.key_id":        true,
	"audit_signing_key.key_id":        true,
	"org_members.user_id":             true, // refused below
	// The administrator who opened a member's session (authAsMember): an
	// account still in an organization is not deleted (above), and leaving
	// it or being removed ended those sessions (endSessionsOpenedAsMembers).
	"session_info.admin_user_id": true, "session_forks.admin_user_id": true,
	// A hold on the account refuses the delete (org_holds.go); the hold
	// itself stays in the organization's list.
	"legal_holds.member_user_id": true,
	// Rows of auth_devices go by user_id.
	"auth_devices.activation_address_id": true, "auth_devices.session_uid": true,
	"sso_logins.guest_uid": true, // an unfinished sign-in, gone within the hour
	"links.id":             true, // covered by links.volume_id
	"shares.id":            true, "share_urls.id": true, "addresses.id": true, "user_keys.id": true,
	"address_keys.id": true, "sessions.uid": true, "revisions.id": true, "doc_threads.id": true,
	"guest_sessions.uid": true, "public_created.uid": true, "revisions.public_uid": true, "public_sessions.uid": true,
	"org_address_keys.key_id": true,
	// Emptied with their calendar by deleteUserCalendars; an attendee's
	// copy lives in the attendee's own calendar.
	"calendar_events.uid": true, "calendar_events.address_id": true, "org_member_keys.key_id": true,
	// A calendar key's ID, emptied with the calendar.
	"calendar_subscriptions.key_id": true,
	"bookmarks.address_key_id":      true, "shares.address_id": true, "shares.address_key_id": true,
	"shares.link_id": true, "devices.link_id": true, "events.link_id": true, "activity.link_id": true, "revisions.link_id": true,
	"recently_accessed.link_id": true, "favorites.link_id": true, "search_extracts.link_id": true, "search_issues.link_id": true,
	"search_leases.link_id": true, "doc_commits.link_id": true, "doc_updates.link_id": true,
	"doc_locks.link_id": true, "doc_threads.link_id": true, "doc_recents.link_id": true,
	"office_rooms.link_id": true, "office_log.link_id": true, "office_members.link_id": true,
	// A member of an office room: the room goes with its volume, and the
	// member with its connection.
	"office_members.user_id":            true,
	"photo_tag_migrations.last_link_id": true, "volumes.share_id": true, "links.active_revision_id": true,
	"search_issues.revision_id": true, "org_members.org_key_signature_address_id": true,
	"org_members.org_key_encryption_address_id": true, "session_info.parent_uid": true, "session_forks.parent_uid": true,
}

func deleteUserTx(tx *sql.Tx, userID string) error {
	if err := refuseIfUserHeld(tx, userID); err != nil {
		return err
	}
	var orgs int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM org_members WHERE user_id=?`, userID).Scan(&orgs); err != nil {
		return err
	}
	if orgs > 0 {
		return errors.New("the user is in an organization; remove them from it first")
	}
	return deleteUserData(tx, userID, false)
}

// deleteUserData deletes everything the account owns and, unless keepUser,
// its users row too. With keepUser the caller deletes that row once it has
// removed what still refers to it (its organization membership).
func deleteUserData(tx *sql.Tx, userID string, keepUser bool) error {
	if err := deleteUserCalendars(context.TODO(), tx, userID); err != nil {
		return fmt.Errorf("calendars: %w", err)
	}
	sets := map[string][]any{"user": {userID}}
	if err := collectOwnedIDs(tx, userOwned, userID, sets); err != nil {
		return err
	}
	var skip func(string) bool
	if keepUser {
		skip = func(tc string) bool { return tc == "users.id" }
	}
	return deleteOwnedRows(tx, sets, skip)
}

// collectOwnedIDs adds to sets the ids each query of owned lists for id.
func collectOwnedIDs(tx *sql.Tx, owned []ownedIDs, id string, sets map[string][]any) error {
	for _, o := range owned {
		args := make([]any, strings.Count(o.query, "?"))
		for i := range args {
			args[i] = id
		}
		rows, err := tx.Query(o.query, args...)
		if err != nil {
			return fmt.Errorf("%s ids: %w", o.set, err)
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return err
			}
			sets[o.set] = append(sets[o.set], v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// deleteOwnedRows deletes, from every column of userColumns, the rows that
// hold an id of its set in sets, in deleteRank order. Columns that skip
// reports are left alone.
func deleteOwnedRows(tx *sql.Tx, sets map[string][]any, skip func(tableColumn string) bool) error {
	cols := make([]string, 0, len(userColumns))
	for tc := range userColumns {
		if skip == nil || !skip(tc) {
			cols = append(cols, tc)
		}
	}
	sort.Slice(cols, func(i, j int) bool {
		ti, _, _ := strings.Cut(cols[i], ".")
		tj, _, _ := strings.Cut(cols[j], ".")
		if deleteRank[ti] != deleteRank[tj] {
			return deleteRank[ti] < deleteRank[tj]
		}
		return cols[i] < cols[j]
	})
	for _, tc := range cols {
		ids := sets[userColumns[tc]]
		table, col, _ := strings.Cut(tc, ".")
		for len(ids) > 0 {
			n := min(len(ids), 500)
			q := fmt.Sprintf(`DELETE FROM %s WHERE %s IN (?%s)`, table, col, strings.Repeat(",?", n-1))
			if _, err := tx.Exec(q, ids[:n]...); err != nil {
				return fmt.Errorf("%s: %w", tc, err)
			}
			ids = ids[n:]
		}
	}
	return nil
}

// UserColumnCovered reports whether DeleteUser clears or deliberately skips
// table.column (for the schema coverage test).
func UserColumnCovered(tableColumn string) bool {
	_, ok := userColumns[tableColumn]
	return ok || userColumnsIgnored[tableColumn]
}
