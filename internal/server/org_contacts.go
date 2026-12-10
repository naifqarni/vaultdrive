package server

import (
	"net/http"
	"sort"
	"strings"
)

// Organization contacts.
//
// Every member of the caller's organization is one of the caller's contacts,
// without anyone adding them: the contacts routes list them after the
// caller's own (encrypted) contacts, so the people autocomplete of the share
// dialog, and any contacts list, finds colleagues by name or address. The
// organization also appears as a contact group holding all of them, so a
// whole team can be invited at once.
//
// They are made from the account data the server already holds (login and
// display name, primary address), are read-only, and never cross the
// organization: only enabled members whose account is not suspended are
// listed, and only to members of the same organization. A member someone has
// saved as a personal contact is listed once, as that personal contact.
//
// Their IDs are derived from the member's ID, so they stay stable and never
// collide with stored contacts (whose IDs come from store.NewID, base64url
// without a hyphen).
const (
	orgContactPrefix      = "org-c-" // + member ID: the contact
	orgContactEmailPrefix = "org-e-" // + member ID: its one email
	orgGroupPrefix        = "org-g-" // + organization ID: the contact group
	orgGroupColor         = "#1DA583"
	contactGroupLabelType = 2
)

var errOrgContactReadOnly = errf(http.StatusUnprocessableEntity, codeNotAllowed,
	"This contact comes from your organization and can't be changed or deleted")

type orgContact struct {
	MemberID, OrgID, UserID, Name, Email string
	Created                              int64
	// Linked is set for a member of a linked organization (org_links.go),
	// listed so the share dialog finds them, outside the organization's group.
	Linked bool
}

func isOrgContactID(id string) bool { return strings.HasPrefix(id, orgContactPrefix) }

// orgContacts returns the other enabled members of userID's organization,
// sorted by name, leaving out those whose address is one of userID's
// personal contact emails. email, when not empty, keeps only that address.
func orgContacts(q querier, userID, email string) ([]orgContact, error) {
	where := ``
	args := []any{userID, userID}
	if email != "" {
		where = ` AND a.email=? COLLATE NOCASE`
		args = append(args, email)
	}
	rows, err := q.Query(`SELECT m.id, m.org_id, m.user_id, COALESCE(NULLIF(s.display_name,''), NULLIF(u.display_name,''), u.name), a.email, m.created,
		m.org_id<>me.org_id
		FROM org_members me
		JOIN org_members m ON m.id<>me.id AND m.state=1 AND (m.org_id=me.org_id OR (
			EXISTS(SELECT 1 FROM org_links l WHERE l.state=2 AND
				((l.org_a=me.org_id AND l.org_b=m.org_id) OR (l.org_b=me.org_id AND l.org_a=m.org_id)))
			AND (SELECT external_sharing FROM organizations WHERE id=me.org_id) < 2
			AND (SELECT external_sharing FROM organizations WHERE id=m.org_id) < 2))
		JOIN users u ON u.id=m.user_id AND u.suspended=0
		JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)
		LEFT JOIN address_settings s ON s.address_id=a.id
		WHERE me.user_id=? AND me.state=1
		AND NOT EXISTS(SELECT 1 FROM contact_emails ce WHERE ce.user_id=? AND ce.email=a.email COLLATE NOCASE)`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []orgContact
	for rows.Next() {
		var o orgContact
		if err := rows.Scan(&o.MemberID, &o.OrgID, &o.UserID, &o.Name, &o.Email, &o.Created, &o.Linked); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].MemberID < out[j].MemberID
	})
	return out, nil
}

// orgContactByID finds the organization contact id among userID's.
func orgContactByID(q querier, userID, id string) (orgContact, error) {
	list, err := orgContacts(q, userID, "")
	if err != nil {
		return orgContact{}, err
	}
	for _, o := range list {
		if orgContactPrefix+o.MemberID == id {
			return o, nil
		}
	}
	return orgContact{}, errNotFound
}

func (o orgContact) groupID() string { return orgGroupPrefix + o.OrgID }

// labels are the contact groups the contact is in: their organization's,
// when it is the caller's.
func (o orgContact) labels() []string {
	if o.Linked {
		return []string{}
	}
	return []string{o.groupID()}
}

func (o orgContact) emailJSON() J {
	return J{"ID": orgContactEmailPrefix + o.MemberID, "Name": o.Name, "Email": o.Email, "Defaults": 1, "Order": 1,
		"ContactID": orgContactPrefix + o.MemberID, "CanonicalEmail": strings.ToLower(o.Email),
		"LabelIDs": o.labels(), "IsProton": 1, "LastUsedTime": 0, "Type": []string{}}
}

func (o orgContact) contactJSON(withCards bool) J {
	card := o.vCard()
	out := J{"ID": orgContactPrefix + o.MemberID, "Name": o.Name, "UID": orgContactPrefix + o.MemberID, "Size": len(card),
		"CreateTime": o.Created, "ModifyTime": o.Created, "ContactEmails": []J{o.emailJSON()}, "LabelIDs": o.labels()}
	if withCards {
		out["Cards"] = []contactCard{{Type: 0, Data: card}}
	}
	return out
}

// vCard is the contact as a clear (unsigned) vCard 4.0.
func (o orgContact) vCard() string {
	return "BEGIN:VCARD\r\nVERSION:4.0\r\nFN;PREF=1:" + vCardEscape(o.Name) +
		"\r\nUID:" + orgContactPrefix + o.MemberID +
		"\r\nITEM1.EMAIL;PREF=1:" + vCardEscape(o.Email) + "\r\nEND:VCARD"
}

func vCardEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, ",", `\,`, ";", `\;`, "\r", "", "\n", `\n`).Replace(s)
}

// orgContactGroup is the contact group of the caller's organization, or nil
// when nobody else is in it.
func (s *Server) orgContactGroup(q querier, userID string) (J, error) {
	all, err := orgContacts(q, userID, "")
	if err != nil {
		return nil, err
	}
	var list []orgContact
	for _, o := range all {
		if !o.Linked {
			list = append(list, o)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	var name string
	if err := q.QueryRow(`SELECT name FROM organizations WHERE id=?`, list[0].OrgID).Scan(&name); err != nil {
		return nil, err
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "Organization"
	}
	return J{"ID": list[0].groupID(), "ParentID": nil, "Name": name, "Path": name, "Type": contactGroupLabelType,
		"Color": orgGroupColor, "Order": 0, "Notify": 0, "Expanded": 0, "Sticky": 0}, nil
}
