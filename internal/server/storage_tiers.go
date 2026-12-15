package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Storage tiers (docs/scim.md, "Storage").
//
// The organization's identity provider decides which storage a member
// gets; Drive decides what that means. Administrators make named tiers in
// Drive ("Standard", 50 GiB; "Power users", 1 TiB), and the provider puts
// people in them:
//
//   - over SCIM, with the storageTier attribute of the vaultdrive extension
//     (scim.go). Entra ID fills it from an app role, Okta from the group
//     that assigned the app, Keycloak from a user attribute or a group
//     mapper;
//   - in our own single sign-on, with membership of a subgroup, named after
//     the tier, of the realm's storage group (syncRealmStorage).
//
// A tier the provider names that Drive does not have is refused, never
// guessed. A member the provider names no tier for gets the organization's
// default tier, if it has one and the member signs in through the provider;
// otherwise their storage stays as it is and the administrators set it by
// hand. While a member is on a tier, the tier sets their storage: changing it
// by hand is refused, so that two sources never fight. Someone in several
// realm subgroups gets the largest of their tiers.
//
// Drive stays the enforcer, as Google Workspace, Dropbox and Box do:
//
//   - every tier is checked against the organization's storage and the
//     license before it is given out, and a change that does not fit is
//     refused whole;
//   - lowering a tier never deletes anything. A member over their new
//     storage keeps every file and can read, download, move and delete
//     them; only new uploads are refused until they are under it again
//     (files.go, quotaLeft);
//   - the change reaches the member's open apps at once, through the
//     User event, with no sign-out;
//   - every change of a member's storage, and of a tier, is in the
//     organization's audit log.

const (
	maxStorageTiers    = 50
	maxStorageTierName = 64
)

type storageTier struct {
	key, name string
	maxSpace  int64
	isDefault bool
}

// tierKey is how a tier's name is matched: trimmed and in lower case.
func tierKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// validTierName checks a tier's name: letters, digits, spaces and - _ .
// only, so that no name can hide its real text (bidi or zero-width
// characters) or break a log line.
func validTierName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxStorageTierName {
		return "", false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '-' && r != '_' && r != '.' {
			return "", false
		}
	}
	return name, true
}

func loadTier(q querier, orgID, key string) (storageTier, bool, error) {
	t := storageTier{key: key}
	err := q.QueryRow(`SELECT name, max_space, is_default FROM storage_tiers WHERE org_id=? AND name_key=?`, orgID, key).
		Scan(&t.name, &t.maxSpace, &t.isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

func orgTiers(q querier, orgID string) ([]storageTier, error) {
	rows, err := q.Query(`SELECT name_key, name, max_space, is_default FROM storage_tiers WHERE org_id=? ORDER BY max_space, name_key`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []storageTier
	for rows.Next() {
		var t storageTier
		if err := rows.Scan(&t.key, &t.name, &t.maxSpace, &t.isDefault); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func defaultTier(q querier, orgID string) (string, error) {
	var key string
	err := q.QueryRow(`SELECT name_key FROM storage_tiers WHERE org_id=? AND is_default=1`, orgID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, err
}

// errUnknownTier names the tiers there are, for the provider's
// administrator, who sees the message in the provider's provisioning log.
func errUnknownTier(q querier, orgID, name string) error {
	tiers, err := orgTiers(q, orgID)
	if err != nil {
		return err
	}
	names := make([]string, len(tiers))
	for i, t := range tiers {
		names[i] = t.name
	}
	msg := "There is no storage tier named " + strconv.Quote(name) + " in Drive"
	if len(names) > 0 {
		msg += "; the tiers are: " + strings.Join(names, ", ")
	} else {
		msg += "; an administrator makes tiers in Drive first"
	}
	return scimErr(http.StatusBadRequest, "invalidValue", msg)
}

// wantedTier is the tier a member's account should be on: the one their
// provisioned entry names, else the one the realm puts them in, else the
// default for members who sign in through the provider. Empty: none.
func wantedTier(q querier, orgID, userID, realmTier string, sso bool) (string, error) {
	// Entries are keyed by the address in lower case (Go's, not SQL's,
	// which only folds ASCII); the first of the member's addresses with a
	// tier counts.
	rows, err := q.Query(`SELECT email FROM addresses WHERE user_id=? ORDER BY ord`, userID)
	if err != nil {
		return "", err
	}
	var addrs []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			rows.Close()
			return "", err
		}
		addrs = append(addrs, strings.ToLower(e))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	var explicit string
	for _, a := range addrs {
		err := q.QueryRow(`SELECT storage_tier FROM scim_users WHERE org_id=? AND user_name=?`, orgID, a).Scan(&explicit)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if explicit != "" {
			break
		}
	}
	switch {
	case explicit != "":
		return tierKey(explicit), nil
	case realmTier != "":
		return realmTier, nil
	case !sso:
		return "", nil
	}
	return defaultTier(q, orgID)
}

// tierForNewMember is the storage that a provisioned address gets at its
// first single sign-on (sso.go): its entry's tier, else the default.
func tierForNewMember(q querier, orgID, email string) (storageTier, bool, error) {
	var key string
	err := q.QueryRow(`SELECT storage_tier FROM scim_users WHERE org_id=? AND user_name=?`, orgID, strings.ToLower(email)).Scan(&key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return storageTier{}, false, err
	}
	if key = tierKey(key); key == "" {
		if key, err = defaultTier(q, orgID); err != nil || key == "" {
			return storageTier{}, false, err
		}
	}
	return loadTier(q, orgID, key)
}

// tierChange is what applyMemberTier did, for the caller's capacity check.
type tierChange struct {
	growth int64 // bytes added to the member's storage; negative if taken
}

// applyMemberTier puts a member's account on the tier it should be on. It
// does not check the organization's room: the caller does that once for
// all the members it changed (checkTierGrowth), so that a change is refused
// whole. actor is who caused it, for the audit log.
func (s *Server) applyMemberTier(tx *sql.Tx, orgID, memberID string, actor auditRecord) (tierChange, error) {
	var ch tierChange
	var userID sql.NullString
	var current, realmTier string
	var sso, owner bool
	if err := tx.QueryRow(`SELECT m.user_id, m.storage_tier, m.realm_storage_tier, COALESCE(u.sso,0), m.owner FROM org_members m
		LEFT JOIN users u ON u.id=m.user_id WHERE m.id=? AND m.org_id=?`, memberID, orgID).Scan(&userID, &current, &realmTier, &sso, &owner); err != nil {
		return ch, err
	}
	if !userID.Valid {
		// An invitation: its storage is the one the administrator gave
		// it, and a tier applies at the next change once it is accepted.
		return ch, nil
	}
	var key string
	if !owner {
		// The owner's storage is never the provider's to set, as their
		// access is not (scim.go): a broken or hostile provider must not
		// lock them out of their own uploads.
		var err error
		if key, err = wantedTier(tx, orgID, userID.String, realmTier, sso); err != nil {
			return ch, err
		}
	}
	audit := func(action, target string) error {
		r := actor
		r.tenant, r.action, r.target = orgID, action, "member="+memberID+","+target
		return appendAuditTx(tx, r)
	}
	t, ok, err := loadTier(tx, orgID, key)
	if err != nil {
		return ch, err
	}
	if key == "" || !ok {
		if current == "" {
			return ch, nil
		}
		// No tier any more: the storage stays as it is, and is the
		// administrators' to change by hand again.
		if _, err := tx.Exec(`UPDATE org_members SET storage_tier='' WHERE id=?`, memberID); err != nil {
			return ch, err
		}
		return ch, audit("storage.tier_released", "tier="+current)
	}
	var old int64
	if err := tx.QueryRow(`SELECT max_space FROM users WHERE id=?`, userID.String).Scan(&old); err != nil {
		return ch, err
	}
	if old == t.maxSpace && current == key {
		return ch, nil
	}
	if _, err := tx.Exec(`UPDATE org_members SET storage_tier=? WHERE id=?`, key, memberID); err != nil {
		return ch, err
	}
	if old != t.maxSpace {
		if _, err := tx.Exec(`UPDATE users SET max_space=? WHERE id=?`, t.maxSpace, userID.String); err != nil {
			return ch, err
		}
		// The apps reload the user, and with it the storage, on this event.
		if err := addUserEvent(tx, userID.String, userEventUser); err != nil {
			return ch, err
		}
		ch.growth = t.maxSpace - old
	}
	target := "tier=" + key + ",max_space=" + strconv.FormatInt(t.maxSpace, 10) + ",previous=" + strconv.FormatInt(old, 10)
	used, err := s.usedSpace(tx, userID.String)
	if err != nil {
		return ch, err
	}
	if used > t.maxSpace {
		// Nothing is deleted: uploads stop until the member is under it.
		target += ",over_quota=1"
	}
	return ch, audit("storage.tier_applied", target)
}

// checkTierGrowth checks, after tier changes that added growth bytes in
// all, that the organization and the license still have room. A change
// that only takes storage away always fits, even in an organization that is
// over its storage already.
func (s *Server) checkTierGrowth(tx *sql.Tx, orgID string, growth int64) error {
	if growth <= 0 {
		return nil
	}
	p, err := s.orgPlan(tx, orgID)
	if err != nil {
		return err
	}
	_, assigned, err := orgAssignedSpace(tx, orgID, noMember)
	if err != nil {
		return err
	}
	if assigned > p.OrgMaxSpace {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "Not enough storage left in the organization for this tier")
	}
	return s.checkCapacityLicense(tx, orgID, growth, noMember)
}

// reapplyTiers puts every member of the organization on the tier they
// should be on, after a tier or the default changed.
func (s *Server) reapplyTiers(tx *sql.Tx, orgID string, actor auditRecord) error {
	rows, err := tx.Query(`SELECT id FROM org_members WHERE org_id=? AND user_id IS NOT NULL ORDER BY id`, orgID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var growth int64
	for _, id := range ids {
		ch, err := s.applyMemberTier(tx, orgID, id, actor)
		if err != nil {
			return err
		}
		growth += ch.growth
	}
	return s.checkTierGrowth(tx, orgID, growth)
}

// memberOnTier refuses a change of storage by hand for a member whose
// storage comes from a tier.
func memberOnTier(q querier, memberID string) error {
	var tier string
	if err := q.QueryRow(`SELECT storage_tier FROM org_members WHERE id=?`, memberID).Scan(&tier); err != nil {
		return err
	}
	if tier != "" {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed,
			"This member's storage comes from the storage tier your sign-in service puts them in. Change the tier there, or the tier's size in Drive.")
	}
	return nil
}

// ---- The administrators' routes ----
//
// Anyone who may see members sees the tiers. Making, resizing and removing
// them, and choosing the default, is for Owners: a tier sets the storage of
// everyone on it, administrators included, which a User Admin may not
// change (members.go, manages).

func (s *Server) storageTierRoutes() {
	s.handle("GET /core/v4/organizations/storage-tiers", true, s.listStorageTiers)
	s.handle("POST /core/v4/organizations/storage-tiers", true, s.createStorageTier)
	s.handle("PUT /core/v4/organizations/storage-tiers/{name}", true, s.updateStorageTier)
	s.handle("DELETE /core/v4/organizations/storage-tiers/{name}", true, s.deleteStorageTier)
}

func (s *Server) storageTiersJSON(q querier, orgID string) (J, error) {
	tiers, err := orgTiers(q, orgID)
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	rows, err := q.Query(`SELECT storage_tier, COUNT(*) FROM org_members WHERE org_id=? AND storage_tier<>'' GROUP BY storage_tier`, orgID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return nil, err
		}
		counts[k] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	list := []J{}
	for _, t := range tiers {
		list = append(list, J{"Name": t.name, "MaxSpace": t.maxSpace, "Default": boolInt(t.isDefault), "Members": counts[t.key]})
	}
	return J{"Tiers": list}, nil
}

func (s *Server) listStorageTiers(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor("account.user.read")
	if err != nil {
		return nil, err
	}
	return s.storageTiersJSON(c.db(), org.id)
}

// tierSize checks a tier's size against what the organization has at all.
func (s *Server) tierSize(q querier, orgID string, maxSpace int64) error {
	if maxSpace <= 0 || maxSpace > maxAdminQuota {
		return errf(http.StatusUnprocessableEntity, codeInvalidValue, "MaxSpace must be a number of bytes between 1 and 1 PiB")
	}
	p, err := s.orgPlan(q, orgID)
	if err != nil {
		return err
	}
	if maxSpace > p.OrgMaxSpace {
		return errf(http.StatusUnprocessableEntity, codeNotAllowed, "A tier cannot be larger than the organization's storage")
	}
	return nil
}

func (c *ctx) auditActor() auditRecord {
	return auditRecord{user: c.userID, session: c.uid, ip: c.s.clientIP(c.r)}
}

func (s *Server) createStorageTier(c *ctx) (J, error) {
	var req struct {
		Name     string
		MaxSpace int64
		Default  int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	org, err := c.requireOrgAdminFor(permOwner)
	if err != nil {
		return nil, err
	}
	name, ok := validTierName(req.Name)
	if !ok {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "A tier's name is 1 to 64 letters, digits, spaces, dashes, underscores or dots")
	}
	if req.Default != 0 && req.Default != 1 {
		return nil, errBadInput
	}
	key := tierKey(name)
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+org.id); err != nil {
			return err
		}
		if err := s.tierSize(tx, org.id, req.MaxSpace); err != nil {
			return err
		}
		tiers, err := orgTiers(tx, org.id)
		if err != nil {
			return err
		}
		if len(tiers) >= maxStorageTiers {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "An organization has at most 50 storage tiers")
		}
		for _, t := range tiers {
			if t.key == key {
				return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A tier with this name exists already")
			}
		}
		now := store.Now()
		if req.Default == 1 {
			if _, err := tx.Exec(`UPDATE storage_tiers SET is_default=0 WHERE org_id=?`, org.id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO storage_tiers(org_id,name_key,name,max_space,is_default,created,modified) VALUES(?,?,?,?,?,?,?)`,
			org.id, key, name, req.MaxSpace, req.Default, now, now); err != nil {
			return err
		}
		r := c.auditActor()
		r.tenant, r.action = org.id, "storage.tier_create"
		r.target = "tier=" + key + ",max_space=" + strconv.FormatInt(req.MaxSpace, 10) + ",default=" + strconv.Itoa(req.Default)
		if err := appendAuditTx(tx, r); err != nil {
			return err
		}
		// Members provisioned with this name before it existed, and with a
		// new default everyone without a tier, get it now.
		return s.reapplyTiers(tx, org.id, c.auditActor())
	})
	if err != nil {
		return nil, err
	}
	return s.storageTiersJSON(c.db(), org.id)
}

// updateStorageTier resizes a tier, which resizes everyone on it, or makes
// it the default (Default 1) or no longer the default (Default 0).
func (s *Server) updateStorageTier(c *ctx) (J, error) {
	var req struct {
		MaxSpace *int64
		Default  *int
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if (req.MaxSpace == nil && req.Default == nil) || (req.Default != nil && *req.Default != 0 && *req.Default != 1) {
		return nil, errBadInput
	}
	org, err := c.requireOrgAdminFor(permOwner)
	if err != nil {
		return nil, err
	}
	key := tierKey(c.r.PathValue("name"))
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+org.id); err != nil {
			return err
		}
		t, ok, err := loadTier(tx, org.id, key)
		if err != nil {
			return err
		}
		if !ok {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "No such storage tier")
		}
		var parts []string
		if req.MaxSpace != nil && *req.MaxSpace != t.maxSpace {
			if err := s.tierSize(tx, org.id, *req.MaxSpace); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE storage_tiers SET max_space=?, modified=? WHERE org_id=? AND name_key=?`, *req.MaxSpace, store.Now(), org.id, key); err != nil {
				return err
			}
			parts = append(parts, "max_space="+strconv.FormatInt(*req.MaxSpace, 10), "previous="+strconv.FormatInt(t.maxSpace, 10))
		}
		if req.Default != nil && (*req.Default == 1) != t.isDefault {
			if _, err := tx.Exec(`UPDATE storage_tiers SET is_default=CASE WHEN name_key=? THEN ? ELSE 0 END WHERE org_id=?`, key, *req.Default, org.id); err != nil {
				return err
			}
			parts = append(parts, "default="+strconv.Itoa(*req.Default))
		}
		if len(parts) == 0 {
			return nil
		}
		r := c.auditActor()
		r.tenant, r.action, r.target = org.id, "storage.tier_update", "tier="+key+","+strings.Join(parts, ",")
		if err := appendAuditTx(tx, r); err != nil {
			return err
		}
		return s.reapplyTiers(tx, org.id, c.auditActor())
	})
	if err != nil {
		return nil, err
	}
	return s.storageTiersJSON(c.db(), org.id)
}

// deleteStorageTier removes a tier nobody is on, that no provisioned entry
// or realm names, and that is not the default: removing one in use would
// leave its members' storage to nobody.
func (s *Server) deleteStorageTier(c *ctx) (J, error) {
	org, err := c.requireOrgAdminFor(permOwner)
	if err != nil {
		return nil, err
	}
	key := tierKey(c.r.PathValue("name"))
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if err := store.Lock(tx, "org:"+org.id); err != nil {
			return err
		}
		t, ok, err := loadTier(tx, org.id, key)
		if err != nil {
			return err
		}
		if !ok {
			return errf(http.StatusUnprocessableEntity, codeNotExists, "No such storage tier")
		}
		if t.isDefault {
			return errf(http.StatusUnprocessableEntity, codeNotAllowed, "This tier is the default: make another tier the default first")
		}
		inUse := errf(http.StatusUnprocessableEntity, codeNotAllowed, "Members are on this tier: move them to another tier in your sign-in service first")
		var n int64
		if err := tx.QueryRow(`SELECT COUNT(*) FROM org_members WHERE org_id=?1 AND (storage_tier=?2 OR realm_storage_tier=?2)`, org.id, key).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return inUse
		}
		// The provider's spelling is kept as it sent it; SQL's LOWER only
		// knows ASCII, so the names are compared here.
		rows, err := tx.Query(`SELECT DISTINCT storage_tier FROM scim_users WHERE org_id=? AND storage_tier<>''`, org.id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var named string
			if err := rows.Scan(&named); err != nil {
				rows.Close()
				return err
			}
			if tierKey(named) == key {
				n++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if n > 0 {
			return inUse
		}
		if _, err := tx.Exec(`DELETE FROM storage_tiers WHERE org_id=? AND name_key=?`, org.id, key); err != nil {
			return err
		}
		r := c.auditActor()
		r.tenant, r.action, r.target = org.id, "storage.tier_delete", "tier="+key
		return appendAuditTx(tx, r)
	})
	if err != nil {
		return nil, err
	}
	return s.storageTiersJSON(c.db(), org.id)
}
