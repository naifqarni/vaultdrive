package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/cryptocompat"
	"github.com/naifqarni/vaultdrive/internal/obs"
	"github.com/naifqarni/vaultdrive/internal/store"
)

// Account routes that the Android app's bundled Proton core modules call:
// address details, labels, contacts (for share-invite autocomplete), key
// transparency, payments, organizations and device sign-in. A self-hosted
// server has no payments, organizations or key transparency log, so those
// answer the way the clients expect from an account without them.

func (s *Server) accountExtraRoutes() {
	s.handle("PUT /core/v4/addresses/{id}", true, s.updateAddress)
	s.handle("POST /core/v4/keys", true, s.createAddressKey)
	// PUT /core/v4/keys/user/{userKeyId} is served by addressKeyMaintenanceRoutes (account_keys.go).

	s.handle("GET /core/v4/labels", true, s.listLabels)
	s.handle("POST /core/v4/labels", true, s.createLabel)
	s.handle("PUT /core/v4/labels/{id}", true, s.updateLabel)
	s.handle("DELETE /core/v4/labels/{id}", true, s.deleteLabel)
	s.handle("DELETE /core/v4/labels", true, s.deleteLabels)
	s.handle("GET /core/v4/labels/available", true, s.labelAvailable)

	s.handle("GET /contacts/v4/contacts", true, s.listContacts)
	s.handle("GET /contacts/v4/contacts/export", true, s.exportContacts)
	s.handle("DELETE /contacts/v4/contacts", true, s.clearContacts)
	s.handle("POST /contacts/v4/contacts", true, s.createContacts)
	s.handle("PUT /contacts/v4/contacts/delete", true, s.deleteContacts)
	s.handle("GET /contacts/v4/contacts/emails", true, s.listContactEmails)
	s.handle("GET /contacts/v4/emails", true, s.listContactEmails)
	s.handle("GET /contacts/v4/contacts/{id}", true, s.getContact)
	s.handle("PUT /contacts/v4/contacts/{id}", true, s.updateContact)

	s.handle("GET /kt/v1/verifiedepoch/{addressID}", true, s.getVerifiedEpoch)
	s.handle("PUT /kt/v1/verifiedepoch/{addressID}", true, s.putVerifiedEpoch)

	noPayments := func(c *ctx) (J, error) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Payments are not available on this server")
	}
	for _, v := range []string{"v4", "v5"} {
		p := "/payments/" + v
		s.handle("GET "+p+"/methods", true, func(c *ctx) (J, error) { return J{"PaymentMethods": []J{}}, nil })
		s.handle("GET "+p+"/status/{appVendor}", false, s.paymentStatus)
		s.handle("POST "+p+"/subscription", true, noPayments)
		// Public-link pages ask too (for their upsell), with no session of
		// a user: answer them the same, as a 401 sends the page into
		// token refresh attempts that a public session cannot make.
		s.handle("POST "+p+"/subscription/check", false, noPayments)
		s.handle("POST "+p+"/tokens", true, noPayments)
		s.handle("GET "+p+"/tokens/{token}", true, func(c *ctx) (J, error) { return nil, errNotFound })
	}
	s.handle("PUT /payments/v5/subscription/renew", true, noPayments)
	s.handle("GET /payments/v6/status/{appVendor}", false, func(c *ctx) (J, error) {
		return J{"PaymentMethods": J{"InApp": J{"State": 0, "Reason": "Payments are not available on this server"}}}, nil
	})
	s.handle("GET /payments/v5/resources/icons/{iconName}", false, func(c *ctx) (J, error) { return nil, errNotFound })
	// The free plan the apps describe at sign-up and in storage upsells: the
	// storage a signed-up account gets, in every field the apps read.
	s.handle("GET /payments/v4/plans/default", false, func(c *ctx) (J, error) {
		quota := s.cfg.SignupQuota
		if quota <= 0 {
			quota = defaultSignupQuota
		}
		return J{"Plans": J{"Type": 1, "Name": "free", "Title": "Free", "State": 1, "Currency": "USD",
			"MaxSpace": quota, "MaxBaseSpace": quota, "MaxDriveSpace": quota, "MaxRewardSpace": quota,
			"MaxBaseRewardSpace": quota, "MaxDriveRewardSpace": quota, "MaxAddresses": 1, "MaxMembers": 1}}, nil
	})
	s.handle("GET /payments/v4/subscription/latest", true, func(c *ctx) (J, error) { return J{"LastSubscriptionEnd": 0}, nil })
	s.handle("GET /payments/v5/plans", false, func(c *ctx) (J, error) { return J{"Plans": []J{}}, nil })

	// Deleting your own account (account_delete.go).
	s.registerAccountDelete()
	// This server never asks for human verification (code 9001), so the
	// captcha page only says so.
	s.routes = append(s.routes, "GET /core/v4/captcha")
	s.mux.HandleFunc("GET /core/v4/captcha", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte("<!DOCTYPE html><title>Verification</title><p>This server does not use human verification.</p>"))
		if s.OnSuccess != nil {
			s.OnSuccess("GET /core/v4/captcha")
		}
	})
	// Device sign-in for single sign-on members is in auth_devices.go.
	s.authDeviceRoutes()
	noDevices := func(c *ctx) (J, error) {
		return nil, errf(http.StatusUnprocessableEntity, codeNotAllowed, "Managed device sign-in is not available on this server")
	}
	s.handle("POST /vpn/v1/business/mdm-login", false, noDevices)
}

const codeNoSubscription = 22110

func (s *Server) updateAddress(c *ctx) (J, error) {
	var req struct{ DisplayName, Signature *string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	id := c.r.PathValue("id")
	var n int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM addresses WHERE id=? AND user_id=?`, id, c.userID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errNotFound
	}
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO address_settings(address_id, display_name, signature) VALUES(?, '', '')`, id); err != nil {
			return err
		}
		if req.DisplayName != nil {
			if _, err := tx.Exec(`UPDATE address_settings SET display_name=? WHERE address_id=?`, *req.DisplayName, id); err != nil {
				return err
			}
		}
		if req.Signature != nil {
			if _, err := tx.Exec(`UPDATE address_settings SET signature=? WHERE address_id=?`, *req.Signature, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// reactivateUserKey makes a user key that a password reset by email left
// inactive (account_reset_email.go) active again. The client opened it
// with the old password, a recovery file or a device backup, and sends it
// locked with the current key password, with the fingerprints of the
// address keys locked to it (inactive since the reset) and each address's
// new signed key list. Those address keys become active again too.
//
// It needs the password scope: a stolen session must not be able to swap a
// user key for one of its own making. The key must be the same key (same
// fingerprint), so a session can only bring back keys the account had.
func (s *Server) reactivateUserKey(c *ctx) (J, error) {
	var req struct {
		PrivateKey             string
		AddressKeyFingerprints []string
		SignedKeyLists         map[string]*signedKeyList
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	id := c.r.PathValue("userKeyId")
	var stored string
	var active int
	err := c.db().QueryRow(`SELECT private_key, active FROM user_keys WHERE id=? AND user_id=?`, id, c.userID).Scan(&stored, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	if active == 1 {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "This key is already active")
	}
	if len(req.AddressKeyFingerprints) > 1000 || len(req.SignedKeyLists) > 1000 {
		return nil, errBadInput
	}
	key, err := parseLockedKey(req.PrivateKey)
	if err != nil {
		return nil, err
	}
	old, err := cryptocompat.InspectKey(stored)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(key.GetFingerprint(), old.Fingerprint) {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "This is not the key to reactivate")
	}
	for _, l := range req.SignedKeyLists {
		if err := l.check(); err != nil {
			return nil, err
		}
	}
	if _, err := s.requirePassword(c, srpProof{}); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, fp := range req.AddressKeyFingerprints {
		want[strings.ToLower(fp)] = true
	}
	err = s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE user_keys SET private_key=?, active=1, old_key_salt='' WHERE id=? AND user_id=? AND active=0`, req.PrivateKey, id, c.userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errf(http.StatusUnprocessableEntity, codeInvalidRequirements, "This key is already active")
		}
		// The account's address keys that a reset turned off, with a listed
		// fingerprint; not those the owner turned off themselves.
		rows, err := tx.Query(`SELECT k.id, k.address_id, k.public_key FROM address_keys k JOIN addresses a ON a.id=k.address_id
			JOIN inactive_address_keys i ON i.key_id=k.id WHERE a.user_id=? AND i.by_reset=1`, c.userID)
		if err != nil {
			return err
		}
		type found struct{ id, address string }
		var back []found
		for rows.Next() {
			var kid, aid, pub string
			if err := rows.Scan(&kid, &aid, &pub); err != nil {
				rows.Close()
				return err
			}
			if info, err := cryptocompat.InspectKey(pub); err == nil && want[strings.ToLower(info.Fingerprint)] {
				back = append(back, found{kid, aid})
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		changed := map[string]bool{}
		for _, f := range back {
			if _, err := tx.Exec(`DELETE FROM inactive_address_keys WHERE key_id=?`, f.id); err != nil {
				return err
			}
			changed[f.address] = true
		}
		// Every address whose keys changed publishes its new list.
		for aid := range changed {
			if err := s.requireSKL(tx, aid, req.SignedKeyLists[aid]); err != nil {
				return err
			}
		}
		if err := addUserEvent(tx, c.userID, userEventUser); err != nil {
			return err
		}
		return appendAuditTx(tx, auditRecord{tenant: c.tenantID, user: c.userID, action: "account.key_reactivated",
			ip: s.clientIP(c.r), requestID: obs.RequestID(c.Context())})
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// ---- Labels ----

type labelReq struct {
	ParentID                 *string
	Name, Color              string
	Type                     int
	Notify, Expanded, Sticky *int
	Team                     *int // contact groups: shared with their members (contact_groups.go)
}

func (s *Server) labelJSON(q querier, id string) (J, error) {
	var parent sql.NullString
	var name, color string
	var typ, ord, notify, expanded, sticky, team int
	err := q.QueryRow(`SELECT parent_id, name, type, color, ord, notify, expanded, sticky, team FROM labels WHERE id=?`, id).
		Scan(&parent, &name, &typ, &color, &ord, &notify, &expanded, &sticky, &team)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	out := J{"ID": id, "ParentID": nullStr(parent), "Name": name, "Path": name, "Type": typ, "Color": color, "Order": ord,
		"Notify": notify, "Expanded": expanded, "Sticky": sticky}
	if typ == contactGroupLabelType {
		out["Team"] = team
	}
	return out, nil
}

func (s *Server) listLabels(c *ctx) (J, error) {
	// Contact groups come from visibleGroups (the caller's and colleagues'
	// teams), every other type from the caller's own labels.
	q := `SELECT id FROM labels WHERE user_id=? AND type<>2`
	args := []any{c.userID}
	t := c.r.URL.Query().Get("Type")
	if t != "" {
		q += ` AND type=?`
		args = append(args, t)
	}
	rows, err := c.db().Query(q+` ORDER BY ord`, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if t == "" || t == strconv.Itoa(contactGroupLabelType) {
		groups, err := visibleGroups(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			ids = append(ids, g.ID)
		}
	}
	out := []J{}
	for _, id := range ids {
		l, err := s.labelJSON(c.db(), id)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	// The organization's contact group (org_contacts.go).
	if t := c.r.URL.Query().Get("Type"); t == "" || t == strconv.Itoa(contactGroupLabelType) {
		g, err := s.orgContactGroup(c.db(), c.userID)
		if err != nil {
			return nil, err
		}
		if g != nil {
			out = append(out, g)
		}
	}
	return J{"Labels": out}, nil
}

func intOr(p *int, d int) int {
	if p == nil {
		return d
	}
	return *p
}

func (s *Server) createLabel(c *ctx) (J, error) {
	var req labelReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Name) == "" || req.Type < 1 || req.Type > 5 {
		return nil, errBadInput
	}
	id := store.NewID()
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM labels WHERE user_id=? AND type=? AND name=?`, c.userID, req.Type, req.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A label with this name already exists")
		}
		var ord int
		if err := tx.QueryRow(`SELECT COALESCE(MAX(ord),0)+1 FROM labels WHERE user_id=?`, c.userID).Scan(&ord); err != nil {
			return err
		}
		team := 0
		if req.Type == contactGroupLabelType && intOr(req.Team, 0) == 1 {
			team = 1
		}
		if _, err := tx.Exec(`INSERT INTO labels(id,user_id,parent_id,name,type,color,ord,notify,expanded,sticky,team) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			id, c.userID, optStr(req.ParentID), req.Name, req.Type, req.Color, ord, intOr(req.Notify, 1), intOr(req.Expanded, 0), intOr(req.Sticky, 0), team); err != nil {
			return err
		}
		if req.Type == contactGroupLabelType {
			return addUserEventTarget(tx, c.userID, userEventContacts, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	l, err := s.labelJSON(c.db(), id)
	return J{"Label": l}, err
}

func (s *Server) updateLabel(c *ctx) (J, error) {
	var req labelReq
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Name) == "" {
		return nil, errBadInput
	}
	id := c.r.PathValue("id")
	if strings.HasPrefix(id, orgGroupPrefix) {
		return nil, errOrgContactReadOnly
	}
	err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		owner := c.userID
		var typ int
		if err := tx.QueryRow(`SELECT type FROM labels WHERE id=?`, id).Scan(&typ); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if typ == contactGroupLabelType {
			g, err := manageGroup(tx, c.userID, id)
			if err != nil {
				return err
			}
			owner = g.OwnerID
		}
		var team *int
		if typ == contactGroupLabelType && req.Team != nil {
			t := min(max(*req.Team, 0), 1)
			team = &t
		}
		if err := changed(tx.Exec(`UPDATE labels SET parent_id=?, name=?, color=?, notify=COALESCE(?,notify), expanded=COALESCE(?,expanded),
			sticky=COALESCE(?,sticky), team=COALESCE(?,team) WHERE id=? AND user_id=?`,
			optStr(req.ParentID), req.Name, req.Color, req.Notify, req.Expanded, req.Sticky, team, id, owner)); err != nil {
			return err
		}
		if typ == contactGroupLabelType {
			return notifyGroupOf(tx, id, owner)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	l, err := s.labelJSON(c.db(), id)
	return J{"Label": l}, err
}

func (s *Server) deleteLabel(c *ctx) (J, error) {
	return J{}, s.deleteOneLabel(c, c.r.PathValue("id"))
}

// deleteLabels deletes several labels; the Contacts panel deletes contact
// groups this way.
func (s *Server) deleteLabels(c *ctx) (J, error) {
	var req struct{ LabelIDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.LabelIDs) == 0 || len(req.LabelIDs) > maxBatch {
		return nil, errBadInput
	}
	responses := []J{}
	for _, id := range req.LabelIDs {
		resp := J{"Code": codeOK}
		var ae *apiError
		if err := s.deleteOneLabel(c, id); errors.As(err, &ae) {
			resp = J{"Code": ae.Code, "Error": ae.Message}
		} else if err != nil {
			return nil, err
		}
		responses = append(responses, J{"ID": id, "Response": resp})
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

func (s *Server) deleteOneLabel(c *ctx, id string) error {
	if strings.HasPrefix(id, orgGroupPrefix) {
		return errOrgContactReadOnly
	}
	return s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		owner := c.userID
		var typ int
		if err := tx.QueryRow(`SELECT type FROM labels WHERE id=?`, id).Scan(&typ); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if typ == contactGroupLabelType {
			g, err := manageGroup(tx, c.userID, id)
			if err != nil {
				return err
			}
			owner = g.OwnerID
			// Announce first, while the members are still known.
			if err := notifyGroupOf(tx, id, owner); err != nil {
				return err
			}
		}
		return changed(tx.Exec(`DELETE FROM labels WHERE id=? AND user_id=?`, id, owner))
	})
}

// labelAvailable says whether the caller may create a label of that name
// and type.
func (s *Server) labelAvailable(c *ctx) (J, error) {
	q := c.r.URL.Query()
	name := strings.TrimSpace(q.Get("Name"))
	if name == "" {
		return nil, errBadInput
	}
	var n int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM labels WHERE user_id=? AND type=? AND name=?`, c.userID, q.Get("Type"), name).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, errf(http.StatusUnprocessableEntity, codeAlreadyExists, "A label with this name already exists")
	}
	return J{}, nil
}

// ---- Contacts ----

// A contact is a list of vCard "cards". Types 0 (clear) and 2 (clear and
// signed) are readable by the server; 1 and 3 are encrypted. The name and
// email addresses are taken from the readable cards, as clients expect them
// in listings and autocomplete.
type contactCard struct {
	Type      int
	Data      string
	Signature *string `json:",omitempty"`
}

func parseVCard(cards []contactCard) (name string, emails []string) {
	for _, card := range cards {
		if card.Type != 0 && card.Type != 2 {
			continue
		}
		for _, line := range strings.Split(strings.ReplaceAll(card.Data, "\r\n", "\n"), "\n") {
			key, val, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			prop := strings.ToUpper(key)
			if i := strings.IndexByte(prop, ';'); i >= 0 {
				prop = prop[:i]
			}
			if j := strings.LastIndexByte(prop, '.'); j >= 0 { // item1.EMAIL
				prop = prop[j+1:]
			}
			switch prop {
			case "FN":
				if name == "" {
					name = strings.TrimSpace(val)
				}
			case "EMAIL":
				if e := strings.TrimSpace(val); e != "" {
					emails = append(emails, e)
				}
			}
		}
	}
	if name == "" && len(emails) > 0 {
		name = emails[0]
	}
	return name, emails
}

func (s *Server) contactEmailsJSON(q querier, where string, args ...any) ([]J, error) {
	rows, err := q.Query(`SELECT id, contact_id, name, email, ord,
		EXISTS(SELECT 1 FROM addresses a WHERE a.email=contact_emails.email COLLATE NOCASE)
		FROM contact_emails WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []J{}
	for rows.Next() {
		var id, contactID, name, email string
		var ord, proton int
		if err := rows.Scan(&id, &contactID, &name, &email, &ord, &proton); err != nil {
			return nil, err
		}
		defaults := 0
		if ord == 1 {
			defaults = 1
		}
		out = append(out, J{"ID": id, "Name": name, "Email": email, "Defaults": defaults, "Order": ord, "ContactID": contactID,
			"CanonicalEmail": strings.ToLower(email), "LabelIDs": []string{}, "IsProton": min(proton, 1), "LastUsedTime": 0, "Type": []string{}})
	}
	return out, rows.Err()
}

func (s *Server) contactJSON(q querier, userID, id string, withCards bool) (J, error) {
	var name, cards string
	var created, modified int64
	err := q.QueryRow(`SELECT name, cards, created, modified FROM contacts WHERE id=? AND user_id=?`, id, userID).Scan(&name, &cards, &created, &modified)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	emails, err := s.contactEmailsJSON(q, `contact_id=? ORDER BY ord`, id)
	if err != nil {
		return nil, err
	}
	out := J{"ID": id, "Name": name, "UID": id, "Size": len(cards), "CreateTime": created, "ModifyTime": modified,
		"ContactEmails": emails, "LabelIDs": []string{}}
	if withCards {
		var cs []contactCard
		json.Unmarshal([]byte(cards), &cs)
		out["Cards"] = cs
	}
	return out, nil
}

// storeContact writes a contact's cards and refreshes its email list.
func storeContact(tx *sql.Tx, userID, id string, cards []contactCard, create bool) error {
	name, emails := parseVCard(cards)
	raw, _ := json.Marshal(cards)
	now := store.Now()
	if create {
		if _, err := tx.Exec(`INSERT INTO contacts(id,user_id,name,cards,created,modified) VALUES(?,?,?,?,?,?)`, id, userID, name, string(raw), now, now); err != nil {
			return err
		}
	} else if err := changed(tx.Exec(`UPDATE contacts SET name=?, cards=?, modified=? WHERE id=? AND user_id=?`, name, string(raw), now, id, userID)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM contact_emails WHERE contact_id=?`, id); err != nil {
		return err
	}
	for i, e := range emails {
		if _, err := tx.Exec(`INSERT INTO contact_emails(id,contact_id,user_id,name,email,ord) VALUES(?,?,?,?,?,?)`,
			store.NewID(), id, userID, name, e, i+1); err != nil {
			return err
		}
	}
	// The user's other apps reload their contacts.
	return addUserEventTarget(tx, userID, userEventContacts, "")
}

func validCards(cards []contactCard) bool {
	if len(cards) == 0 {
		return false
	}
	for _, c := range cards {
		if c.Type < 0 || c.Type > 3 || c.Data == "" {
			return false
		}
	}
	return true
}

func paging(c *ctx, def int) (page, size int) {
	q := c.r.URL.Query()
	page, _ = strconv.Atoi(q.Get("Page"))
	size, _ = strconv.Atoi(q.Get("PageSize"))
	if page < 0 {
		page = 0
	}
	if size <= 0 || size > 1000 {
		size = def
	}
	return page, size
}

// orgWindow is the part of the organization contacts that falls on a page
// that lists personal ones first: personal holds the number of personal
// entries in the whole listing.
func orgWindow(org []orgContact, personal, page, size int) []orgContact {
	start := max(page*size-personal, 0)
	end := min((page+1)*size-personal, len(org))
	if start >= end {
		return nil
	}
	return org[start:end]
}

// listContacts lists the caller's own contacts, then their organization's
// members (org_contacts.go); with LabelID, only those in that contact group.
func (s *Server) listContacts(c *ctx) (J, error) { return s.contactsPage(c, false) }

// exportContacts is listContacts with each contact's cards, for exporting
// them as vCards.
func (s *Server) exportContacts(c *ctx) (J, error) { return s.contactsPage(c, true) }

// clearContacts deletes all of the caller's own contacts. The members of
// their organization stay.
func (s *Server) clearContacts(c *ctx) (J, error) {
	return J{}, s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM contact_emails WHERE user_id=?`, c.userID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM contacts WHERE user_id=?`, c.userID); err != nil {
			return err
		}
		return addUserEventTarget(tx, c.userID, userEventContacts, "")
	})
}

func (s *Server) contactsPage(c *ctx, withCards bool) (J, error) {
	page, size := paging(c, 100)
	labelID := c.r.URL.Query().Get("LabelID")
	labels, err := groupLabels(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	var total int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM contacts WHERE user_id=?`, c.userID).Scan(&total); err != nil {
		return nil, err
	}
	org, err := orgContacts(c.db(), c.userID, "")
	if err != nil {
		return nil, err
	}
	q, args := `SELECT id FROM contacts WHERE user_id=? ORDER BY name, id`, []any{c.userID}
	if labelID == "" {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, size, page*size)
	}
	rows, err := c.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []J{}
	for _, id := range ids {
		j, err := s.contactJSON(c.db(), c.userID, id, withCards)
		if err != nil {
			return nil, err
		}
		applyContactGroupLabels(j, labels)
		out = append(out, j)
	}
	if labelID == "" {
		for _, o := range orgWindow(org, total, page, size) {
			j := o.contactJSON(withCards)
			applyContactGroupLabels(j, labels)
			out = append(out, j)
		}
		return J{"Total": total + len(org), "Contacts": out}, nil
	}
	for _, o := range org {
		j := o.contactJSON(withCards)
		applyContactGroupLabels(j, labels)
		out = append(out, j)
	}
	return pageOf(out, labelID, page, size, "Contacts"), nil
}

// pageOf keeps the entries of list in contact group labelID and returns one
// page of them under key.
func pageOf(list []J, labelID string, page, size int, key string) J {
	kept := []J{}
	for _, j := range list {
		if hasLabel(j, labelID) {
			kept = append(kept, j)
		}
	}
	start, end := min(page*size, len(kept)), min((page+1)*size, len(kept))
	return J{"Total": len(kept), key: kept[start:end]}
}

// listContactEmails lists the addresses of the caller's own contacts, then
// those of their organization's members, which the share dialog's people
// autocomplete searches; with LabelID, only those in that contact group.
func (s *Server) listContactEmails(c *ctx) (J, error) {
	page, size := paging(c, 100)
	labelID := c.r.URL.Query().Get("LabelID")
	labels, err := groupLabels(c.db(), c.userID)
	if err != nil {
		return nil, err
	}
	where := `user_id=?`
	args := []any{c.userID}
	email := c.r.URL.Query().Get("Email")
	if email != "" {
		where += ` AND email=? COLLATE NOCASE`
		args = append(args, email)
	}
	var total int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM contact_emails WHERE `+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	org, err := orgContacts(c.db(), c.userID, email)
	if err != nil {
		return nil, err
	}
	order := where + ` ORDER BY name, ord`
	if labelID == "" {
		order += ` LIMIT ? OFFSET ?`
		args = append(args, size, page*size)
	}
	emails, err := s.contactEmailsJSON(c.db(), order, args...)
	if err != nil {
		return nil, err
	}
	window := org
	if labelID == "" {
		window = orgWindow(org, total, page, size)
	}
	for _, o := range window {
		emails = append(emails, o.emailJSON())
	}
	applyGroupLabels(emails, labels)
	if labelID != "" {
		return pageOf(emails, labelID, page, size, "ContactEmails"), nil
	}
	return J{"Total": total + len(org), "ContactEmails": emails}, nil
}

func (s *Server) getContact(c *ctx) (J, error) {
	if id := c.r.PathValue("id"); isOrgContactID(id) {
		o, err := orgContactByID(c.db(), c.userID, id)
		if err != nil {
			return nil, err
		}
		j := o.contactJSON(true)
		return J{"Contact": j}, s.labelContact(c.db(), c.userID, j)
	}
	j, err := s.contactJSON(c.db(), c.userID, c.r.PathValue("id"), true)
	if err != nil {
		return nil, err
	}
	return J{"Contact": j}, s.labelContact(c.db(), c.userID, j)
}

// labelContact adds the contact groups to a contact.
func (s *Server) labelContact(q querier, userID string, j J) error {
	labels, err := groupLabels(q, userID)
	if err == nil {
		applyContactGroupLabels(j, labels)
	}
	return err
}

func (s *Server) createContacts(c *ctx) (J, error) {
	var req struct {
		Contacts []struct{ Cards []contactCard }
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.Contacts) == 0 || len(req.Contacts) > maxBatch {
		return nil, errBadInput
	}
	responses := []J{}
	for i, ct := range req.Contacts {
		if !validCards(ct.Cards) {
			responses = append(responses, J{"Index": i, "Response": J{"Code": codeInvalidValue, "Error": "Invalid contact"}})
			continue
		}
		id := store.NewID()
		if err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error { return storeContact(tx, c.userID, id, ct.Cards, true) }); err != nil {
			return nil, err
		}
		j, err := s.contactJSON(c.db(), c.userID, id, false)
		if err != nil {
			return nil, err
		}
		responses = append(responses, J{"Index": i, "Response": J{"Code": codeOK, "Contact": j}})
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

func (s *Server) updateContact(c *ctx) (J, error) {
	var req struct{ Cards []contactCard }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if !validCards(req.Cards) {
		return nil, errBadInput
	}
	id := c.r.PathValue("id")
	if isOrgContactID(id) {
		if _, err := orgContactByID(c.db(), c.userID, id); err != nil {
			return nil, err
		}
		return nil, errOrgContactReadOnly
	}
	if err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error { return storeContact(tx, c.userID, id, req.Cards, false) }); err != nil {
		return nil, err
	}
	j, err := s.contactJSON(c.db(), c.userID, id, false)
	if err != nil {
		return nil, err
	}
	return J{"Contact": j}, nil
}

func (s *Server) deleteContacts(c *ctx) (J, error) {
	var req struct{ IDs []string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if len(req.IDs) == 0 || len(req.IDs) > maxBatch {
		return nil, errBadInput
	}
	responses := []J{}
	for _, id := range req.IDs {
		err := s.st.TxContext(c.Context(), func(tx *sql.Tx) error {
			if isOrgContactID(id) {
				if _, err := orgContactByID(tx, c.userID, id); err != nil {
					return err
				}
				return errOrgContactReadOnly
			}
			if err := changed(tx.Exec(`DELETE FROM contacts WHERE id=? AND user_id=?`, id, c.userID)); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM contact_emails WHERE contact_id=?`, id); err != nil {
				return err
			}
			return addUserEventTarget(tx, c.userID, userEventContacts, "")
		})
		resp := J{"Code": codeOK}
		var ae *apiError
		if errors.As(err, &ae) {
			resp = J{"Code": ae.Code, "Error": ae.Message}
		} else if err != nil {
			return nil, err
		}
		responses = append(responses, J{"ID": id, "Response": resp})
	}
	return J{"Code": codeOKMany, "Responses": responses}, nil
}

// ---- Key transparency ----

// The verified epoch a client uploads for its own address (the last epoch
// its self-audit checked) is kept and returned. Epochs are in kt_epochs.go.

func (s *Server) ownAddress(c *ctx, id string) error {
	var n int
	if err := c.db().QueryRow(`SELECT COUNT(*) FROM addresses WHERE id=? AND user_id=?`, id, c.userID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Server) getVerifiedEpoch(c *ctx) (J, error) {
	id := c.r.PathValue("addressID")
	if err := s.ownAddress(c, id); err != nil {
		return nil, err
	}
	var data, sig string
	err := c.db().QueryRow(`SELECT data, signature FROM kt_verified_epochs WHERE address_id=?`, id).Scan(&data, &sig)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	return J{"Data": data, "Signature": sig}, nil
}

func (s *Server) putVerifiedEpoch(c *ctx) (J, error) {
	var req struct{ Data, Signature string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	id := c.r.PathValue("addressID")
	if err := s.ownAddress(c, id); err != nil {
		return nil, err
	}
	if req.Data == "" || req.Signature == "" {
		return nil, errBadInput
	}
	_, err := c.db().Exec(`INSERT OR REPLACE INTO kt_verified_epochs(address_id, data, signature) VALUES(?,?,?)`, id, req.Data, req.Signature)
	return J{}, err
}

// ---- Payments and organizations ----

// paymentStatus reports every payment method as unavailable, which makes the
// apps hide their upgrade screens.
func (s *Server) paymentStatus(c *ctx) (J, error) {
	states := J{"Card": 0, "InApp": 0, "Paypal": 0}
	if strings.HasPrefix(c.r.URL.Path, "/payments/v5/") || strings.HasPrefix(c.r.URL.Path, "/api/payments/v5/") {
		return J{"VendorStates": states}, nil
	}
	return states, nil
}
