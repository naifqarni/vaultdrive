package server

import (
	"context"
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
	calendarUpdateOtherMember = func(c *ctx, q dbQuerier, _, target *calMember, body map[string]json.RawMessage) (J, error) {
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
	calendarDeleteHooks = append(calendarDeleteHooks, func(cx context.Context, q dbQuerier, calendarID string) error {
		return store.DeleteCalendarInvitations(cx, q, calendarID)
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
type calInvitation = store.CalendarInvitation

// calInvitationByID is an invitation of a calendar, or errNotFound.
func calInvitationByID(cx context.Context, q store.Querier, calendarID, id string) (*calInvitation, error) {
	v, err := store.GetCalendarInvitation(cx, q, calendarID, id)
	if errors.Is(err, store.ErrNotFound) {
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
func calendarPassphraseInvitationsJSON(cx context.Context, q store.Querier, passphraseID string) ([]J, error) {
	list, err := store.PassphraseInvitations(cx, q, passphraseID)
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
func calendarCurrentPassphrase(cx context.Context, q store.Querier, calendarID, memberID string) (id, dataPacket string, err error) {
	id, armored, err := store.CurrentMemberPassphrase(cx, q, calendarID, memberID, calKeyPrimary)
	if errors.Is(err, store.ErrNotFound) {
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
func calendarMemberByID(cx context.Context, q store.Querier, calendarID, memberID string) (*calMember, error) {
	m, err := store.CalendarMemberIn(cx, q, calendarID, memberID)
	if errors.Is(err, store.ErrNotFound) {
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
	if _, err := c.calendarMember(c.db(), calID, 0); err != nil {
		return nil, err
	}
	all, err := ownCalendarMembers(c.Context(), c.db(), c.userID, calID)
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
	if _, err := c.calendarMember(c.db(), calID, calPermReadMemberList); err != nil {
		return nil, err
	}
	all, err := calendarMembersCtx(c.Context(), c.db(), calID)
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
	link := fmt.Sprintf("%s/share?CalendarID=%s&InvitationID=%s", c.mailAppURL("calendar", inv.InviteeEmail),
		url.QueryEscape(inv.CalendarID), url.QueryEscape(inv.ID))
	subject, body := calendarShareMail(s.mailLang(c.db(), inv.InviteeEmail, c.userID), s.brand(), inv.InviterEmail, inv.CalendarName,
		inv.InviteeEmail, link, time.Unix(inv.ExpirationTime, 0))
	s.queueMail(mailCalendarShare, inv.InviteeEmail, subject, body)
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
	inviterEmail, err := userAddressEmail(c.Context(), tx, c.userID, inviterAddr)
	if err != nil {
		return nil, err
	}
	passID, dataPacket, err := calendarCurrentPassphrase(c.Context(), tx, calID, me.ID)
	if err != nil {
		return nil, err
	}
	now := store.Now()
	taken, err := store.CalendarSeatsTaken(c.Context(), tx, calID, calPermSuperOwner, calInvitePending, now)
	if err != nil {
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
	n, err := store.UserCalendarAccess(c.Context(), tx, calID, inviteeID, calFlagLostAccess, calInvitePending, store.Now())
	if err != nil {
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
	if err := store.DeleteAddressInvitations(c.Context(), tx, calID, inviteeAddr); err != nil {
		return nil, err
	}
	id, now := store.NewID(), store.Now()
	exp := now + int64(calInvitationTTL/time.Second)
	if err := store.AddCalendarInvitation(c.Context(), tx, &calInvitation{ID: id, CalendarID: calID, InviterMemberID: me.ID,
		InviterAddressID: inviterAddr, InviterEmail: inviterEmail, InviteeEmail: strings.TrimSpace(email), InviteeUserID: inviteeID,
		InviteeAddressID: inviteeAddr, Permissions: perms, PassphraseID: passID, Passphrase: armored, Signature: signature,
		Status: calInvitePending, CreateTime: now, ExpirationTime: exp}); err != nil {
		return nil, err
	}
	return calInvitationByID(c.Context(), tx, calID, id)
}

// setCalendarMemberPermissions changes another member's permissions; the
// caller must be an administrator, and the owner keeps theirs.
func setCalendarMemberPermissions(c *ctx, tx dbQuerier, calID string, target *calMember, perms int) error {
	if _, err := c.calendarMember(tx, calID, calPermAdmin); err != nil {
		return err
	}
	if target.Permissions&calPermSuperOwner != 0 {
		return errCalendarOwnerMember
	}
	if !validCalendarSharePermissions(perms) {
		return errBadInput
	}
	if err := store.SetCalendarMemberPermissions(c.Context(), tx, target.ID, perms); err != nil {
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
		m, err := calendarMemberByID(c.Context(), tx, calID, memberID)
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
		m, err := calendarMemberByID(c.Context(), tx, calID, memberID)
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
		if err := deleteSharedCalendarMember(c.Context(), tx, m); err != nil {
			return err
		}
		return calendarMemberGone(c.Context(), tx, m)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// deleteSharedCalendarMember deletes a member with its copies of the
// passphrase, its settings and the invitation it accepted.
func deleteSharedCalendarMember(cx context.Context, q store.Querier, m *calMember) error {
	return store.DeleteSharedCalendarMember(cx, q, m, calInviteAccepted)
}

// calendarMemberGone tells the member's account that the member is gone,
// and the calendar too unless another of its addresses is still a member.
func calendarMemberGone(cx context.Context, q dbQuerier, m *calMember) error {
	if err := addCalendarUserEvent(q, m.UserID, userEventCalendarMember, calActionDelete, m.ID); err != nil {
		return err
	}
	left, err := store.CountUserCalendarMembers(cx, q, m.CalendarID, m.UserID)
	if err != nil {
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
	list, err := store.UserInvitations(c.Context(), c.db(), c.userID, calInvitePending)
	if err != nil {
		return nil, err
	}
	return J{"Invitations": calendarInvitationsJSON(list)}, nil
}

// listCalendarInvitations lists a calendar's invitations, answered ones
// included, for its administrators.
func (s *Server) listCalendarInvitations(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermAdmin); err != nil {
		return nil, err
	}
	list, err := store.CalendarInvitations(c.Context(), c.db(), calID)
	if err != nil {
		return nil, err
	}
	return J{"Invitations": calendarInvitationsJSON(list)}, nil
}

// getCalendarInvitation answers an invitation to its invitee and to the
// calendar's administrators.
func (s *Server) getCalendarInvitation(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	inv, err := calInvitationByID(c.Context(), c.db(), calID, c.r.PathValue("invitationID"))
	if err != nil {
		return nil, err
	}
	if inv.InviteeUserID != c.userID {
		if _, err := c.calendarMember(c.db(), calID, calPermAdmin); err != nil {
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
		inv, err := calInvitationByID(c.Context(), tx, calID, invID)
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
			if err := store.SetInvitationPermissions(c.Context(), tx, inv.ID, *req.Permissions); err != nil {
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
		return store.DeleteCalendarInvitation(c.Context(), tx, calID, invID)
	})
	if err != nil {
		return nil, err
	}
	return J{}, nil
}

// pendingInvitationFor is the caller's pending invitation to the calendar
// for one of their addresses, or errNotFound.
func pendingInvitationFor(c *ctx, q store.Querier, calID, addressID string) (*calInvitation, error) {
	list, err := store.AddressInvitations(c.Context(), q, calID, addressID, c.userID, calInvitePending)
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
		m, err := joinSharedCalendar(c.Context(), tx, inv, req.Signature)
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
func joinSharedCalendar(cx context.Context, tx *sql.Tx, inv *calInvitation, signature string) (*calMember, error) {
	if ok, err := store.CalendarPassphraseExists(cx, tx, inv.PassphraseID); err != nil {
		return nil, err
	} else if !ok {
		return nil, errf(422, codeNotAllowed, "The calendar's keys changed since the invitation; ask for a new one")
	}
	old, err := store.CalendarMemberAtAddress(cx, tx, inv.CalendarID, inv.InviteeAddressID)
	switch {
	case err == nil && old.Flags&calFlagLostAccess == 0:
		return nil, errf(422, codeAlreadyExists, "This address is already a member of the calendar")
	case err == nil:
		if err := deleteSharedCalendarMember(cx, tx, old); err != nil {
			return nil, err
		}
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	// The member sees the calendar as the owner named it.
	name, description, color, err := store.CalendarOwnerLook(cx, tx, inv.CalendarID, calPermSuperOwner)
	if err != nil {
		return nil, err
	}
	email, err := store.UserAddressEmail(cx, tx, inv.InviteeUserID, inv.InviteeAddressID)
	if err != nil {
		return nil, err
	}
	priority, err := store.NextCalendarPriority(cx, tx, inv.InviteeUserID)
	if err != nil {
		return nil, err
	}
	m := &calMember{ID: store.NewID(), CalendarID: inv.CalendarID, UserID: inv.InviteeUserID, AddressID: inv.InviteeAddressID,
		Email: email, Permissions: inv.Permissions, Name: name, Description: description, Color: color,
		Display: 1, Priority: priority, Flags: calFlagActive}
	now := store.Now()
	if err := store.AddCalendarMember(cx, tx, *m, now); err != nil {
		return nil, err
	}
	if err := store.AddMemberPassphrase(cx, tx, inv.PassphraseID, m.ID, inv.Passphrase, signature); err != nil {
		return nil, err
	}
	if err := insertCalendarSettings(cx, tx, store.NewID(), m.ID, m.CalendarID); err != nil {
		return nil, err
	}
	if err := store.SetInvitationStatus(cx, tx, inv.ID, calInviteAccepted); err != nil {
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
		list, err := store.AddressInvitations(c.Context(), tx, calID, addrID, c.userID, calInvitePending)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return errNotFound
		}
		return store.SetInvitationStatus(c.Context(), tx, list[len(list)-1].ID, calInviteRejected)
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
func revokeCalendarsAcross(cx context.Context, tx *sql.Tx, owner, other string) (int, error) {
	gone, err := store.CalendarMembersAcross(cx, tx, owner, other, calPermSuperOwner)
	if err != nil {
		return 0, err
	}
	for _, m := range gone {
		if err := deleteSharedCalendarMember(cx, tx, m); err != nil {
			return 0, err
		}
		if err := calendarMemberGone(cx, tx, m); err != nil {
			return 0, err
		}
	}
	n, err := store.DeleteInvitationsAcross(cx, tx, owner, other, calPermSuperOwner, calInvitePending)
	if err != nil {
		return 0, err
	}
	return len(gone) + n, nil
}
