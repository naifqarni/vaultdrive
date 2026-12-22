package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Storage tiers from the realm (org_storage_tiers.go, docs/scim.md).
//
// With org_realms.storage_group set, each direct subgroup of that realm
// group whose name is a storage tier in Drive puts its members on that tier:
// group "Storage" with subgroups "Standard" and "Power users". Someone in
// several gets the largest. The realm only chooses among the tiers; their
// sizes are set in Drive, where they are checked and audited. Subgroups that
// name no tier change nothing and are reported as the sync's error. As with
// teams, a group that suddenly answers with nobody is believed only when
// the next sync says so too.

// syncRealmStorage puts the organization's single sign-on members on the
// storage tiers the realm's storage group gives them.
func (s *Server) syncRealmStorage(ctx context.Context, orgID, realm string, enabled map[string]bool, res *realmSyncResult) error {
	var group string
	if err := s.st.DB.QueryRowContext(ctx, `SELECT storage_group FROM org_realms WHERE org_id=?`, orgID).Scan(&group); err != nil {
		return err
	}
	var had int
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM org_members WHERE org_id=? AND realm_storage_tier<>''`, orgID).Scan(&had); err != nil {
		return err
	}
	if group == "" {
		if had == 0 {
			return nil
		}
		// No storage group any more: the members go to their other tier, if
		// any, or keep the storage they have.
		return s.setRealmTiers(ctx, orgID, map[string]string{}, res)
	}
	kc := s.cfg.Keycloak
	parent, err := kc.TopGroup(ctx, realm, group)
	if errors.Is(err, keycloak.ErrNotFound) {
		return errors.New("the realm has no group named " + group + "; storage was not changed")
	}
	if err != nil {
		return err
	}
	children, err := kc.SubGroups(ctx, realm, parent.ID, maxStorageTiers)
	if err != nil {
		return err
	}
	tiers, err := orgTiers(s.st.DB, orgID)
	if err != nil {
		return err
	}
	byKey := map[string]storageTier{}
	for _, t := range tiers {
		byKey[t.key] = t
	}
	// larger reports whether tier a gives more than tier b, by name when
	// they are the same size, so that the answer never depends on order.
	larger := func(a, b string) bool {
		if byKey[a].maxSpace != byKey[b].maxSpace {
			return byKey[a].maxSpace > byKey[b].maxSpace
		}
		return a < b
	}
	want := map[string]string{} // address -> tier
	var unknown []string
	for _, g := range children {
		key := tierKey(g.Name)
		if _, ok := byKey[key]; !ok || g.ID == "" {
			if name, ok := realmTeamName(g.Name); ok {
				unknown = append(unknown, name)
			}
			continue
		}
		users, err := kc.Members(ctx, realm, g.ID)
		if err != nil {
			return errors.New("reading the members of " + g.Name + ": " + err.Error())
		}
		for _, u := range users {
			e := strings.ToLower(u.Email)
			if e == "" || !u.Enabled || !u.EmailVerified || !enabled[e] {
				continue
			}
			if cur, ok := want[e]; !ok || larger(key, cur) {
				want[e] = key
			}
		}
	}
	if len(want) == 0 && had > 0 {
		if confirmed, err := s.seenEmptyTwice(ctx, orgID, "storage"); err != nil || !confirmed {
			if err == nil {
				err = errors.New("the realm group " + group + " answered with nobody on a storage tier; storage changes only if the next sync says so too")
			}
			return err
		}
	}
	if err := s.forgetEmpty(ctx, orgID, "storage"); err != nil {
		return err
	}
	if err := s.setRealmTiers(ctx, orgID, want, res); err != nil {
		return err
	}
	if len(unknown) > 0 {
		return errors.New("subgroups of " + group + " that are no storage tier in Drive were left out: " + strings.Join(unknown, ", "))
	}
	return nil
}

// setRealmTiers records the realm's tier for each single sign-on member
// (by primary address; none for those missing from want) and applies the
// tiers, in one transaction: if the organization has no room for the
// result, nothing changes and the sync reports it.
func (s *Server) setRealmTiers(ctx context.Context, orgID string, want map[string]string, res *realmSyncResult) error {
	changed := 0
	// Storage counts what members store, which is the organization's data.
	ctx = store.WithScope(ctx, store.TenantScope(orgID))
	err := s.st.TxContext(ctx, func(tx *sql.Tx) error {
		changed = 0
		if err := store.Lock(tx, "org:"+orgID); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT m.id, a.email, m.realm_storage_tier FROM org_members m JOIN users u ON u.id=m.user_id AND u.sso=1
			JOIN addresses a ON a.user_id=u.id AND a.ord=1 WHERE m.org_id=? ORDER BY m.id`, orgID)
		if err != nil {
			return err
		}
		type row struct{ id, email, tier string }
		var list []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.email, &r.tier); err != nil {
				rows.Close()
				return err
			}
			r.email = strings.ToLower(r.email) // Go's folding: SQL's only knows ASCII
			list = append(list, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var growth int64
		for _, r := range list {
			if want[r.email] == r.tier {
				continue
			}
			if _, err := tx.Exec(`UPDATE org_members SET realm_storage_tier=? WHERE id=?`, want[r.email], r.id); err != nil {
				return err
			}
			ch, err := s.applyMemberTier(tx, orgID, r.id, auditRecord{user: "sso"})
			if err != nil {
				return err
			}
			growth += ch.growth
			changed++
		}
		return s.checkTierGrowth(tx, orgID, growth)
	})
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return errors.New("storage tiers from the realm were not applied: " + ae.Message)
		}
		return err
	}
	res.storageChanged += changed
	return nil
}
