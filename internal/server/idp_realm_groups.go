package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Groups and roles from the realm (docs/admin.md, "Our single sign-on").
//
// The realm decides who is in the organization (idp_realm.go). With these
// settings it also decides:
//
//   - Roles. Members of the realm's admin group hold the Owner role, of
//     user_admin_group User Admin, of security_admin_group Security Admin.
//     Someone in several holds all of them. The realm only manages the
//     administrators it made (org_members.admin_by_idp): administrators
//     chosen in the web app and the owner are never changed, and in Drive
//     the roles of a realm-made administrator are read-only. A realm cannot
//     hand out the organization key: a member who gets a role that needs it
//     waits until an administrator who has the key grants it in the web app,
//     and a member left with only Security Admin loses their copy.
//   - Teams. Each direct subgroup of team_group is a team, with the
//     organization's members who are in that subgroup. These teams belong to
//     the organization's owner, are read-only in Drive (they change in the
//     realm), and, unlike teams made in Drive, do not take in their owner:
//     sharing with one invites exactly its members.
//
// Only enabled realm users whose address is an active member's primary
// address count, so the realm can neither add strangers to a team nor raise
// someone outside the organization. A configured group the realm does not
// have changes nothing and is reported as the sync's error, so that a
// renamed group never demotes every administrator.
//
// Organization policy (sharing, public links, watermark, key profile,
// storage) stays in Drive on purpose: Drive checks those values, asks for
// confirmation before removing access, and records who changed them.

// maxRealmTeams caps the teams one realm makes.
const maxRealmTeams = 500

// maxRealmTeamName caps a team's name, in characters.
const maxRealmTeamName = 100

// realmTeamColor is the colour of teams from the realm.
const realmTeamColor = "#5252cc"

var errRealmManaged = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"This is managed in your organization's sign-in service, not in Drive")

type realmMember struct {
	id, userID, email string
	role, keyState    int
	byIdP             bool
}

// syncRealmRoles gives the members in the realm's role groups their roles.
func (s *Server) syncRealmRoles(ctx context.Context, orgID, realm string, enabled map[string]bool, res *realmSyncResult) error {
	var groups [3]string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT admin_group, user_admin_group, security_admin_group FROM org_realms WHERE org_id=?`, orgID).
		Scan(&groups[0], &groups[1], &groups[2]); err != nil {
		return err
	}
	if groups == [3]string{} {
		return nil
	}
	roleOf := [3]string{roleOwner, roleUserAdmin, roleSecurityAdmin}
	want := map[string]map[string]bool{}
	for i, name := range groups {
		if name == "" {
			continue
		}
		users, err := s.cfg.Keycloak.GroupMembers(ctx, realm, name)
		if errors.Is(err, keycloak.ErrNotFound) {
			return errors.New("the realm has no group named " + name + "; roles were not changed")
		}
		if err != nil {
			return err
		}
		for _, u := range users {
			e := strings.ToLower(u.Email)
			if e == "" || !u.Enabled || !u.EmailVerified || !enabled[e] {
				continue
			}
			if want[e] == nil {
				want[e] = map[string]bool{}
			}
			want[e][roleOf[i]] = true
		}
	}
	rows, err := s.st.DB.QueryContext(ctx, `SELECT m.id, u.id, a.email, m.role, m.org_key_state, m.admin_by_idp FROM org_members m
		JOIN users u ON u.id=m.user_id JOIN addresses a ON a.user_id=u.id AND a.ord=1
		WHERE m.org_id=? AND m.owner=0 AND m.state=1 AND u.sso=1 ORDER BY m.id`, orgID)
	if err != nil {
		return err
	}
	var members []realmMember
	for rows.Next() {
		var m realmMember
		if err := rows.Scan(&m.id, &m.userID, &m.email, &m.role, &m.keyState, &m.byIdP); err != nil {
			rows.Close()
			return err
		}
		members = append(members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A role group that answers with nobody while the realm's
	// administrators hold its role is more likely a broken answer than
	// everyone leaving at once: demoting them would take their copy of
	// the organization key and hand over their shared drives.
	for i, name := range groups {
		if name == "" {
			continue
		}
		someone := false
		for _, w := range want {
			someone = someone || w[roleOf[i]]
		}
		if someone {
			continue
		}
		var holders int
		if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members m JOIN org_role_assignments r ON r.member_id=m.id
			WHERE m.org_id=? AND m.admin_by_idp=1 AND r.role_id=?`, orgID, roleOf[i]).Scan(&holders); err != nil {
			return err
		}
		if holders > 0 {
			if confirmed, err := s.seenEmptyTwice(ctx, orgID, "role:"+url.QueryEscape(name)); err != nil || !confirmed {
				if err == nil {
					err = errors.New("the realm group " + name + " answered with nobody; roles are changed only if the next sync says so too")
				}
				return err
			}
		}
	}
	if err := s.forgetEmpty(ctx, orgID, "role:"); err != nil {
		return err
	}
	var held []string
	for _, m := range members {
		w := want[strings.ToLower(m.email)]
		if !m.byIdP && (m.role == memberRoleAdmin || len(w) == 0) {
			continue // chosen in the web app, or a member the realm gives nothing
		}
		var action string
		err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
			// The web app may have changed the member since the list was
			// read: go by the row as it is now.
			var now realmMember
			now.id, now.userID, now.email = m.id, m.userID, m.email
			var state int
			err := tx.QueryRow(`SELECT role, org_key_state, admin_by_idp, state FROM org_members WHERE id=?`, m.id).Scan(&now.role, &now.keyState, &now.byIdP, &state)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && state != memberStateEnabled) {
				return nil
			}
			if err != nil {
				return err
			}
			if !now.byIdP && (now.role == memberRoleAdmin || len(w) == 0) {
				return nil
			}
			action, err = applyRealmRoles(tx, orgID, now, w)
			if err != nil || action == "" {
				return err
			}
			if err := addUserEvent(tx, m.userID, userEventUser); err != nil {
				return err
			}
			if err := s.notifyOrg(tx, orgID); err != nil {
				return err
			}
			return appendAuditTx(tx, auditRecord{tenant: orgID, user: "sso", action: action, target: "user=" + m.email + ",roles=" + strings.Join(sortedKeys(w), " ")})
		})
		if errors.Is(err, errHoldsSharedDrive) {
			held = append(held, m.email)
			continue
		}
		if err != nil {
			return err
		}
		switch action {
		case "sso.member_promoted":
			res.promoted++
		case "sso.member_demoted":
			res.demoted++
		case "sso.member_roles_changed":
			res.rolesChanged++
		}
	}
	if len(held) > 0 {
		return errors.New("not demoted, because they hold a shared drive no other administrator is in: " + strings.Join(held, ", "))
	}
	return nil
}

// applyRealmRoles makes a member's roles exactly w, and reports what it did
// (empty: nothing).
func applyRealmRoles(tx *sql.Tx, orgID string, m realmMember, w map[string]bool) (string, error) {
	if len(w) == 0 {
		if m.role != memberRoleAdmin {
			_, err := tx.Exec(`UPDATE org_members SET admin_by_idp=0 WHERE id=?`, m.id)
			return "", err
		}
		if err := handOverHeldVolumes(context.TODO(), tx, orgID, m.userID); err != nil {
			return "", err
		}
		if err := demoteMember(tx, m.id); err != nil {
			return "", err
		}
		if _, err := tx.Exec(`DELETE FROM org_role_assignments WHERE member_id=?`, m.id); err != nil {
			return "", err
		}
		_, err := tx.Exec(`UPDATE org_members SET admin_by_idp=0 WHERE id=?`, m.id)
		return "sso.member_demoted", err
	}
	needKey := false
	for id := range w {
		if r, ok := findRole(id); ok && r.orgKey {
			needKey = true
		}
	}
	stored, err := storedRoles(tx, m.id)
	if err != nil {
		return "", err
	}
	same := len(stored) == len(w)
	for id := range stored {
		same = same && w[id]
	}
	keyOK := (needKey && m.keyState != orgKeyNone) || (!needKey && m.keyState == orgKeyNone)
	if m.role == memberRoleAdmin && m.byIdP && same && keyOK {
		return "", nil
	}
	action := "sso.member_roles_changed"
	switch {
	case m.role != memberRoleAdmin:
		action = "sso.member_promoted"
		state := orgKeyNone
		if needKey {
			state = orgKeyMissing
		}
		if _, err := tx.Exec(`UPDATE org_members SET role=?, org_key_state=? WHERE id=?`, memberRoleAdmin, state, m.id); err != nil {
			return "", err
		}
	case !needKey && m.keyState != orgKeyNone:
		// Security Admin alone does not need the organization key, so
		// they no longer keep a copy of it.
		if _, err := tx.Exec(`UPDATE org_members SET org_key_state=0, org_key_token=NULL, org_key_signature=NULL,
			org_key_signature_address_id=NULL, org_key_encryption_address_id=NULL WHERE id=?`, m.id); err != nil {
			return "", err
		}
	case needKey && m.keyState == orgKeyNone:
		if _, err := tx.Exec(`UPDATE org_members SET org_key_state=? WHERE id=?`, orgKeyMissing, m.id); err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(`DELETE FROM org_role_assignments WHERE member_id=?`, m.id); err != nil {
		return "", err
	}
	now := store.Now()
	for _, id := range sortedKeys(w) {
		created := now
		if c, ok := stored[id]; ok {
			created = c
		}
		if _, err := tx.Exec(`INSERT INTO org_role_assignments(member_id, role_id, created) VALUES(?,?,?)`, m.id, id, created); err != nil {
			return "", err
		}
	}
	_, err = tx.Exec(`UPDATE org_members SET admin_by_idp=1 WHERE id=?`, m.id)
	return action, err
}

// seenEmptyTwice records that key answered empty, and reports whether the
// sync before said so too.
func (s *Server) seenEmptyTwice(ctx context.Context, orgID, key string) (bool, error) {
	var seen string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT empty_seen FROM org_realms WHERE org_id=?`, orgID).Scan(&seen); err != nil {
		return false, err
	}
	for _, k := range strings.Fields(seen) {
		if k == key {
			return true, nil
		}
	}
	_, err := s.st.DB.ExecContext(ctx, `UPDATE org_realms SET empty_seen=? WHERE org_id=?`, strings.TrimSpace(seen+" "+key), orgID)
	return false, err
}

// forgetEmpty clears the empty answers recorded under prefix, once a sync
// acted on them or saw people again.
func (s *Server) forgetEmpty(ctx context.Context, orgID, prefix string) error {
	var seen string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT empty_seen FROM org_realms WHERE org_id=?`, orgID).Scan(&seen); err != nil {
		return err
	}
	var kept []string
	for _, k := range strings.Fields(seen) {
		if !strings.HasPrefix(k, prefix) {
			kept = append(kept, k)
		}
	}
	if len(kept) == len(strings.Fields(seen)) {
		return nil
	}
	_, err := s.st.DB.ExecContext(ctx, `UPDATE org_realms SET empty_seen=? WHERE org_id=?`, strings.Join(kept, " "), orgID)
	return err
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type realmTeam struct {
	key, name string
	emails    []string
}

// syncRealmTeams makes a team of each subgroup of the realm's team group.
// Without a team group, the teams made before stay as ordinary teams of the
// owner.
func (s *Server) syncRealmTeams(ctx context.Context, orgID, realm string, enabled map[string]bool, res *realmSyncResult) error {
	// The sync runs for the organization, not for one request: its team
	// groups belong to its owner and members (labels, contact groups).
	ctx = store.System(ctx, "realm sync: one organization's team groups")
	var group string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT team_group FROM org_realms WHERE org_id=?`, orgID).Scan(&group); err != nil {
		return err
	}
	prefix := orgID + ":"
	if group == "" {
		// The release and its audit event in one transaction, so the
		// event goes through the chain.
		return s.st.TxContext(ctx, func(tx *sql.Tx) error {
			r, err := tx.Exec(`UPDATE labels SET realm_group='' WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n > 0 {
				return appendAuditTx(tx, auditRecord{tenant: orgID, user: "sso", action: "sso.teams_released", target: fmt.Sprintf("teams=%d", n)})
			}
			return nil
		})
	}
	var owner string
	err := s.st.DB.QueryRowContext(ctx, `SELECT user_id FROM org_members WHERE org_id=? AND owner=1 AND state=1 AND user_id IS NOT NULL`, orgID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("the organization has no owner to keep its teams; teams were not changed")
	}
	if err != nil {
		return err
	}
	kc := s.cfg.Keycloak
	parent, err := kc.TopGroup(ctx, realm, group)
	if errors.Is(err, keycloak.ErrNotFound) {
		return errors.New("the realm has no group named " + group + "; teams were not changed")
	}
	if err != nil {
		return err
	}
	children, err := kc.SubGroups(ctx, realm, parent.ID, maxRealmTeams)
	if err != nil {
		return err
	}
	inOrg := map[string]bool{}
	// Only single sign-on members: the realm vouches for them alone.
	rows, err := s.st.DB.QueryContext(ctx, `SELECT a.email FROM org_members m JOIN users u ON u.id=m.user_id AND u.suspended=0 AND u.sso=1
		JOIN addresses a ON a.user_id=u.id AND a.ord=1 WHERE m.org_id=? AND m.state=1`, orgID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return err
		}
		inOrg[strings.ToLower(e)] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var teams []realmTeam
	for _, g := range children {
		name, ok := realmTeamName(g.Name)
		if !ok || g.ID == "" {
			continue // a name the apps could not show safely
		}
		users, err := kc.Members(ctx, realm, g.ID)
		if err != nil {
			return fmt.Errorf("reading the members of %s: %w", g.Name, err)
		}
		seen := map[string]bool{}
		var emails []string
		for _, u := range users {
			e := strings.ToLower(u.Email)
			if e != "" && u.Enabled && u.EmailVerified && enabled[e] && inOrg[e] && !seen[e] {
				seen[e] = true
				emails = append(emails, e)
			}
		}
		sort.Strings(emails)
		teams = append(teams, realmTeam{key: prefix + g.ID, name: name, emails: emails})
	}
	var existing int
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM labels WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix).Scan(&existing); err != nil {
		return err
	}
	if len(teams) == 0 && existing > 0 {
		if confirmed, err := s.seenEmptyTwice(ctx, orgID, "teams"); err != nil || !confirmed {
			if err == nil {
				err = errors.New("the realm group " + group + " answered with no subgroups; teams are removed only if the next sync says so too")
			}
			return err
		}
	}
	if err := s.forgetEmpty(ctx, orgID, "teams"); err != nil {
		return err
	}
	var changes []string
	err = s.st.TxContext(ctx, func(tx *sql.Tx) error {
		changes = changes[:0]
		keep := map[string]bool{}
		for _, t := range teams {
			// A name the owner already uses for a group of their own would
			// be mistaken for it.
			var clash int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM labels WHERE user_id=? AND type=? AND name=? AND realm_group<>?`,
				owner, contactGroupLabelType, t.name, t.key).Scan(&clash); err != nil {
				return err
			}
			if clash > 0 {
				continue
			}
			keep[t.key] = true
			added, removed, changed, err := upsertRealmTeam(ctx, tx, owner, t)
			if err != nil {
				return err
			}
			if changed {
				changes = append(changes, t.name)
				if err := appendAuditTx(tx, auditRecord{tenant: orgID, user: "sso", action: "sso.team_synced",
					target: fmt.Sprintf("team=%s,added=%s,removed=%s", t.name, strings.Join(added, " "), strings.Join(removed, " "))}); err != nil {
					return err
				}
			}
		}
		rows, err := tx.Query(`SELECT id, name, realm_group FROM labels WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix)
		if err != nil {
			return err
		}
		type gone struct{ id, name string }
		var drop []gone
		for rows.Next() {
			var g gone
			var key string
			if err := rows.Scan(&g.id, &g.name, &key); err != nil {
				rows.Close()
				return err
			}
			if !keep[key] {
				drop = append(drop, g)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, g := range drop {
			if err := notifyGroup(ctx, tx, g.id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM labels WHERE id=?`, g.id); err != nil {
				return err
			}
			changes = append(changes, g.name)
			if err := appendAuditTx(tx, auditRecord{tenant: orgID, user: "sso", action: "sso.team_removed", target: "team=" + g.name}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		res.teamsChanged += len(changes)
	}
	return err
}

// realmTeamName is a realm group's name as a team's, if the apps can show
// it safely: no control or format characters (bidirectional overrides,
// zero-width characters), something visible, and not too long.
func realmTeamName(raw string) (string, bool) {
	visible := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return "", false
		}
		if !unicode.IsSpace(r) {
			visible = true
		}
	}
	name := strings.TrimSpace(raw)
	if !visible || name == "" {
		return "", false
	}
	if utf8.RuneCountInString(name) > maxRealmTeamName {
		name = strings.TrimSpace(string([]rune(name)[:maxRealmTeamName]))
	}
	return name, true
}

// upsertRealmTeam stores one team from the realm, and reports who joined
// and left it and whether anything changed.
func upsertRealmTeam(ctx context.Context, tx *sql.Tx, owner string, t realmTeam) (added, removed []string, changed bool, err error) {
	changed, err = upsertRealmTeamRow(ctx, tx, owner, t, &added, &removed)
	return
}

func upsertRealmTeamRow(ctx context.Context, tx *sql.Tx, owner string, t realmTeam, added, removed *[]string) (bool, error) {
	var id, user, name string
	err := tx.QueryRow(`SELECT id, user_id, name FROM labels WHERE realm_group=? AND type=?`, t.key, contactGroupLabelType).Scan(&id, &user, &name)
	created := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id = store.NewID()
		var ord int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(ord),0)+1 FROM labels WHERE user_id=?`, owner).Scan(&ord); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO labels(id,user_id,parent_id,name,type,color,ord,notify,expanded,sticky,team,realm_group) VALUES(?,?,NULL,?,?,?,?,1,0,0,1,?)`,
			id, owner, t.name, contactGroupLabelType, realmTeamColor, ord, t.key); err != nil {
			return false, err
		}
		created = true
	case err != nil:
		return false, err
	}
	old, err := store.GroupMembers(ctx, tx, id)
	if err != nil {
		return false, err
	}
	same := !created && user == owner && name == t.name && len(old) == len(t.emails)
	for i := 0; same && i < len(old); i++ {
		same = old[i] == t.emails[i]
	}
	if same {
		return false, nil
	}
	was := map[string]bool{}
	for _, e := range old {
		was[e] = true
	}
	is := map[string]bool{}
	for _, e := range t.emails {
		is[e] = true
		if !was[e] {
			*added = append(*added, e)
		}
	}
	for _, e := range old {
		if !is[e] {
			*removed = append(*removed, e)
		}
	}
	if !created && user != owner {
		// The organization has a new owner: tell the old one their copy
		// is gone.
		if err := addUserEventTarget(tx, user, userEventContacts, id); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`UPDATE labels SET user_id=?, name=?, team=1 WHERE id=?`, owner, t.name, id); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM contact_group_members WHERE label_id=?`, id); err != nil {
		return false, err
	}
	for _, e := range t.emails {
		if _, err := tx.Exec(`INSERT INTO contact_group_members(label_id,email) VALUES(?,?)`, id, e); err != nil {
			return false, err
		}
	}
	// The people who left are told too, so their apps drop the team.
	return true, notifyGroupOf(ctx, tx, id, owner, old...)
}
