package server

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Event invitations held for an attendee who has no calendar yet
// (migration 20261225163000_calendar_held_invites.sql).
//
// Proton delivers every invitation by email (iMIP: an ICS in a message to
// the attendee's mailbox, RFC 6047), and Calendar adds it from the mail
// whenever the attendee gets to it. This server has no mailbox: an
// attendee hosted here gets an invitation copy in their calendar
// (calendar_attendees.go), and mail_send.go sends hosted attendees nothing.
// An attendee who never opened Calendar has no calendar for the copy, so
// the invitation is held here instead, and delivered when they set up
// their first calendar (setupCalendar). The organizer's attendee list has
// them as not answered meanwhile, as for any invitation.
//
// A held invitation is input from another user, so:
//   - it holds no event content, only the organizer's shared event, the
//     attendee's address and the session key packet the organizer's app
//     encrypted to that address (which the server cannot read); delivery
//     copies the organizer's event as it is then;
//   - it is made only when the organizer may reach the attendee (the
//     calendar sharing rule, checked by inviteAttendee) and that is checked
//     again at delivery, with the attendee's address and the event;
//   - an attendee holds at most heldInvitesPerInvitee, a sender at most
//     heldInvitesPerSender, each waits at most heldInviteTTL, and the key
//     packet is at most heldInviteKeyPacketMax long;
//   - removing the attendee, deleting the event or its calendar, or the
//     attendee leaving the organization or being deleted drops it.
//
// When mail can reach the attendee's address (another domain, with SMTP
// set up), they are told by email that an invitation waits in Calendar.

const (
	// heldInviteTTL is how long an invitation waits for its attendee's
	// first calendar.
	heldInviteTTL = 180 * 24 * time.Hour
	// heldInvitesPerInvitee bounds the invitations waiting for one account.
	heldInvitesPerInvitee = 500
	// heldInvitesPerSender bounds the invitations one account has waiting
	// for others.
	heldInvitesPerSender = 2000
	// heldInvitesPerPair bounds the invitations one account has waiting for
	// one attendee, so that no single sender fills an attendee's
	// heldInvitesPerInvitee.
	heldInvitesPerPair = 50
	// heldInviteMailEvery is how often at most an attendee is emailed about
	// invitations waiting for them, however many arrive.
	heldInviteMailEvery = 24 * time.Hour
	// heldInviteKeyPacketMax bounds the base64 key packet: a PKESK packet
	// for one key is well under 1 KB.
	heldInviteKeyPacketMax = 4096
)

// errHeldInvitesSender refuses an organizer with too many invitations
// waiting. An attendee with too many waiting (overall, or from this
// sender) gets the invitation not held instead, with no error: an error
// would let anyone who may reach an attendee stop everyone else's events
// from saving, and would tell the organizer the attendee has an account
// with no calendar.
var errHeldInvitesSender = errf(422, codeNotAllowed, "You have too many invitations waiting for attendees")

// holdInvite holds the invitation to the organizer's event e for the
// attendee userID, who has no calendar yet. Holding it again (the
// organizer adds them back) refreshes it.
func (s *Server) holdInvite(c *ctx, q dbQuerier, e *calEvent, userID, addressID, email, keyPacket string) error {
	cx := c.Context()
	if len(keyPacket) > heldInviteKeyPacketMax {
		return errf(422, codeInvalidValue, "Invalid key packet")
	}
	exists, err := store.HeldInviteExists(cx, q, e.SharedEventID, userID)
	if err != nil {
		return err
	}
	now := s.now()
	expires := now.Add(heldInviteTTL).Unix()
	if exists {
		return store.RefreshHeldInvite(cx, q, e.SharedEventID, userID, addressID, keyPacket, c.userID, expires)
	}
	forInvitee, bySender, pair, err := store.HeldInviteCounts(cx, q, userID, c.userID, now.Unix())
	if err != nil {
		return err
	}
	if bySender >= heldInvitesPerSender {
		return errHeldInvitesSender
	}
	if forInvitee >= heldInvitesPerInvitee || pair >= heldInvitesPerPair {
		return nil
	}
	if err := store.AddHeldInvite(cx, q, &store.HeldInvite{ID: store.NewID(), SharedEventID: e.SharedEventID, InviteeUserID: userID,
		AddressID: addressID, SenderID: c.userID, KeyPacket: keyPacket, Created: now.Unix(), Expires: expires}); err != nil {
		return err
	}
	return s.mailHeldInvite(c, q, e, addressID)
}

// heldMail is an email about an invitation held for an attendee.
type heldMail struct{ to, organizer string }

// mailHeldInvite notes that the attendee should be told, when mail reaches
// their address, that an invitation waits for them in Calendar. The event's
// details are encrypted, so the message names only the organizer. It goes
// to the attendee's address as stored, not as the organizer's app spelled
// it. The sync sends it once committed (sendHeldMails).
func (s *Server) mailHeldInvite(c *ctx, q store.Querier, e *calEvent, addressID string) error {
	email, err := store.AddressEmail(c.Context(), q, addressID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !s.mailable(c, email) {
		return nil
	}
	organizer, err := store.CalendarMemberEmail(c.Context(), q, e.CalendarID, c.userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	c.heldMails = append(c.heldMails, heldMail{to: email, organizer: organizer})
	return nil
}

// sendHeldMails sends the emails mailHeldInvite noted, after the sync's
// commit: at most one to an address every heldInviteMailEvery, so that
// adding and removing an attendee over and over sends no stream of mail.
func (s *Server) sendHeldMails(c *ctx) {
	sent := map[string]bool{}
	since := s.now().Add(-heldInviteMailEvery).Unix()
	for _, m := range c.heldMails {
		key := normEmail(m.to)
		if sent[key] {
			continue
		}
		sent[key] = true
		var n int
		if err := s.st.DB.QueryRowContext(c.Context(), `SELECT COUNT(*) FROM mail_outbox WHERE kind=? AND LOWER(recipient)=LOWER(?) AND created>?`,
			mailCalendarHeld, m.to, since).Scan(&n); err != nil {
			s.log.Error("calendar: held invitation mail", "err", err)
			continue
		}
		if n > 0 {
			continue
		}
		subject, body := calendarHeldInviteMail(s.mailLang(c.db(), m.to, c.userID), s.brand(), m.organizer, m.to, c.mailAppURL("calendar", m.to))
		s.queueMail(mailCalendarHeld, m.to, subject, body)
	}
	c.heldMails = nil
}

// heldInvite is one row of calendar_held_invites, with the organizer's
// event it is for.
type heldInvite struct {
	id, addressID, senderID, keyPacket string
	expires                            int64
	event                              *calEvent
}

// deliverHeldInvites puts the invitations held for the caller into their
// calendars: setupCalendar calls it once a calendar of theirs is ready.
// Each invitation is delivered or dropped, never kept: one that can no
// longer be delivered (expired, event gone, address gone, sharing no
// longer allowed) is dropped. A series goes before its single edits, so
// that the edits go to the calendar holding the series.
func (s *Server) deliverHeldInvites(c *ctx, q dbQuerier) error {
	held, err := store.UserHeldInvites(c.Context(), q, c.userID)
	if err != nil {
		return err
	}
	type row struct {
		heldInvite
		eventID, calendarID string
	}
	list := make([]row, 0, len(held))
	for _, h := range held {
		list = append(list, row{heldInvite: heldInvite{id: h.ID, addressID: h.AddressID, senderID: h.SenderID, keyPacket: h.KeyPacket,
			expires: h.Expires}, eventID: h.OrganizerEventID, calendarID: h.OrganizerCalendarID})
	}
	if len(list) == 0 {
		return nil
	}
	if err := store.DeleteUserHeldInvites(c.Context(), q, c.userID); err != nil {
		return err
	}
	if g, err := guestHost(q, c.userID); err != nil || g != "" {
		return err
	}
	now := s.now().Unix()
	var due []heldInvite
	for _, r := range list {
		if r.expires <= now || r.eventID == "" {
			continue
		}
		e, err := loadCalEvent(c.Context(), q, r.calendarID, r.eventID)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		ok, err := s.heldInviteAllowed(c.Context(), q, c.userID, r.addressID, r.senderID, e)
		if err != nil {
			return err
		}
		if ok {
			r.event = e
			due = append(due, r.heldInvite)
		}
	}
	slices.SortStableFunc(due, func(a, b heldInvite) int {
		switch {
		case a.event.RecurrenceID.Valid == b.event.RecurrenceID.Valid:
			return 0
		case a.event.RecurrenceID.Valid:
			return 1
		}
		return -1
	})
	for _, h := range due {
		if _, err := placeInviteCopy(c.Context(), q, h.event, c.userID, h.addressID, h.keyPacket); err != nil {
			return err
		}
	}
	return nil
}

// heldInviteAllowed checks a held invitation to the organizer's event e
// again at delivery: the address is still the attendee's, it is still
// among the event's attendees (its token), and the sender and the owner of
// the organizer's calendar may still reach them (the calendar sharing
// rule).
func (s *Server) heldInviteAllowed(cx context.Context, q dbQuerier, inviteeID, addressID, senderID string, e *calEvent) (bool, error) {
	calendarID := e.CalendarID
	email, err := store.UserAddressEmail(cx, q, inviteeID, addressID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ok, err := store.HasAttendeeToken(cx, q, e.SharedEventID, attendeeToken(e.UID, email)); err != nil || !ok {
		return false, err
	}
	sender, err := tenantOf(q, senderID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tenants := []string{sender}
	owner, err := store.CalendarOwnerTenant(cx, q, calendarID, calPermSuperOwner)
	if err != nil {
		return false, err
	}
	if owner != "" && owner != sender {
		tenants = append(tenants, owner)
	}
	if err := s.checkDirectShareTenants(q, tenants, inviteeID, calendarID); err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// pruneHeldInvites drops the invitations that waited too long (RunGC).
func (s *Server) pruneHeldInvites() error {
	return store.PruneHeldInvites(store.System(context.Background(), "expired calendar held invitations"), s.st.DB, s.now().Unix())
}
