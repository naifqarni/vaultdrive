package server

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"
)

// Contact groups and teams.
//
// A contact group is a label of type 2, as in Proton's apps: the Contacts
// panel creates, renames and deletes it through core/v4/labels and adds and
// removes addresses through contacts/v4/contacts/emails/label and unlabel.
// The share dialog offers each group, and choosing one invites all its
// addresses at once. Members are stored as addresses, not contact email IDs,
// so they outlive edits of the contacts that hold them.
//
// A team is a contact group its owner shared with its members (Team=1 on the
// label), after Nextcloud's Teams: every member who belongs to the owner's
// organization sees the team in their own contact groups, with the owner and
// the other members of the organization in it, and can share with all of
// them. Addresses outside the organization stay in the owner's view only, so
// a team never shows anyone a stranger's address, and a team is never seen
// outside the organization. The owner manages the team, and so does an
// administrator of the organization who is in it; for the others it is
// read-only.
//
// Sharing stays end-to-end encrypted: sharing with a team invites each
// member, with the share's key encrypted to that member's own key, so someone
// added to a team later gets what is shared from then on, not what was
// shared before.
//
// Every change is announced on the core event stream of the owner and of the
// organization members in the group (userEventContacts with the label's ID),
// which makes the apps reload their contacts and update the group.

const userEventContacts = 4 // contacts or a contact group changed (target: label ID or '')

var errTeamReadOnly = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"Only the team's owner or an organization admin in it can change this team")

type contactGroup struct {
	ID, OwnerID string
	Team        bool
	Realm       bool // made from a group of the organization's realm (idp_realm_groups.go)
}

// colleagues maps the user IDs of the other enabled, unsuspended members of
// userID's organization to their primary address (lower case).
func colleagues(q querier, userID string) (map[string]string, error) {
	rows, err := q.Query(`SELECT m.user_id, a.email
		FROM org_members me
		JOIN org_members m ON m.org_id=me.org_id AND m.id<>me.id AND m.state=1
		JOIN users u ON u.id=m.user_id AND u.suspended=0
		JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)
		WHERE me.user_id=? AND me.state=1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		out[id] = strings.ToLower(email)
	}
	return out, rows.Err()
}

// visibleGroups lists the contact groups userID sees: their own, and the
// teams of colleagues that hold one of userID's addresses.
func visibleGroups(q querier, userID string) ([]contactGroup, error) {
	rows, err := q.Query(`SELECT id, user_id, team, realm_group<>'' FROM labels WHERE type=2 AND user_id=?
		UNION SELECT l.id, l.user_id, l.team, l.realm_group<>'' FROM labels l
		WHERE l.type=2 AND l.team=1 AND l.user_id<>? AND EXISTS(SELECT 1 FROM contact_group_members g
			JOIN addresses a ON a.email=g.email COLLATE NOCASE WHERE g.label_id=l.id AND a.user_id=?)`, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	var all []contactGroup
	for rows.Next() {
		var g contactGroup
		var team int
		if err := rows.Scan(&g.ID, &g.OwnerID, &team, &g.Realm); err != nil {
			rows.Close()
			return nil, err
		}
		g.Team = team == 1
		all = append(all, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var col map[string]string
	out := all[:0]
	for _, g := range all {
		if g.OwnerID != userID {
			if col == nil {
				if col, err = colleagues(q, userID); err != nil {
					return nil, err
				}
			}
			if _, ok := col[g.OwnerID]; !ok {
				continue
			}
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func groupMembers(q querier, labelID string) ([]string, error) {
	rows, err := q.Query(`SELECT email FROM contact_group_members WHERE label_id=? ORDER BY email`, labelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// groupLabels maps each address (lower case) to the IDs of the contact
// groups userID sees it in. In a colleague's team that is the owner and the
// members who are in the organization.
func groupLabels(q querier, userID string) (map[string][]string, error) {
	groups, err := visibleGroups(q, userID)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	var col map[string]string
	for _, g := range groups {
		members, err := groupMembers(q, g.ID)
		if err != nil {
			return nil, err
		}
		if g.OwnerID != userID {
			if col == nil {
				if col, err = colleagues(q, userID); err != nil {
					return nil, err
				}
			}
			inOrg := map[string]bool{}
			for _, e := range col {
				inOrg[e] = true
			}
			// A team made in Drive takes in its owner; a team from the
			// realm holds exactly the realm group's members.
			var kept []string
			if !g.Realm {
				kept = append(kept, col[g.OwnerID])
			}
			for _, m := range members {
				if inOrg[m] {
					kept = append(kept, m)
				}
			}
			members = kept
		}
		for _, m := range members {
			out[m] = append(out[m], g.ID)
		}
	}
	return out, nil
}

// orgAddresses lists userID's addresses, lower case.
func orgAddresses(q querier, userID string) ([]string, error) {
	rows, err := q.Query(`SELECT email FROM addresses WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, strings.ToLower(e))
	}
	return out, rows.Err()
}

// applyGroupLabels adds the contact groups of each contact email in list.
func applyGroupLabels(list []J, labels map[string][]string) {
	for _, e := range list {
		ids, _ := e["LabelIDs"].([]string)
		e["LabelIDs"] = append(append([]string{}, ids...), labels[strings.ToLower(e["Email"].(string))]...)
	}
}

// applyContactGroupLabels does so for a contact's emails, and gives the
// contact the union of their groups.
func applyContactGroupLabels(contact J, labels map[string][]string) {
	emails, _ := contact["ContactEmails"].([]J)
	applyGroupLabels(emails, labels)
	seen := map[string]bool{}
	ids := []string{}
	for _, e := range emails {
		for _, id := range e["LabelIDs"].([]string) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	contact["LabelIDs"] = ids
}

func hasLabel(j J, id string) bool {
	ids, _ := j["LabelIDs"].([]string)
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// manageGroup checks that userID may change the contact group id, and
// returns it.
func manageGroup(q querier, userID, id string) (contactGroup, error) {
	if strings.HasPrefix(id, orgGroupPrefix) {
		return contactGroup{}, errOrgContactReadOnly
	}
	groups, err := visibleGroups(q, userID)
	if err != nil {
		return contactGroup{}, err
	}
	for _, g := range groups {
		if g.ID != id {
			continue
		}
		if g.Realm {
			return contactGroup{}, errRealmManaged
		}
		if g.OwnerID == userID {
			return g, nil
		}
		// Another member's team takes an administrator of the same
		// organization whose roles may change groups.
		var adminID string
		err := q.QueryRow(`SELECT me.id FROM org_members me JOIN org_members o ON o.org_id=me.org_id
			WHERE me.user_id=? AND me.role=2 AND me.state=1 AND o.user_id=?`, userID, g.OwnerID).Scan(&adminID)
		if errors.Is(err, sql.ErrNoRows) {
			return contactGroup{}, errTeamReadOnly
		}
		if err != nil {
			return contactGroup{}, err
		}
		if ok, err := memberGrants(q, adminID, "account.group.update"); err != nil {
			return contactGroup{}, err
		} else if !ok {
			return contactGroup{}, errTeamReadOnly
		}
		return g, nil
	}
	return contactGroup{}, errNotFound
}

// notifyGroup announces a change of contact group id to its owner and to the
// members of the owner's organization in it.
func notifyGroup(q querier, id string, extraEmails ...string) error {
	var owner string
	if err := q.QueryRow(`SELECT user_id FROM labels WHERE id=?`, id).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	return notifyGroupOf(q, id, owner, extraEmails...)
}

func notifyGroupOf(q querier, id, owner string, extraEmails ...string) error {
	members, err := groupMembers(q, id)
	if err != nil {
		return err
	}
	col, err := colleagues(q, owner)
	if err != nil {
		return err
	}
	byEmail := map[string]string{}
	for uid := range col {
		addrs, err := orgAddresses(q, uid)
		if err != nil {
			return err
		}
		for _, a := range addrs {
			byEmail[a] = uid
		}
	}
	users := map[string]bool{owner: true}
	for _, e := range append(members, extraEmails...) {
		if uid, ok := byEmail[strings.ToLower(e)]; ok {
			users[uid] = true
		}
	}
	ids := make([]string, 0, len(users))
	for u := range users {
		ids = append(ids, u)
	}
	sort.Strings(ids)
	for _, u := range ids {
		if err := addUserEventTarget(q, u, userEventContacts, id); err != nil {
			return err
		}
	}
	return nil
}

// ---- Routes ----

func (s *Server) contactGroupRoutes() {
	s.handle("PUT /contacts/v4/contacts/emails/label", true, s.labelContactEmails(true))
	s.handle("PUT /contacts/v4/contacts/emails/unlabel", true, s.labelContactEmails(false))
	s.handle("PUT /contacts/v4/contacts/label", true, s.labelContacts(true))
	s.handle("PUT /contacts/v4/contacts/unlabel", true, s.labelContacts(false))
}

// emailOfContactEmail finds the address of one of userID's contact emails.
func emailOfContactEmail(q querier, userID, id string) (string, error) {
	if strings.HasPrefix(id, orgContactEmailPrefix) {
		o, err := orgContactByID(q, userID, orgContactPrefix+strings.TrimPrefix(id, orgContactEmailPrefix))
		return o.Email, err
	}
	var email string
	err := q.QueryRow(`SELECT email FROM contact_emails WHERE id=? AND user_id=?`, id, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotFound
	}
	return email, err
}

// emailsOfContact lists the addresses of one of userID's contacts.
func emailsOfContact(q querier, userID, id string) ([]string, error) {
	if isOrgContactID(id) {
		o, err := orgContactByID(q, userID, id)
		return []string{o.Email}, err
	}
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM contacts WHERE id=? AND user_id=?`, id, userID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errNotFound
	}
	rows, err := q.Query(`SELECT email FROM contact_emails WHERE contact_id=? AND user_id=?`, id, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Server) setGroupMembers(c *ctx, labelID string, ids []string, add bool, emailsOf func(querier, string, string) ([]string, error)) (J, error) {
	if labelID == "" || len(ids) == 0 || len(ids) > maxBatch {
		return nil, errBadInput
	}
	responses := []J{}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		responses = responses[:0]
		if _, err := manageGroup(tx, c.userID, labelID); err != nil {
			return err
		}
		var touched []string
		for _, id := range ids {
			emails, err := emailsOf(tx, c.userID, id)
			resp := J{"Code": codeOK}
			var ae *apiError
			if errors.As(err, &ae) {
				resp = J{"Code": ae.Code, "Error": ae.Message}
			} else if err != nil {
				return err
			}
			for _, e := range emails {
				e = strings.ToLower(strings.TrimSpace(e))
				if add {
					_, err = tx.Exec(`INSERT INTO contact_group_members(label_id,email) VALUES(?,?) ON CONFLICT DO NOTHING`, labelID, e)
				} else {
					_, err = tx.Exec(`DELETE FROM contact_group_members WHERE label_id=? AND email=?`, labelID, e)
				}
				if err != nil {
					return err
				}
				touched = append(touched, e)
			}
			responses = append(responses, J{"ID": id, "Response": resp})
		}
		return notifyGroup(tx, labelID, touched...)
	})
	if err != nil {
		return nil, err
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

func (s *Server) labelContactEmails(add bool) func(c *ctx) (J, error) {
	return func(c *ctx) (J, error) {
		var req struct {
			LabelID         string
			ContactEmailIDs []string
		}
		if err := c.body(&req); err != nil {
			return nil, err
		}
		return s.setGroupMembers(c, req.LabelID, req.ContactEmailIDs, add, func(q querier, userID, id string) ([]string, error) {
			e, err := emailOfContactEmail(q, userID, id)
			if err != nil {
				return nil, err
			}
			return []string{e}, nil
		})
	}
}

func (s *Server) labelContacts(add bool) func(c *ctx) (J, error) {
	return func(c *ctx) (J, error) {
		var req struct {
			LabelID    string
			ContactIDs []string
		}
		if err := c.body(&req); err != nil {
			return nil, err
		}
		return s.setGroupMembers(c, req.LabelID, req.ContactIDs, add, emailsOfContact)
	}
}

// contactGroupEvents is the Labels part of a core event page for the
// contact groups ids: each one userID still sees, as it is now, and a
// deletion for the others.
func (s *Server) contactGroupEvents(q querier, userID string, ids []string) ([]J, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	groups, err := visibleGroups(q, userID)
	if err != nil {
		return nil, err
	}
	visible := map[string]bool{}
	for _, g := range groups {
		visible[g.ID] = true
	}
	seen := map[string]bool{}
	out := []J{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if !visible[id] {
			out = append(out, J{"ID": id, "Action": 0})
			continue
		}
		l, err := s.labelJSON(q, id)
		if errors.Is(err, errNotFound) {
			out = append(out, J{"ID": id, "Action": 0})
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, J{"ID": id, "Action": 2, "Label": l})
	}
	return out, nil
}
