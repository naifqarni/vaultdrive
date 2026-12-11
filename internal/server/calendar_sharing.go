package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Calendar sharing between accounts of this server (docs/calendar.md):
// members of a calendar other than its owner, and the invitations that make
// them (migration 20261211010000_calendar_sharing.sql).
//
// An administrator of a calendar (its owner) invites addresses hosted here.
// The client encrypts the calendar passphrase's session key to each
// invitee's address key and sends the key packet; the server joins it to
// the passphrase's data packet, so the invitee reads the same armored
// passphrase as every member. Accepting makes the invitee a member with
// their own copy of the passphrase, signed by them.
//
// Who may be invited follows Drive sharing (org_links.go): accounts of the
// same organization, of linked organizations, or personal accounts between
// themselves, within both organizations' sharing policies. Guests do not
// share.

const (
	calInvitePending  = 0
	calInviteAccepted = 1
	calInviteRejected = 2

	// calInvitationTTL is how long an invitation can be answered.
	calInvitationTTL = 30 * 24 * time.Hour

	// maxCalendarMembers is MAX_CALENDAR_MEMBERS: members other than the
	// owner plus pending invitations.
	maxCalendarMembers = 49

	// calSharePermissions are the bits a shared member may hold
	// (MEMBER_PERMISSIONS.EDIT at most).
	calSharePermissions = calPermWrite | calPermRead | calPermAvailability
)

var (
	errCalendarOwnerMember = errf(422, codeNotAllowed, "The owner of a calendar cannot be removed or changed")
	errCalendarNotSetUp    = errf(422, codeInvalidRequirements, "The calendar is not set up")
)

func (s *Server) calendarSharingRoutes() {
	s.handle("GET /calendar/v1/{calendarID}/members", true, s.queryCalendarMembers)
	s.handle("GET /calendar/v1/{calendarID}/members/all", true, s.allCalendarMembers)
	s.handle("POST /calendar/v1/{calendarID}/members", true, s.addCalendarMembers)
	s.handle("PUT /calendar/v1/{calendarID}/members/{memberID}/permission", true, s.updateCalendarMemberPermission)
	s.handle("DELETE /calendar/v1/{calendarID}/members/{memberID}", true, s.removeCalendarMember)
	s.handle("GET /calendar/v1/invitations", true, s.myCalendarInvitations)
	s.handle("GET /calendar/v1/{calendarID}/invitations", true, s.listCalendarInvitations)
	s.handle("GET /calendar/v1/{calendarID}/invitations/{invitationID}", true, s.getCalendarInvitation)
	s.handle("PUT /calendar/v1/{calendarID}/invitations/{invitationID}", true, s.updateCalendarInvitation)
	s.handle("DELETE /calendar/v1/{calendarID}/invitations/{invitationID}", true, s.deleteCalendarInvitation)
	s.handle("PUT /calendar/v1/{calendarID}/invitations/{addressID}/accept", true, s.acceptCalendarInvitation)
	s.handle("PUT /calendar/v1/{calendarID}/invitations/{addressID}/reject", true, s.rejectCalendarInvitation)
}

func init() {
	// PUT calendar/v1/{calendarID}/members/{memberID} on someone else's
	// member (core serves the caller's own): an administrator changes
	// their Permissions. The PassphraseKeyPacket is not needed: the member
	// keeps their copy of the passphrase.
	calendarUpdateOtherMember = func(c *ctx, q querier, _, target *calMember, body map[string]json.RawMessage) (J, error) {
		var perms int
		raw, ok := body["Permissions"]
		if !ok || json.Unmarshal(raw, &perms) != nil {
			return nil, errCalendarPermission
		}
		if err := setCalendarMemberPermissions(c, q, target.CalendarID, target, perms); err != nil {
			return nil, err
		}
		if err := addCalendarUserEvent(q, target.UserID, userEventCalendarMember, calActionUpdate, target.ID); err != nil {
			return nil, err
		}
		return J{"Member": calendarMemberJSON(target)}, nil
	}
	calendarDeleteHooks = append(calendarDeleteHooks, func(q querier, calendarID string) error {
		_, err := q.Exec(`DELETE FROM calendar_invitations WHERE calendar_id=?`, calendarID)
		return err
	})
}

// calendarLocks are the locks of a write to a calendar's members.
func calendarLocks(c *ctx, calendarID string) []string {
	return append(requestLocks(c), "calendar:"+calendarID)
}

func validCalendarSharePermissions(p int) bool {
	return p&calPermAvailability != 0 && p&^calSharePermissions == 0
}

// calInvitation is one row of calendar_invitations, with the calendar's
// name and colour as the inviter sees it.
type calInvitation struct {
	ID, CalendarID, InviterMemberID, InviterAddressID, InviterEmail string
	InviteeEmail, InviteeUserID, InviteeAddressID                   string
	Permissions                                                     int
	PassphraseID, Passphrase, Signature                             string
	Status                                                          int
	CreateTime, ExpirationTime                                      int64
	CalendarName, CalendarColor                                     string
}

const calInvitationSelect = `SELECT i.id, i.calendar_id, i.inviter_member_id, i.inviter_address_id, i.inviter_email,
	i.invitee_email, i.invitee_user_id, i.invitee_address_id, i.permissions, i.passphrase_id, i.passphrase, i.signature,
	i.status, i.create_time, i.expiration_time, COALESCE(m.name,''), COALESCE(m.color,'')
	FROM calendar_invitations i LEFT JOIN calendar_members m ON m.id=i.inviter_member_id`

func scanCalInvitation(row interface{ Scan(...any) error }) (*calInvitation, error) {
	var v calInvitation
	err := row.Scan(&v.ID, &v.CalendarID, &v.InviterMemberID, &v.InviterAddressID, &v.InviterEmail,
		&v.InviteeEmail, &v.InviteeUserID, &v.InviteeAddressID, &v.Permissions, &v.PassphraseID, &v.Passphrase, &v.Signature,
		&v.Status, &v.CreateTime, &v.ExpirationTime, &v.CalendarName, &v.CalendarColor)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func calInvitations(q querier, where string, args ...any) ([]*calInvitation, error) {
	rows, err := q.Query(calInvitationSelect+` WHERE `+where+` ORDER BY i.create_time, i.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*calInvitation
	for rows.Next() {
		v, err := scanCalInvitation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// calInvitationByID is an invitation of a calendar, or errNotFound.
func calInvitationByID(q querier, calendarID, id string) (*calInvitation, error) {
	v, err := scanCalInvitation(q.QueryRow(calInvitationSelect+` WHERE i.id=? AND i.calendar_id=?`, id, calendarID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return v, err
}

// calendarInvitationJSON is an invitation as the client reads it
// (CalendarMemberInvitation).
func calendarInvitationJSON(v *calInvitation) J {
	return J{
		"CalendarInvitationID": v.ID, "CalendarID": v.CalendarID, "Email": v.InviteeEmail,
		"Permissions": v.Permissions, "Status": v.Status, "CreateTime": v.CreateTime, "ExpirationTime": v.ExpirationTime,
		"Passphrase": v.Passphrase, "PassphraseID": v.PassphraseID, "Signature": v.Signature,
		"Calendar": J{"Name": v.CalendarName, "Color": v.CalendarColor, "SenderEmail": v.InviterEmail},
	}
}

func calendarInvitationsJSON(list []*calInvitation) []J {
	out := make([]J, 0, len(list))
	for _, v := range list {
		out = append(out, calendarInvitationJSON(v))
	}
	return out
}

// calendarPassphraseInvitationsJSON lists the invitations that carry a
// passphrase, as the Invitations of a passphrase (Passphrase.Invitations in
// GET calendar/v1/{id}/passphrases and bootstrap).
func calendarPassphraseInvitationsJSON(q querier, passphraseID string) ([]J, error) {
	list, err := calInvitations(q, `i.passphrase_id=?`, passphraseID)
	if err != nil {
		return nil, err
	}
	out := make([]J, 0, len(list))
	for _, v := range list {
		out = append(out, J{"CalendarID": v.CalendarID, "PassphraseID": v.PassphraseID, "InvitationID": v.ID,
			"Status": v.Status, "CreateTime": v.CreateTime, "ExpirationTime": v.ExpirationTime,
			"Permissions": v.Permissions, "Email": v.InviteeEmail})
	}
	return out, nil
}

// calendarCurrentPassphrase is the ID of the passphrase that locks the
// calendar's primary key, and its data packet (base64), read from the copy
// of memberID (every copy shares it).
func calendarCurrentPassphrase(q querier, calendarID, memberID string) (id, dataPacket string, err error) {
	var armored string
	err = q.QueryRow(`SELECT k.passphrase_id, mp.passphrase FROM calendar_keys k
		JOIN calendar_member_passphrases mp ON mp.passphrase_id=k.passphrase_id
		WHERE k.calendar_id=? AND k.flags & ? <> 0 AND mp.member_id=? ORDER BY k.created DESC LIMIT 1`, calendarID, calKeyPrimary, memberID).Scan(&id, &armored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errCalendarNotSetUp
	}
	if err != nil {
		return "", "", err
	}
	msg, err := crypto.NewPGPMessageFromArmored(armored)
	if err != nil {
		return "", "", err
	}
	split, err := msg.SplitMessage()
	if err != nil {
		return "", "", err
	}
	return id, base64.StdEncoding.EncodeToString(split.GetBinaryDataPacket()), nil
}

// calendarMemberByID is a member of the calendar, or errNotFound.
func calendarMemberByID(q querier, calendarID, memberID string) (*calMember, error) {
	m, err := scanCalMember(q.QueryRow(`SELECT `+calMemberCols+` FROM calendar_members WHERE id=? AND calendar_id=?`, memberID, calendarID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return m, err
}

func membersJSON(list []*calMember) []J {
	out := make([]J, 0, len(list))
	for _, m := range list {
		out = append(out, calendarMemberJSON(m))
	}
	return out
}

// queryCalendarMembers answers GET .../members (queryMembers), which the
// apps read as the caller's own members of the calendar
// (CalendarWithOwnMembers, reactivateCalendarKeys): every member may ask,
// and gets theirs. The calendar's settings list everyone with members/all.
func (s *Server) queryCalendarMembers(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(s.st.DB, calID, 0); err != nil {
		return nil, err
	}
	all, err := ownCalendarMembers(s.st.DB, c.userID, calID)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	page, _ := strconv.Atoi(q.Get("Page"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	if size <= 0 || size > 100 {
		size = 100
	}
	start := min(max(page, 0)*size, len(all))
	end := min(start+size, len(all))
	return J{"Members": membersJSON(all[start:end]), "Total": len(all)}, nil
}

func (s *Server) allCalendarMembers(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(s.st.DB, calID, calPermReadMemberList); err != nil {
		return nil, err
	}
	all, err := calendarMembers(s.st.DB, calID)
	if err != nil {
		return nil, err
	}
	return J{"Members": membersJSON(all)}, nil
}

type calendarInviteRequest struct {
	AddressID, Signature string
	Members              []struct {
		Email, PassphraseKeyPacket string
		Permissions                int
	}
}

// addCalendarMembers invites addresses to the calendar ({AddressID,
// Signature, Members: [{Email, PassphraseKeyPacket, Permissions}]}) and
// answers the new invitations.
func (s *Server) addCalendarMembers(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	var req calendarInviteRequest
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Signature == "" || len(req.Members) == 0 || len(req.Members) > maxCalendarMembers {
		return nil, errBadInput
	}
	for _, m := range req.Members {
		if strings.TrimSpace(m.Email) == "" || m.PassphraseKeyPacket == "" || !validCalendarSharePermissions(m.Permissions) {
			return nil, errBadInput
		}
	}
	if err := c.notGuest(); err != nil {
		return nil, err
	}
	var out []*calInvitation
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		var err error
		out, err = s.inviteCalendarMembers(c, tx, calID, &req)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, inv := range out {
		s.mailCalendarShare(c, inv)
	}
	return J{"Invitations": calendarInvitationsJSON(out)}, nil
}

// mailCalendarShare tells an invitee, by email, that a calendar was shared
// with them, with the link the Calendar app opens the invitation from
// (ShareInvitationContainer: /share?CalendarID=&InvitationID=). Addresses on
// the server's own domain receive no mail; their app shows the invitation.
func (s *Server) mailCalendarShare(c *ctx, inv *calInvitation) {
	if !s.mailable(c, inv.InviteeEmail) {
		return
	}
	brand := s.brand()
	name := itemPhrase(inv.CalendarName)
	link := fmt.Sprintf("%s/share?CalendarID=%s&InvitationID=%s", c.mailAppURL("calendar", inv.InviteeEmail),
		url.QueryEscape(inv.CalendarID), url.QueryEscape(inv.ID))
	s.queueMail(mailCalendarShare, inv.InviteeEmail, fmt.Sprintf("%s shared the calendar %s with you", inv.InviterEmail, name), fmt.Sprintf(
		`%s shared the calendar %s with you on %s.

Open it here to accept or decline, signed in as %s:

%s

The invitation expires on %s.

You received this because someone shared a calendar with your %s account.
`, inv.InviterEmail, name, brand, inv.InviteeEmail, link, time.Unix(inv.ExpirationTime, 0).UTC().Format("2 January 2006"), brand))
}

func (s *Server) inviteCalendarMembers(c *ctx, tx *sql.Tx, calID string, req *calendarInviteRequest) ([]*calInvitation, error) {
	me, err := c.calendarMember(tx, calID, calPermAdmin)
	if err != nil {
		return nil, err
	}
	inviterAddr := me.AddressID
	if req.AddressID != "" {
		inviterAddr = req.AddressID
	}
	inviterEmail, err := userAddressEmail(tx, c.userID, inviterAddr)
	if err != nil {
		return nil, err
	}
	passID, dataPacket, err := calendarCurrentPassphrase(tx, calID, me.ID)
	if err != nil {
		return nil, err
	}
	now := store.Now()
	var taken int
	if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM calendar_members WHERE calendar_id=?1 AND permissions & ?2 = 0) +
		(SELECT COUNT(*) FROM calendar_invitations WHERE calendar_id=?1 AND status=?3 AND expiration_time>?4)`,
		calID, calPermSuperOwner, calInvitePending, now).Scan(&taken); err != nil {
		return nil, err
	}
	if taken+len(req.Members) > maxCalendarMembers {
		return nil, errf(422, codeNotAllowed, "This calendar has reached the maximum number of members")
	}
	var out []*calInvitation
	for _, m := range req.Members {
		inv, err := s.inviteCalendarMember(c, tx, me, calID, inviterAddr, inviterEmail, passID, dataPacket, req.Signature, m.Email, m.PassphraseKeyPacket, m.Permissions)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, nil
}

func (s *Server) inviteCalendarMember(c *ctx, tx *sql.Tx, me *calMember, calID, inviterAddr, inviterEmail, passID, dataPacket, signature,
	email, keyPacket string, perms int) (*calInvitation, error) {
	inviteeID, inviteeAddr, found, err := s.addressFor(tx, c.tenantID, email)
	if err != nil {
		return nil, err
	}
	if !found {
		if _, _, exists, err := s.addressFor(tx, "", email); err != nil {
			return nil, err
		} else if exists {
			// Isolation does not tell who has an account elsewhere.
			return nil, refuse(c.tenantID, "drive.share_outside_refused", "calendarID="+calID, errNoAccount)
		}
		return nil, errNoAccount
	}
	if err := s.checkCalendarShare(c, tx, inviteeID, calID); err != nil {
		return nil, err
	}
	if g, err := guestHost(tx, inviteeID); err != nil {
		return nil, err
	} else if g != "" {
		return nil, errf(422, codeNotAllowed, "Guests cannot be invited to calendars")
	}
	var n int
	if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM calendar_members WHERE calendar_id=?1 AND user_id=?2 AND flags & ?3 = 0) +
		(SELECT COUNT(*) FROM calendar_invitations WHERE calendar_id=?1 AND invitee_user_id=?2 AND status=?4 AND expiration_time>?5)`,
		calID, inviteeID, calFlagLostAccess, calInvitePending, store.Now()).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, errf(422, codeAlreadyExists, "This person already has access or an invitation")
	}
	armored, err := armoredSplit(keyPacket, dataPacket)
	if err != nil {
		return nil, err
	}
	// Answered or expired invitations of the address make way.
	if _, err := tx.Exec(`DELETE FROM calendar_invitations WHERE calendar_id=? AND invitee_address_id=?`, calID, inviteeAddr); err != nil {
		return nil, err
	}
	id, now := store.NewID(), store.Now()
	exp := now + int64(calInvitationTTL/time.Second)
	if _, err := tx.Exec(`INSERT INTO calendar_invitations(id,calendar_id,inviter_member_id,inviter_address_id,inviter_email,invitee_email,
		invitee_user_id,invitee_address_id,permissions,passphrase_id,passphrase,signature,status,create_time,expiration_time)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, calID, me.ID, inviterAddr, inviterEmail, strings.TrimSpace(email),
		inviteeID, inviteeAddr, perms, passID, armored, signature, calInvitePending, now, exp); err != nil {
		return nil, err
	}
	return calInvitationByID(tx, calID, id)
}

// setCalendarMemberPermissions changes another member's permissions; the
// caller must be an administrator, and the owner keeps theirs.
func setCalendarMemberPermissions(c *ctx, tx querier, calID string, target *calMember, perms int) error {
	if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
		return err
	}
	if target.Permissions&calPermSuperOwner != 0 {
		return errCalendarOwnerMember
	}
	if !validCalendarSharePermissions(perms) {
		return errBadInput
	}
	if _, err := tx.Exec(`UPDATE calendar_members SET permissions=? WHERE id=?`, perms, target.ID); err != nil {
		return err
	}
	target.Permissions = perms
	return nil
}

// updateCalendarMemberPermission changes another member's permissions
// ({Permissions, PassphraseKeyPacket}; the key packet is not needed: the
// member keeps their copy of the passphrase).
func (s *Server) updateCalendarMemberPermission(c *ctx) (J, error) {
	calID, memberID := c.r.PathValue("calendarID"), c.r.PathValue("memberID")
	var req struct {
		Permissions         *int
		PassphraseKeyPacket string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Permissions == nil {
		return nil, errBadInput
	}
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, 0); err != nil {
			return err
		}
		m, err := calendarMemberByID(tx, calID, memberID)
		if err != nil {
			return err
		}
		if err := setCalendarMemberPermissions(c, tx, calID, m, *req.Permissions); err != nil {
			return err
		}
		if err := addCalendarUserEvent(tx, m.UserID, userEventCalendarMember, calActionUpdate, m.ID); err != nil {
			return err
		}
		out = calendarMemberJSON(m)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return J{"Member": out}, nil
}

// removeCalendarMember removes a member: an administrator removes anyone
// but the owner, and a member leaves a calendar shared with them.
func (s *Server) removeCalendarMember(c *ctx) (J, error) {
	calID, memberID := c.r.PathValue("calendarID"), c.r.PathValue("memberID")
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, 0); err != nil {
			return err
		}
		m, err := calendarMemberByID(tx, calID, memberID)
		if err != nil {
			return err
		}
		if m.UserID != c.userID {
			if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
				return err
			}
		}
		if m.Permissions&calPermSuperOwner != 0 {
			return errCalendarOwnerMember
		}
		if err := deleteSharedCalendarMember(tx, m); err != nil {
			return err
		}
		return calendarMemberGone(tx, m)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// deleteSharedCalendarMember deletes a member with its copies of the
// passphrase, its settings and the invitation it accepted.
func deleteSharedCalendarMember(q querier, m *calMember) error {
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM calendar_member_passphrases WHERE member_id=?`, []any{m.ID}},
		{`DELETE FROM calendar_settings WHERE member_id=?`, []any{m.ID}},
		{`DELETE FROM calendar_invitations WHERE calendar_id=? AND invitee_address_id=? AND status=?`, []any{m.CalendarID, m.AddressID, calInviteAccepted}},
		{`DELETE FROM calendar_members WHERE id=?`, []any{m.ID}},
	} {
		if _, err := q.Exec(stmt.sql, stmt.args...); err != nil {
			return err
		}
	}
	return nil
}

// calendarMemberGone tells the member's account that the member is gone,
// and the calendar too unless another of its addresses is still a member.
func calendarMemberGone(q querier, m *calMember) error {
	if err := addCalendarUserEvent(q, m.UserID, userEventCalendarMember, calActionDelete, m.ID); err != nil {
		return err
	}
	var left int
	if err := q.QueryRow(`SELECT COUNT(*) FROM calendar_members WHERE calendar_id=? AND user_id=?`, m.CalendarID, m.UserID).Scan(&left); err != nil {
		return err
	}
	action := calActionDelete
	if left > 0 {
		action = calActionUpdate
	}
	return addCalendarUserEvent(q, m.UserID, userEventCalendar, action, m.CalendarID)
}

// myCalendarInvitations lists the pending invitations to the caller's
// addresses, across calendars.
func (s *Server) myCalendarInvitations(c *ctx) (J, error) {
	list, err := calInvitations(s.st.DB, `i.invitee_user_id=? AND i.status=?`, c.userID, calInvitePending)
	if err != nil {
		return nil, err
	}
	return J{"Invitations": calendarInvitationsJSON(list)}, nil
}

// listCalendarInvitations lists a calendar's invitations, answered ones
// included, for its administrators.
func (s *Server) listCalendarInvitations(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(s.st.DB, calID, calPermAdmin); err != nil {
		return nil, err
	}
	list, err := calInvitations(s.st.DB, `i.calendar_id=?`, calID)
	if err != nil {
		return nil, err
	}
	return J{"Invitations": calendarInvitationsJSON(list)}, nil
}

// getCalendarInvitation answers an invitation to its invitee and to the
// calendar's administrators.
func (s *Server) getCalendarInvitation(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	inv, err := calInvitationByID(s.st.DB, calID, c.r.PathValue("invitationID"))
	if err != nil {
		return nil, err
	}
	if inv.InviteeUserID != c.userID {
		if _, err := c.calendarMember(s.st.DB, calID, calPermAdmin); err != nil {
			if errors.Is(err, errCalendarPermission) {
				return nil, errNotFound
			}
			return nil, err
		}
	}
	return J{"Invitation": calendarInvitationJSON(inv)}, nil
}

// updateCalendarInvitation changes the permissions a pending invitation
// offers.
func (s *Server) updateCalendarInvitation(c *ctx) (J, error) {
	calID, invID := c.r.PathValue("calendarID"), c.r.PathValue("invitationID")
	var req struct{ Permissions *int }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
			return err
		}
		inv, err := calInvitationByID(tx, calID, invID)
		if err != nil {
			return err
		}
		if req.Permissions != nil {
			if !validCalendarSharePermissions(*req.Permissions) {
				return errBadInput
			}
			if inv.Status != calInvitePending {
				return errf(422, codeNotAllowed, "The invitation was already answered")
			}
			if _, err := tx.Exec(`UPDATE calendar_invitations SET permissions=? WHERE id=?`, *req.Permissions, inv.ID); err != nil {
				return err
			}
			inv.Permissions = *req.Permissions
		}
		out = calendarInvitationJSON(inv)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return J{"Invitation": out}, nil
}

// deleteCalendarInvitation revokes a pending invitation or clears an
// answered one.
func (s *Server) deleteCalendarInvitation(c *ctx) (J, error) {
	calID, invID := c.r.PathValue("calendarID"), c.r.PathValue("invitationID")
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM calendar_invitations WHERE id=? AND calendar_id=?`, invID, calID)
		return changed(res, err)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// pendingInvitationFor is the caller's pending invitation to the calendar
// for one of their addresses, or errNotFound.
func pendingInvitationFor(c *ctx, q querier, calID, addressID string) (*calInvitation, error) {
	list, err := calInvitations(q, `i.calendar_id=? AND i.invitee_address_id=? AND i.invitee_user_id=? AND i.status=?`,
		calID, addressID, c.userID, calInvitePending)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errNotFound
	}
	inv := list[len(list)-1]
	if inv.ExpirationTime <= store.Now() {
		return nil, errf(422, codeNotAllowed, "The invitation has expired")
	}
	return inv, nil
}

// acceptCalendarInvitation makes the caller's address a member of the
// calendar ({Signature}: their signature of the passphrase), with the
// invitation's copy of the passphrase.
func (s *Server) acceptCalendarInvitation(c *ctx) (J, error) {
	calID, addrID := c.r.PathValue("calendarID"), c.r.PathValue("addressID")
	var req struct{ Signature string }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Signature == "" {
		return nil, errBadInput
	}
	var out J
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		inv, err := pendingInvitationFor(c, tx, calID, addrID)
		if err != nil {
			return err
		}
		// The rules are those of now, not of when the invitation was made:
		// the organizations may have unlinked since, a sharing policy may
		// have tightened, the invitee may have left.
		if err := s.checkCalendarShare(c, tx, c.userID, calID); err != nil {
			return err
		}
		m, err := joinSharedCalendar(tx, inv, req.Signature)
		if err != nil {
			return err
		}
		out = calendarMemberJSON(m)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return J{"Member": out}, nil
}

// joinSharedCalendar makes the member an invitation names: its copy of the
// passphrase, its settings, and the account events that bring the calendar
// to the invitee's apps. A member of the address left from before a key
// reset (LOST_ACCESS) is replaced.
func joinSharedCalendar(tx *sql.Tx, inv *calInvitation, signature string) (*calMember, error) {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM calendar_passphrases WHERE id=?`, inv.PassphraseID).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errf(422, codeNotAllowed, "The calendar's keys changed since the invitation; ask for a new one")
	}
	old, err := scanCalMember(tx.QueryRow(`SELECT `+calMemberCols+` FROM calendar_members WHERE calendar_id=? AND address_id=?`, inv.CalendarID, inv.InviteeAddressID))
	switch {
	case err == nil && old.Flags&calFlagLostAccess == 0:
		return nil, errf(422, codeAlreadyExists, "This address is already a member of the calendar")
	case err == nil:
		if err := deleteSharedCalendarMember(tx, old); err != nil {
			return nil, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	// The member sees the calendar as the owner named it.
	var name, description, color string
	if err := tx.QueryRow(`SELECT name, description, color FROM calendar_members WHERE calendar_id=?
		ORDER BY permissions & ? DESC, created LIMIT 1`, inv.CalendarID, calPermSuperOwner).Scan(&name, &description, &color); err != nil {
		return nil, err
	}
	var email string
	if err := tx.QueryRow(`SELECT email FROM addresses WHERE id=? AND user_id=?`, inv.InviteeAddressID, inv.InviteeUserID).Scan(&email); err != nil {
		return nil, err
	}
	var priority int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(priority),0)+1 FROM calendar_members WHERE user_id=?`, inv.InviteeUserID).Scan(&priority); err != nil {
		return nil, err
	}
	m := &calMember{ID: store.NewID(), CalendarID: inv.CalendarID, UserID: inv.InviteeUserID, AddressID: inv.InviteeAddressID,
		Email: email, Permissions: inv.Permissions, Name: name, Description: description, Color: color,
		Display: 1, Priority: priority, Flags: calFlagActive}
	now := store.Now()
	if _, err := tx.Exec(`INSERT INTO calendar_members(id,calendar_id,user_id,address_id,email,permissions,name,description,color,display,priority,flags,created)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.ID, m.CalendarID, m.UserID, m.AddressID, m.Email, m.Permissions,
		m.Name, m.Description, m.Color, m.Display, m.Priority, m.Flags, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO calendar_member_passphrases(passphrase_id,member_id,passphrase,signature) VALUES(?,?,?,?)`,
		inv.PassphraseID, m.ID, inv.Passphrase, signature); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO calendar_settings(id,member_id,calendar_id) VALUES(?,?,?)`, store.NewID(), m.ID, m.CalendarID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE calendar_invitations SET status=? WHERE id=?`, calInviteAccepted, inv.ID); err != nil {
		return nil, err
	}
	if err := addCalendarUserEvent(tx, m.UserID, userEventCalendar, calActionCreate, m.CalendarID); err != nil {
		return nil, err
	}
	if err := addCalendarUserEvent(tx, m.UserID, userEventCalendarMember, calActionCreate, m.ID); err != nil {
		return nil, err
	}
	return m, nil
}

// rejectCalendarInvitation declines the caller's invitation; the inviter
// sees it declined until they delete it.
func (s *Server) rejectCalendarInvitation(c *ctx) (J, error) {
	calID, addrID := c.r.PathValue("calendarID"), c.r.PathValue("addressID")
	err := s.st.TxContext(store.WithLocks(c.Context(), calendarLocks(c, calID)...), func(tx *sql.Tx) error {
		list, err := calInvitations(tx, `i.calendar_id=? AND i.invitee_address_id=? AND i.invitee_user_id=? AND i.status=?`,
			calID, addrID, c.userID, calInvitePending)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return errNotFound
		}
		_, err = tx.Exec(`UPDATE calendar_invitations SET status=? WHERE id=?`, calInviteRejected, list[len(list)-1].ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// revokeCalendarsAcross is revokeAcross for calendars: the accounts of
// tenant other (not guests) lose their memberships of, and their pending
// invitations to, the calendars owned by accounts of tenant owner. Each
// account is told that the calendar is gone. It returns how many
// memberships and invitations it removed.
func revokeCalendarsAcross(tx *sql.Tx, owner, other string) (int, error) {
	const ofOwner = `calendar_id IN (SELECT om.calendar_id FROM calendar_members om JOIN users ou ON ou.id=om.user_id
		WHERE om.permissions & ?1 <> 0 AND ou.tenant_id=?2)`
	const ofOther = `IN (SELECT id FROM users WHERE tenant_id=?3 AND guest_of='')`
	rows, err := tx.Query(`SELECT `+calMemberCols+` FROM calendar_members WHERE permissions & ?1 = 0 AND `+ofOwner+`
		AND user_id `+ofOther+` ORDER BY created, id`, calPermSuperOwner, owner, other)
	if err != nil {
		return 0, err
	}
	var gone []*calMember
	for rows.Next() {
		m, err := scanCalMember(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		gone = append(gone, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, m := range gone {
		if err := deleteSharedCalendarMember(tx, m); err != nil {
			return 0, err
		}
		if err := calendarMemberGone(tx, m); err != nil {
			return 0, err
		}
	}
	res, err := tx.Exec(`DELETE FROM calendar_invitations WHERE status=?4 AND `+ofOwner+` AND invitee_user_id `+ofOther,
		calPermSuperOwner, owner, other, calInvitePending)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return len(gone) + int(n), nil
}
