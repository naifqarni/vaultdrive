package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Groups and roles from the realm (docs/admin.md, "Our single sign-on").
//
// The realm decides who is in the organization (org_realm.go). With these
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
			if e == "" || !u.Enabled || !enabled[e] {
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
	var held []string
	for _, m := range members {
		w := want[strings.ToLower(m.email)]
		if !m.byIdP && (m.role == memberRoleAdmin || len(w) == 0) {
			continue // chosen in the web app, or a member the realm gives nothing
		}
		var action string
		err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
			var err error
			action, err = applyRealmRoles(tx, orgID, m, w)
			if err != nil || action == "" {
				return err
			}
			if err := addUserEvent(tx, m.userID, userEventUser); err != nil {
				return err
			}
			if err := s.notifyOrg(tx, orgID); err != nil {
				return err
			}
			_, err = tx.Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id) VALUES(?,?,'sso','',?,?,'','')`,
				orgID, store.Now(), action, "user="+m.email+",roles="+strings.Join(sortedKeys(w), " "))
			return err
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
		if err := handOverHeldVolumes(tx, orgID, m.userID); err != nil {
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
	var group string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT team_group FROM org_realms WHERE org_id=?`, orgID).Scan(&group); err != nil {
		return err
	}
	prefix := orgID + ":"
	if group == "" {
		_, err := s.st.DB.ExecContext(ctx, `UPDATE labels SET realm_group='' WHERE realm_group<>'' AND substr(realm_group,1,?)=?`, len(prefix), prefix)
		return err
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
	rows, err := s.st.DB.QueryContext(ctx, `SELECT a.email FROM org_members m JOIN users u ON u.id=m.user_id AND u.suspended=0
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
		name := strings.TrimSpace(g.Name)
		if name == "" || g.ID == "" || strings.ContainsFunc(g.Name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			continue // a name the apps could not show safely
		}
		if utf8.RuneCountInString(name) > maxRealmTeamName {
			name = string([]rune(name)[:maxRealmTeamName])
		}
		users, err := kc.Members(ctx, realm, g.ID)
		if err != nil {
			return fmt.Errorf("reading the members of %s: %w", g.Name, err)
		}
		seen := map[string]bool{}
		var emails []string
		for _, u := range users {
			e := strings.ToLower(u.Email)
			if e != "" && u.Enabled && enabled[e] && inOrg[e] && !seen[e] {
				seen[e] = true
				emails = append(emails, e)
			}
		}
		sort.Strings(emails)
		teams = append(teams, realmTeam{key: prefix + g.ID, name: name, emails: emails})
	}
	return s.st.TxContext(ctx, func(tx *sql.Tx) error {
		keep := map[string]bool{}
		for _, t := range teams {
			keep[t.key] = true
			changed, err := upsertRealmTeam(tx, owner, t)
			if err != nil {
				return err
			}
			if changed {
				res.teamsChanged++
				if _, err := tx.Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id) VALUES(?,?,'sso','',?,?,'','')`,
					orgID, store.Now(), "sso.team_synced", fmt.Sprintf("team=%s,members=%d", t.name, len(t.emails))); err != nil {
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
			if err := notifyGroup(tx, g.id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM labels WHERE id=?`, g.id); err != nil {
				return err
			}
			res.teamsChanged++
			if _, err := tx.Exec(`INSERT INTO audit_events(tenant_id,time,actor_user,actor_session,action,target,client_ip,request_id) VALUES(?,?,'sso','',?,?,'','')`,
				orgID, store.Now(), "sso.team_removed", "team="+g.name); err != nil {
				return err
			}
		}
		return nil
	})
}

// upsertRealmTeam stores one team from the realm, and reports whether
// anything changed.
func upsertRealmTeam(tx *sql.Tx, owner string, t realmTeam) (bool, error) {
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
	old, err := groupMembers(tx, id)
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
	return true, notifyGroupOf(tx, id, owner, old...)
}
