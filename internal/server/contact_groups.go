package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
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

// groupQuerier is what the contact group checks run on: a *sql.Tx or the
// request's c.db().
type groupQuerier interface {
	querier
	store.Querier
}

// colleagues maps the user IDs of the other enabled, unsuspended members of
// userID's organization to their primary address (lower case).
func colleagues(cx context.Context, q store.Querier, userID string) (map[string]string, error) {
	col, err := store.Colleagues(cx, q, userID)
	for id, e := range col {
		col[id] = strings.ToLower(e)
	}
	return col, err
}

// visibleGroups lists the contact groups userID sees: their own, and the
// teams of colleagues that hold one of userID's addresses.
func visibleGroups(cx context.Context, q store.Querier, userID string) ([]store.ContactGroup, error) {
	all, err := store.CandidateGroups(cx, q, userID)
	if err != nil {
		return nil, err
	}
	var col map[string]string
	out := all[:0]
	for _, g := range all {
		if g.OwnerID != userID {
			if col == nil {
				if col, err = colleagues(cx, q, userID); err != nil {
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

// groupLabels maps each address (lower case) to the IDs of the contact
// groups userID sees it in. In a colleague's team that is the owner and the
// members who are in the organization.
func groupLabels(cx context.Context, q store.Querier, userID string) (map[string][]string, error) {
	groups, err := visibleGroups(cx, q, userID)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	var col map[string]string
	for _, g := range groups {
		members, err := store.GroupMembers(cx, q, g.ID)
		if err != nil {
			return nil, err
		}
		if g.OwnerID != userID {
			if col == nil {
				if col, err = colleagues(cx, q, userID); err != nil {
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
func manageGroup(cx context.Context, q groupQuerier, userID, id string) (store.ContactGroup, error) {
	if strings.HasPrefix(id, orgGroupPrefix) {
		return store.ContactGroup{}, errOrgContactReadOnly
	}
	groups, err := visibleGroups(cx, q, userID)
	if err != nil {
		return store.ContactGroup{}, err
	}
	for _, g := range groups {
		if g.ID != id {
			continue
		}
		if g.Realm {
			return store.ContactGroup{}, errRealmManaged
		}
		if g.OwnerID == userID {
			return g, nil
		}
		// Another member's team takes an administrator of the same
		// organization whose roles may change groups.
		adminID, err := store.AdminMemberOver(cx, q, userID, g.OwnerID)
		if errors.Is(err, store.ErrNotFound) {
			return store.ContactGroup{}, errTeamReadOnly
		}
		if err != nil {
			return store.ContactGroup{}, err
		}
		if ok, err := memberGrants(q, adminID, "account.group.update"); err != nil {
			return store.ContactGroup{}, err
		} else if !ok {
			return store.ContactGroup{}, errTeamReadOnly
		}
		return g, nil
	}
	return store.ContactGroup{}, errNotFound
}

// notifyGroup announces a change of contact group id to its owner and to the
// members of the owner's organization in it.
func notifyGroup(cx context.Context, q groupQuerier, id string, extraEmails ...string) error {
	l, err := store.GetLabel(cx, q, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return notifyGroupOf(cx, q, id, l.UserID, extraEmails...)
}

func notifyGroupOf(cx context.Context, q groupQuerier, id, owner string, extraEmails ...string) error {
	members, err := store.GroupMembers(cx, q, id)
	if err != nil {
		return err
	}
	col, err := colleagues(cx, q, owner)
	if err != nil {
		return err
	}
	byEmail := map[string]string{}
	for uid := range col {
		addrs, err := store.UserAddresses(cx, q, uid)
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
func emailOfContactEmail(cx context.Context, q store.Querier, userID, id string) (string, error) {
	if strings.HasPrefix(id, orgContactEmailPrefix) {
		o, err := orgContactByID(cx, q, userID, orgContactPrefix+strings.TrimPrefix(id, orgContactEmailPrefix))
		return o.Email, err
	}
	email, err := store.ContactEmailAddress(cx, q, userID, id)
	return email, apiNotFound(err)
}

// emailsOfContact lists the addresses of one of userID's contacts.
func emailsOfContact(cx context.Context, q store.Querier, userID, id string) ([]string, error) {
	if isOrgContactID(id) {
		o, err := orgContactByID(cx, q, userID, id)
		return []string{o.Email}, err
	}
	list, err := store.ContactAddresses(cx, q, userID, id)
	return list, apiNotFound(err)
}

// apiNotFound is err with store.ErrNotFound as the API's not found, for an
// answer per item of a batch.
func apiNotFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound
	}
	return err
}

func (s *Server) setGroupMembers(c *ctx, labelID string, ids []string, add bool, emailsOf func(context.Context, store.Querier, string, string) ([]string, error)) (J, error) {
	if labelID == "" || len(ids) == 0 || len(ids) > maxBatch {
		return nil, errBadInput
	}
	cx := c.Context()
	responses := []J{}
	err := s.st.TxContext(cx, func(tx *sql.Tx) error {
		responses = responses[:0]
		if _, err := manageGroup(cx, tx, c.userID, labelID); err != nil {
			return err
		}
		var touched []string
		for _, id := range ids {
			emails, err := emailsOf(cx, tx, c.userID, id)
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
					err = store.AddGroupMember(cx, tx, labelID, e)
				} else {
					err = store.RemoveGroupMember(cx, tx, labelID, e)
				}
				if err != nil {
					return err
				}
				touched = append(touched, e)
			}
			responses = append(responses, J{"ID": id, "Response": resp})
		}
		return notifyGroup(cx, tx, labelID, touched...)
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
		return s.setGroupMembers(c, req.LabelID, req.ContactEmailIDs, add, func(cx context.Context, q store.Querier, userID, id string) ([]string, error) {
			e, err := emailOfContactEmail(cx, q, userID, id)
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
func (s *Server) contactGroupEvents(cx context.Context, q store.Querier, userID string, ids []string) ([]J, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	groups, err := visibleGroups(cx, q, userID)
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
		l, err := s.labelJSON(cx, q, id)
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
