package server

import (
	"context"
	"crypto/sha1" //nolint:gosec // the attendee token is SHA-1 by Proton's definition, not for security
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/naifqarni/vaultdrive/internal/store"
)

// Event attendees and invitations between accounts of this server
// (calendar_collab.go's share of the Calendar routes; migration
// 20261211020000_calendar_attendees.sql).
//
// The organizer's client sends, with an event's events/sync operation, the
// attendees' answers in clear (Attendees [{Token, Status, Comment}]) and,
// for each attendee whose address is hosted by Proton (here: by this
// server), the event's shared session key encrypted to that address
// (AddedProtonAttendees [{Email, AddressKeyPacket}]). For each such
// attendee this server can reach under organization isolation (the same
// rule as calendar sharing: org_links.go), it puts a copy of the event in
// the attendee's default calendar, readable with their address key, with
// IsProtonProtonInvite set: the invitation shows up with no email. Other
// attendees got the invitation by email (mail_send.go drops the recipients
// hosted here on purpose) and are skipped silently.
//
// The copies share the organizer's SharedEventID. The organizer's later
// updates are copied to them; RemovedAttendeeAddresses and the organizer's
// deletion delete them (the cancellation). The answers are kept once per
// shared event (calendar_event_attendees), so the attendee's reply
// (PUT .../attendees/{attendeeID}) is seen in the organizer's AttendeesInfo
// and in every copy. Only the attendee whose token matches one of their
// addresses (or a writer of the organizer's calendar) may answer.
func (s *Server) calendarAttendeeRoutes() {
	s.handle("GET /calendar/v1/events", true, s.calendarEventsByUID)
	s.handle("GET /calendar/v1/{calendarID}/events/{eventID}/attendees", true, s.calendarEventAttendees)
	s.handle("PUT /calendar/v1/{calendarID}/events/{eventID}/attendees/{attendeeID}", true, s.updateAttendeePartstat)
	s.handle("PUT /calendar/v1/{calendarID}/events/{eventID}/upgrade", true, s.upgradeP2PInvite)
	s.handle("PUT /calendar/v1/{calendarID}/events/{eventID}/attendee_delete_single_edit", true, s.attendeeDeleteSingleEdit)
	s.handle("PUT /calendar/v1/{calendarID}/events/{eventID}/personal", true, s.updatePersonalEventPart)
	s.handle("GET /core/v4/addresses/canonical", true, s.canonicalAddresses)
}

const (
	// calAttendeesPage is how many attendees AttendeesInfo and one page of
	// GET .../attendees hold (MAX_ATTENDEES is 100 in the client).
	calAttendeesPage = 100
	// calAttendeesMax bounds the attendees of one event.
	calAttendeesMax = 500
	// attendeeStatusAccepted is the largest ATTENDEE_STATUS_API.
	attendeeStatusAccepted = 3
	// canonicalEmailsMax is GET_CANONICAL_EMAILS_API_LIMIT.
	canonicalEmailsMax = 100
)

var (
	errBadAttendee  = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Invalid attendee")
	errNotAnInvite  = errf(http.StatusUnprocessableEntity, codeNotAllowed, "The event is not an invitation")
	errTooManyGuest = errf(http.StatusUnprocessableEntity, codeInvalidValue, "Too many attendees")
)

func init() {
	calendarSyncHooks.onEventSaved = calendarAttendeesSaved
	calendarSyncHooks.onAttendeesAdded = calendarAttendeesChanged
	calendarSyncHooks.onEventDeleted = calendarOrganizerDeleted
	calendarSyncHooks.eventJSON = calendarAttendeesInfo
	calendarDeleteHooks = append(calendarDeleteHooks, cancelCalendarInvites)
}

// ---- Stored answers ----

// calAttendee is one row of calendar_event_attendees.
type calAttendee struct {
	ID, Token  string
	Status     int
	UpdateTime sql.NullInt64
	Comment    sql.NullString
}

func calAttendeeJSON(a *calAttendee) J {
	var comment any
	if a.Comment.Valid {
		comment = json.RawMessage(a.Comment.String)
	}
	return J{"ID": a.ID, "Token": a.Token, "Status": a.Status, "UpdateTime": nullInt(a.UpdateTime), "Comment": comment}
}

// sharedAttendees lists the attendees of a shared event in the organizer's
// order, limit at a time from offset.
func sharedAttendees(q querier, sharedID string, offset, limit int) ([]*calAttendee, error) {
	rows, err := q.Query(`SELECT id, token, status, update_time, comment FROM calendar_event_attendees
		WHERE shared_event_id=? ORDER BY position, id LIMIT ? OFFSET ?`, sharedID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*calAttendee
	for rows.Next() {
		var a calAttendee
		if err := rows.Scan(&a.ID, &a.Token, &a.Status, &a.UpdateTime, &a.Comment); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// attendeesPage is one page of AttendeesInfo: {Attendees, MoreAttendees}.
func attendeesPage(q querier, sharedID string, page int) (J, error) {
	list, err := sharedAttendees(q, sharedID, page*calAttendeesPage, calAttendeesPage+1)
	if err != nil {
		return nil, err
	}
	more := 0
	if len(list) > calAttendeesPage {
		list, more = list[:calAttendeesPage], 1
	}
	out := make([]J, 0, len(list))
	for _, a := range list {
		out = append(out, calAttendeeJSON(a))
	}
	return J{"Attendees": out, "MoreAttendees": more}, nil
}

// calendarAttendeesInfo is the eventJSON hook: the first page of answers.
func calendarAttendeesInfo(q querier, _ string, out J) error {
	sharedID, _ := out["SharedEventID"].(string)
	info, err := attendeesPage(q, sharedID, 0)
	if err != nil {
		return err
	}
	out["AttendeesInfo"] = info
	return nil
}

// attendeeComment reads an attendee's Comment: absent or null (none), or
// {Message, Type} with Type ATTENDEE_COMMENT_ENCRYPTION_TYPE.
func attendeeComment(raw json.RawMessage) (sql.NullString, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return sql.NullString{}, nil
	}
	var cm struct {
		Message *string
		Type    int
	}
	if err := json.Unmarshal(raw, &cm); err != nil || cm.Message == nil || cm.Type < 0 || cm.Type > 1 || len(*cm.Message) > 64<<10 {
		return sql.NullString{}, errBadAttendee
	}
	b, err := json.Marshal(J{"Message": *cm.Message, "Type": cm.Type})
	return sql.NullString{String: string(b), Valid: true}, err
}

// syncAttendee is one entry of an events/sync Attendees list.
type syncAttendee struct {
	Token   string
	Status  int
	Comment json.RawMessage
}

// attendeesPayload is what the attendee code reads in an events/sync Event.
type attendeesPayload struct {
	Attendees             *[]syncAttendee
	AttendeesEventContent *[]syncCard
	AddedProtonAttendees  []struct {
		Email, AddressKeyPacket string
	}
	RemovedAttendeeAddresses []string
	IsBreakingChange         int
}

// storeAttendees replaces a shared event's attendees with the organizer's
// list. An attendee keeps their ID; their own answer (one with an
// UpdateTime) wins over the organizer's copy of it, unless the organizer
// made a breaking change, which asks everyone again.
func storeAttendees(q querier, sharedID string, list []syncAttendee, breaking bool) error {
	if len(list) > calAttendeesMax {
		return errTooManyGuest
	}
	seen := map[string]bool{}
	for _, a := range list {
		if a.Token == "" || len(a.Token) > 128 || seen[a.Token] || a.Status < 0 || a.Status > attendeeStatusAccepted {
			return errBadAttendee
		}
		seen[a.Token] = true
	}
	old, err := sharedAttendees(q, sharedID, 0, calAttendeesMax+1)
	if err != nil {
		return err
	}
	byToken := map[string]*calAttendee{}
	for _, a := range old {
		byToken[a.Token] = a
		if !seen[a.Token] {
			if _, err := q.Exec(`DELETE FROM calendar_event_attendees WHERE id=?`, a.ID); err != nil {
				return err
			}
		}
	}
	for i, a := range list {
		comment, err := attendeeComment(a.Comment)
		if err != nil {
			return err
		}
		prev := byToken[a.Token]
		if prev == nil {
			if _, err := q.Exec(`INSERT INTO calendar_event_attendees(id,shared_event_id,position,token,status,comment) VALUES(?,?,?,?,?,?)`,
				store.NewID(), sharedID, i, a.Token, a.Status, comment); err != nil {
				return err
			}
			continue
		}
		status, updated := a.Status, prev.UpdateTime
		switch {
		case status == prev.Status:
		case breaking:
			updated = sql.NullInt64{}
		case prev.UpdateTime.Valid:
			status = prev.Status // the attendee's own answer
		}
		if !comment.Valid && status == prev.Status && !breaking {
			comment = prev.Comment
		}
		if _, err := q.Exec(`UPDATE calendar_event_attendees SET position=?, status=?, update_time=?, comment=? WHERE id=?`,
			i, status, updated, comment, prev.ID); err != nil {
			return err
		}
	}
	return nil
}

// ---- The organizer's copy ----

// sharedOrganizer returns the organizer's copy of a shared event, as
// calendar_shared_events records it; ok is false for an event without
// attendees.
func sharedOrganizer(q querier, sharedID string) (eventID, calendarID string, ok bool, err error) {
	err = q.QueryRow(`SELECT organizer_event_id, organizer_calendar_id FROM calendar_shared_events WHERE shared_event_id=?`,
		sharedID).Scan(&eventID, &calendarID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return eventID, calendarID, err == nil, err
}

// organizerCopy tells whether e is the organizer's copy of its shared
// event: the row whose attendees list counts. An event that had no
// attendees becomes it when establish is set and e is not itself an
// invitation (an attendee who added an emailed invitation to their
// calendar keeps the answers of their own row the same way).
func organizerCopy(q querier, e *calEvent, establish bool) (bool, error) {
	id, _, ok, err := sharedOrganizer(q, e.SharedEventID)
	if err != nil || ok {
		return ok && id == e.ID, err
	}
	if !establish || e.IsProtonProtonInvite != 0 || e.AddressKeyPacket.Valid {
		return false, nil
	}
	_, err = q.Exec(`INSERT INTO calendar_shared_events(shared_event_id, organizer_event_id, organizer_calendar_id) VALUES(?,?,?)`,
		e.SharedEventID, e.ID, e.CalendarID)
	return err == nil, err
}

// readAttendeesPayload reads the attendee fields of a sync operation.
func readAttendeesPayload(raw json.RawMessage) (*attendeesPayload, error) {
	var p attendeesPayload
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, errBadInput
		}
	}
	return &p, nil
}

// calendarAttendeesSaved is the onEventSaved hook: on the organizer's
// copy, keep the attendees' answers and copy the event to the invitations.
func calendarAttendeesSaved(_ *ctx, q dbQuerier, ev calendarEventHook) error {
	p, err := readAttendeesPayload(ev.Raw)
	if err != nil {
		return err
	}
	e, err := loadCalEvent(context.TODO(), q, ev.CalendarID, ev.EventID)
	if err != nil {
		return err
	}
	establish := (p.Attendees != nil && len(*p.Attendees) > 0) || len(p.AddedProtonAttendees) > 0
	org, err := organizerCopy(q, e, establish)
	if err != nil || !org {
		return err
	}
	switch {
	case p.Attendees != nil:
		err = storeAttendees(q, e.SharedEventID, *p.Attendees, p.IsBreakingChange == 1)
	case len(storedCards(e.AttendeesCards)) == 0:
		// No attendees left.
		_, err = q.Exec(`DELETE FROM calendar_event_attendees WHERE shared_event_id=?`, e.SharedEventID)
	}
	if err != nil {
		return err
	}
	return updateInviteCopies(q, e)
}

// inviteCopies lists the invitation copies of the organizer's event e: the
// other rows of its shared event that are not an organizer's.
func inviteCopies(q querier, e *calEvent, extra string, args ...any) ([]*calEvent, error) {
	return queryCalEvents(q, `SELECT `+calEventCols+` FROM calendar_events WHERE shared_event_id=? AND id<>?
		AND (is_organizer=0 OR is_proton_proton_invite=1)`+extra+` ORDER BY id`, append([]any{e.SharedEventID, e.ID}, args...)...)
}

// updateInviteCopies copies the organizer's event to its invitations:
// times, recurrence, shared and attendee cards. Each copy keeps its own
// calendar part, notifications and colour; its exception dates are the
// organizer's and its own.
func updateInviteCopies(q dbQuerier, e *calEvent) error {
	copies, err := inviteCopies(q, e, "")
	if err != nil {
		return err
	}
	shared := storedCards(e.SharedCards)
	now := store.Now()
	for _, cp := range copies {
		meta, err := eventMeta(shared, storedCards(cp.CalendarCards))
		if err != nil {
			return err
		}
		err = withEventAlarms(q, cp.CalendarID, []string{cp.UID, meta.UID}, func() error {
			_, err := q.Exec(`UPDATE calendar_events SET uid=?, author=?, permissions=?, start_time=?, start_timezone=?, end_time=?,
			end_timezone=?, full_day=?, rrule=?, recurrence_id=?, exdates=?, series_end=?, shared_cards=?, attendees_cards=?,
			modify_time=? WHERE id=?`,
				meta.UID, e.Author, e.Permissions, meta.StartTime, meta.StartTimezone, meta.EndTime, meta.EndTimezone, meta.FullDay,
				meta.RRule, meta.RecurrenceID, meta.Exdates, meta.SeriesEnd, e.SharedCards, e.AttendeesCards, now, cp.ID)
			return err
		})
		if err != nil {
			return err
		}
		if err := addCalendarModelEvent(context.TODO(), q, cp.CalendarID, calModelEvent, cp.ID, calActionUpdate, ""); err != nil {
			return err
		}
	}
	return nil
}

// calendarAttendeesChanged is the onAttendeesAdded hook: invitations for
// the added attendees hosted here, cancellations for the removed ones.
func calendarAttendeesChanged(c *ctx, q dbQuerier, ev calendarEventHook) error {
	p, err := readAttendeesPayload(ev.Raw)
	if err != nil {
		return err
	}
	e, err := loadCalEvent(c.Context(), q, ev.CalendarID, ev.EventID)
	if err != nil {
		return err
	}
	org, err := organizerCopy(q, e, len(p.AddedProtonAttendees) > 0)
	if err != nil || !org {
		return err
	}
	for _, email := range p.RemovedAttendeeAddresses {
		if err := cancelInviteFor(q, e, email); err != nil {
			return err
		}
	}
	for _, a := range p.AddedProtonAttendees {
		if err := checkKeyPacket(&a.AddressKeyPacket); err != nil {
			return err
		}
		if err := c.s.inviteAttendee(c, q, e, a.Email, a.AddressKeyPacket); err != nil {
			return err
		}
	}
	return nil
}

// inviteAttendee puts a copy of the organizer's event e in the default
// calendar of the account behind email, when the organizer may reach it
// and it has no copy yet. An attendee with no calendar yet gets the
// invitation held until they set one up (calendar_held_invites.go).
func (s *Server) inviteAttendee(c *ctx, q dbQuerier, e *calEvent, email, keyPacket string) error {
	userID, addressID, found, err := s.addressFor(q, c.tenantID, email)
	if err != nil || !found {
		return err
	}
	if g, err := guestHost(q, userID); err != nil || g != "" {
		return err
	}
	if err := s.checkCalendarShare(c, q, userID, e.CalendarID); err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return nil // outside the organization: the email invitation is all they get
		}
		return err
	}
	placed, err := placeInviteCopy(q, e, userID, addressID, keyPacket)
	if err != nil || placed {
		return err
	}
	return s.holdInvite(c, q, e, userID, addressID, email, keyPacket)
}

// placeInviteCopy puts a copy of the organizer's event e in a calendar of
// the attendee userID, unless one of their calendars holds it already.
// placed is false when they have no calendar to put it in.
func placeInviteCopy(q dbQuerier, e *calEvent, userID, addressID, keyPacket string) (placed bool, err error) {
	same, args := "recurrence_id IS NULL", []any{e.SharedEventID, e.UID}
	if e.RecurrenceID.Valid {
		same, args = "recurrence_id=?", append(args, e.RecurrenceID.Int64)
	}
	args = append(args, userID)
	var n int
	// Only calendars of their own count: an attendee who is also a member
	// of the organizer's calendar (shared with them) sees the organizer's
	// event there, and still gets the invitation in their own calendar.
	if err := q.QueryRow(`SELECT COUNT(*) FROM calendar_events WHERE (shared_event_id=? OR (uid=? AND `+same+`))
		AND calendar_id IN (SELECT id FROM calendars WHERE owner_user_id=?)`,
		args...).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil // already in their calendars (an earlier invitation, or added from the email)
	}
	calID, err := inviteCalendar(q, userID, e.UID)
	if err != nil || calID == "" {
		return false, err
	}
	meta, err := eventMeta(storedCards(e.SharedCards), nil)
	if err != nil {
		return false, err
	}
	id, now := store.NewID(), store.Now()
	err = withEventAlarms(q, calID, []string{meta.UID}, func() error {
		_, err := q.Exec(`INSERT INTO calendar_events(id, calendar_id, shared_event_id, uid, author, permissions, is_organizer,
		is_proton_proton_invite, is_personal_single_edit, start_time, start_timezone, end_time, end_timezone, full_day, rrule,
		recurrence_id, exdates, series_end, address_key_packet, address_id, shared_cards, attendees_cards, create_time, modify_time)
		VALUES(?,?,?,?,?,?,0,1,0,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, calID, e.SharedEventID, meta.UID, e.Author, e.Permissions, meta.StartTime, meta.StartTimezone, meta.EndTime,
			meta.EndTimezone, meta.FullDay, meta.RRule, meta.RecurrenceID, meta.Exdates, meta.SeriesEnd, keyPacket, addressID,
			e.SharedCards, e.AttendeesCards, now, now)
		return err
	})
	if err != nil {
		return false, err
	}
	return true, addCalendarModelEvent(context.TODO(), q, calID, calModelEvent, id, calActionCreate, "")
}

// inviteCalendar picks the calendar an invitation goes to: the one holding
// the attendee's copy of the series (for a single edit), else their default
// calendar, else their first personal calendar. "" when they have none.
func inviteCalendar(q dbQuerier, userID, uid string) (string, error) {
	const owned = `SELECT c.id FROM calendars c WHERE c.owner_user_id=?1 AND c.type=0`
	var id string
	err := q.QueryRow(owned+` AND c.id IN (SELECT calendar_id FROM calendar_events WHERE uid=?2 AND recurrence_id IS NULL)
		ORDER BY c.created, c.id LIMIT 1`, userID, uid).Scan(&id)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	set, err := calendarUserSettingsJSON(context.TODO(), q, userID)
	if err != nil {
		return "", err
	}
	if def, _ := set["DefaultCalendarID"].(string); def != "" {
		err := q.QueryRow(owned+` AND c.id=?2`, userID, def).Scan(&id)
		if err == nil || !errors.Is(err, sql.ErrNoRows) {
			return id, err
		}
	}
	err = q.QueryRow(owned+` ORDER BY c.created, c.id LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// cancelInviteFor deletes the copies of the organizer's event e in the
// calendars of the account behind a removed attendee's email, and the
// invitation held for them.
func cancelInviteFor(q dbQuerier, e *calEvent, email string) error {
	var userID string
	err := q.QueryRow(`SELECT user_id FROM addresses WHERE email=? COLLATE NOCASE`, strings.TrimSpace(email)).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.Exec(`DELETE FROM calendar_held_invites WHERE shared_event_id=? AND invitee_user_id=?`, e.SharedEventID, userID); err != nil {
		return err
	}
	copies, err := inviteCopies(q, e, ` AND calendar_id IN (SELECT calendar_id FROM calendar_members WHERE user_id=?)`, userID)
	if err != nil {
		return err
	}
	return deleteInviteCopies(q, copies)
}

// deleteInviteCopies deletes invitation copies, and with a series the
// attendee's personal single edits of it.
func deleteInviteCopies(q dbQuerier, copies []*calEvent) error {
	for _, cp := range copies {
		edits := []*calEvent{}
		if !cp.RecurrenceID.Valid {
			var err error
			edits, err = queryCalEvents(q, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND uid=? AND id<>?
				AND is_personal_single_edit=1 AND is_organizer=0`, cp.CalendarID, cp.UID, cp.ID)
			if err != nil {
				return err
			}
		}
		t, err := trackEventAlarms(context.TODO(), q, cp.CalendarID, cp.UID)
		if err != nil {
			return err
		}
		for _, d := range append(edits, cp) {
			if _, err := q.Exec(`DELETE FROM calendar_events WHERE id=?`, d.ID); err != nil {
				return err
			}
			if err := deletePersonalParts(context.TODO(), q, d.ID); err != nil {
				return err
			}
			if err := addCalendarModelEvent(context.TODO(), q, d.CalendarID, calModelEvent, d.ID, calActionDelete, ""); err != nil {
				return err
			}
		}
		if err := t.flush(context.TODO(), q); err != nil {
			return err
		}
	}
	return nil
}

// cancelSharedEvent deletes every invitation of the organizer's event e,
// held or delivered, and its attendees: the organizer deleted it.
func cancelSharedEvent(q dbQuerier, e *calEvent) error {
	copies, err := inviteCopies(q, e, "")
	if err != nil {
		return err
	}
	if err := deleteInviteCopies(q, copies); err != nil {
		return err
	}
	for _, stmt := range []string{
		`DELETE FROM calendar_event_attendees WHERE shared_event_id=?`,
		`DELETE FROM calendar_shared_events WHERE shared_event_id=?`,
		`DELETE FROM calendar_held_invites WHERE shared_event_id=?`,
	} {
		if _, err := q.Exec(stmt, e.SharedEventID); err != nil {
			return err
		}
	}
	return nil
}

// calendarOrganizerDeleted is the onEventDeleted hook. Deleting the
// organizer's copy cancels the invitations, unless the organizer moved the
// event to another calendar (events/sync creates the new copy, linked to
// the same SharedEventID, before it deletes the old one): the new copy is
// then the organizer's.
func calendarOrganizerDeleted(c *ctx, q dbQuerier, ev calendarEventHook) error {
	orgID, _, ok, err := sharedOrganizer(q, ev.SharedEventID)
	if err != nil || !ok || orgID != ev.EventID {
		return err
	}
	e, err := loadCalEvent(c.Context(), q, ev.CalendarID, ev.EventID)
	if err != nil {
		return err
	}
	moved, err := queryCalEvents(q, `SELECT `+calEventCols+` FROM calendar_events WHERE shared_event_id=? AND id<>?
		AND is_organizer=? AND is_proton_proton_invite=0 AND address_key_packet IS NULL
		AND calendar_id IN (SELECT calendar_id FROM calendar_members WHERE user_id=? AND permissions & ? <> 0)
		ORDER BY create_time DESC, id LIMIT 1`, ev.SharedEventID, ev.EventID, e.IsOrganizer, c.userID, calPermWrite)
	if err != nil {
		return err
	}
	if len(moved) == 1 {
		_, err := q.Exec(`UPDATE calendar_shared_events SET organizer_event_id=?, organizer_calendar_id=? WHERE shared_event_id=?`,
			moved[0].ID, moved[0].CalendarID, ev.SharedEventID)
		return err
	}
	return cancelSharedEvent(q, e)
}

// cancelCalendarInvites is the calendar delete hook: the invitations of
// the events the calendar organized are cancelled.
func cancelCalendarInvites(_ context.Context, q dbQuerier, calendarID string) error {
	events, err := queryCalEvents(q, `SELECT `+calEventCols+` FROM calendar_events WHERE id IN
		(SELECT organizer_event_id FROM calendar_shared_events WHERE organizer_calendar_id=?)`, calendarID)
	if err != nil {
		return err
	}
	for _, e := range events {
		if err := cancelSharedEvent(q, e); err != nil {
			return err
		}
	}
	_, err = q.Exec(`DELETE FROM calendar_shared_events WHERE organizer_calendar_id=?`, calendarID)
	return err
}

// touchSharedEvent marks every copy of a shared event changed, so that the
// organizer and the attendees see a new answer.
func touchSharedEvent(q dbQuerier, sharedID string) error {
	rows, err := queryCalEvents(q, `SELECT `+calEventCols+` FROM calendar_events WHERE shared_event_id=? ORDER BY id`, sharedID)
	if err != nil {
		return err
	}
	now := store.Now()
	for _, e := range rows {
		if _, err := q.Exec(`UPDATE calendar_events SET modify_time=? WHERE id=?`, now, e.ID); err != nil {
			return err
		}
		if err := addCalendarModelEvent(context.TODO(), q, e.CalendarID, calModelEvent, e.ID, calActionUpdate, ""); err != nil {
			return err
		}
	}
	return nil
}

// ---- Routes ----

// attendeeToken is generateAttendeeToken: the hex SHA-1 of the event's UID
// followed by the attendee's canonical email.
func attendeeToken(uid, email string) string {
	sum := sha1.Sum([]byte(uid + canonicalEmail(email))) //nolint:gosec // Proton's token
	return hex.EncodeToString(sum[:])
}

// canonicalEmail is the form of an address the client hashes into tokens
// (GET core/v4/addresses/canonical): this server's addresses differ only
// by case.
func canonicalEmail(email string) string { return normEmail(email) }

// callerIsAttendee tells whether one of the caller's addresses has token.
func callerIsAttendee(q querier, userID, uid, token string) (bool, error) {
	rows, err := q.Query(`SELECT email FROM addresses WHERE user_id=?`, userID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return false, err
		}
		if attendeeToken(uid, email) == token {
			found = true
		}
	}
	return found, rows.Err()
}

// eventForWrite loads an event of a calendar the caller may write to.
func (c *ctx) eventForWrite(q dbQuerier) (*calMember, *calEvent, error) {
	m, err := c.calendarMember(q, c.r.PathValue("calendarID"), calPermWrite)
	if err != nil {
		return nil, nil, err
	}
	e, err := loadCalEvent(c.Context(), q, m.CalendarID, c.r.PathValue("eventID"))
	return m, e, err
}

// eventResult answers a write with the event as it now is ({Event}).
func eventResult(q dbQuerier, userID, calendarID, eventID string) (J, error) {
	e, err := loadCalEvent(context.TODO(), q, calendarID, eventID)
	if err != nil {
		return nil, err
	}
	if err := personalizeEvents(context.TODO(), q, userID, e); err != nil {
		return nil, err
	}
	out, err := calendarEventJSON(q, e)
	if err != nil {
		return nil, err
	}
	return J{"Event": out}, nil
}

// calendarEventAttendees answers getPaginatedAttendeesInfo: page Page of
// an event's attendees ({Attendees, MoreAttendees}).
func (s *Server) calendarEventAttendees(c *ctx) (J, error) {
	calID := c.r.PathValue("calendarID")
	if _, err := c.calendarMember(c.db(), calID, calPermRead); err != nil {
		return nil, err
	}
	page, err := queryInt(c, "Page", 0)
	if err != nil || page < 0 || page > calAttendeesMax {
		return nil, errBadInput
	}
	e, err := loadCalEvent(c.Context(), c.db(), calID, c.r.PathValue("eventID"))
	if err != nil {
		return nil, err
	}
	return attendeesPage(c.db(), e.SharedEventID, int(page))
}

// updateAttendeePartstat records an attendee's answer
// ({Status, UpdateTime, Comment}). Only the attendee (one of the caller's
// addresses gives the attendee's token) or a writer of the organizer's
// calendar may answer. An answer older than the stored one is ignored.
func (s *Server) updateAttendeePartstat(c *ctx) (J, error) {
	var req struct {
		Status     *int
		UpdateTime *int64
		Comment    json.RawMessage
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.Status == nil || *req.Status < 0 || *req.Status > attendeeStatusAccepted || req.UpdateTime == nil || *req.UpdateTime < 0 {
		return nil, errBadAttendee
	}
	comment, err := attendeeComment(req.Comment)
	if err != nil {
		return nil, err
	}
	var res J
	err = s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		m, e, err := c.eventForWrite(tx)
		if err != nil {
			return err
		}
		var a calAttendee
		err = tx.QueryRow(`SELECT id, token, status, update_time, comment FROM calendar_event_attendees WHERE id=? AND shared_event_id=?`,
			c.r.PathValue("attendeeID"), e.SharedEventID).Scan(&a.ID, &a.Token, &a.Status, &a.UpdateTime, &a.Comment)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if err := c.mayAnswer(tx, e, a.Token); err != nil {
			return err
		}
		if !a.UpdateTime.Valid || *req.UpdateTime >= a.UpdateTime.Int64 {
			if _, err := tx.Exec(`UPDATE calendar_event_attendees SET status=?, update_time=?, comment=? WHERE id=?`,
				*req.Status, *req.UpdateTime, comment, a.ID); err != nil {
				return err
			}
			if err := touchSharedEvent(tx, e.SharedEventID); err != nil {
				return err
			}
		}
		res, err = eventResult(tx, c.userID, m.CalendarID, e.ID)
		return err
	})
	return res, err
}

// mayAnswer allows the attendee with token, and writers of the organizer's
// calendar.
func (c *ctx) mayAnswer(q dbQuerier, e *calEvent, token string) error {
	ok, err := callerIsAttendee(q, c.userID, e.UID, token)
	if err != nil || ok {
		return err
	}
	if _, orgCal, found, err := sharedOrganizer(q, e.SharedEventID); err != nil {
		return err
	} else if found {
		if _, err := c.calendarMember(q, orgCal, calPermWrite); err == nil {
			return nil
		} else if !errors.Is(err, errCalendarNotFound) && !errors.Is(err, errCalendarPermission) {
			return err
		}
	}
	return errCalendarPermission
}

// upgradeP2PInvite re-encrypts an invitation to the calendar: the
// attendee's client sends the shared session key encrypted to the
// calendar's key (SharedKeyPacket), which replaces the key packet
// encrypted to their address.
func (s *Server) upgradeP2PInvite(c *ctx) (J, error) {
	var req struct {
		SharedKeyPacket   *string
		CalendarKeyPacket *string
	}
	if err := c.body(&req); err != nil {
		return nil, err
	}
	if req.SharedKeyPacket == nil {
		return nil, errf(http.StatusUnprocessableEntity, codeInvalidValue, "Missing shared key packet")
	}
	if err := checkKeyPacket(req.SharedKeyPacket); err != nil {
		return nil, err
	}
	if err := checkKeyPacket(req.CalendarKeyPacket); err != nil {
		return nil, err
	}
	var res J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		m, e, err := c.eventForWrite(tx)
		if err != nil {
			return err
		}
		if !e.AddressKeyPacket.Valid {
			return errNotAnInvite
		}
		calKey := e.CalendarKeyPacket
		if req.CalendarKeyPacket != nil {
			calKey = ptrNull(req.CalendarKeyPacket)
		}
		if _, err := tx.Exec(`UPDATE calendar_events SET shared_key_packet=?, calendar_key_packet=?, address_key_packet=NULL,
			address_id=NULL, modify_time=? WHERE id=?`, *req.SharedKeyPacket, calKey, store.Now(), e.ID); err != nil {
			return err
		}
		if err := addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, e.ID, calActionUpdate, ""); err != nil {
			return err
		}
		res, err = eventResult(tx, c.userID, m.CalendarID, e.ID)
		return err
	})
	return res, err
}

// attendeeDeleteSingleEdit removes an occurrence from an attendee's
// invitation: the single edit (eventID) is deleted, and the attendee's
// signed calendar part of the series, with the occurrence in its EXDATE,
// replaces the series' signed calendar part. Answers the series.
func (s *Server) attendeeDeleteSingleEdit(c *ctx) (J, error) {
	var req struct{ CalendarEventContent []syncCard }
	if err := c.body(&req); err != nil {
		return nil, err
	}
	for _, cd := range req.CalendarEventContent {
		if cd.Type != calCardSigned && cd.Type != calCardClear {
			return nil, errBadCard
		}
	}
	var res J
	err := s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		m, e, err := c.eventForWrite(tx)
		if err != nil {
			return err
		}
		if e.IsOrganizer != 0 || !e.RecurrenceID.Valid {
			return errNotAnInvite
		}
		series, err := queryCalEvents(tx, `SELECT `+calEventCols+` FROM calendar_events WHERE calendar_id=? AND uid=?
			AND recurrence_id IS NULL LIMIT 1`, m.CalendarID, e.UID)
		if err != nil {
			return err
		}
		if len(series) == 0 {
			return errNotFound
		}
		parent := series[0]
		alarms, err := trackEventAlarms(c.Context(), tx, m.CalendarID, e.UID)
		if err != nil {
			return err
		}
		cards := req.CalendarEventContent
		for _, cd := range storedCards(parent.CalendarCards) {
			if cd.Type == calCardEncrypted || cd.Type == calCardEncSigned {
				cards = append(cards, cd) // the attendee's encrypted notes stay
			}
		}
		calJSON, err := checkCards(cards, m.Email)
		if err != nil {
			return err
		}
		meta, err := eventMeta(storedCards(parent.SharedCards), cards)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE calendar_events SET calendar_cards=?, exdates=?, modify_time=? WHERE id=?`,
			calJSON, meta.Exdates, store.Now(), parent.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM calendar_events WHERE id=?`, e.ID); err != nil {
			return err
		}
		if err := deletePersonalParts(c.Context(), tx, e.ID); err != nil {
			return err
		}
		if err := addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, e.ID, calActionDelete, ""); err != nil {
			return err
		}
		if err := addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, parent.ID, calActionUpdate, ""); err != nil {
			return err
		}
		if err := alarms.flush(c.Context(), tx); err != nil {
			return err
		}
		res, err = eventResult(tx, c.userID, m.CalendarID, parent.ID)
		return err
	})
	return res, err
}

// updatePersonalEventPart changes the caller's personal part of an event:
// their notifications (null for the calendar's defaults) and colour.
func (s *Server) updatePersonalEventPart(c *ctx) (J, error) {
	var req map[string]json.RawMessage
	if err := c.body(&req); err != nil {
		return nil, err
	}
	setN, notif, err := checkEventNotifications(req["Notifications"])
	if err != nil {
		return nil, err
	}
	setC, color, err := checkColor(req["Color"])
	if err != nil {
		return nil, err
	}
	var res J
	err = s.st.TxContext(store.WithLocks(c.Context(), requestLocks(c)...), func(tx *sql.Tx) error {
		m, e, err := c.eventForWrite(tx)
		if err != nil {
			return err
		}
		// The caller's own part: the other members' stay as they were,
		// and only the caller's apps hear of it.
		alarms, err := trackMemberEventAlarms(c.Context(), tx, m.CalendarID, m.ID, e.UID)
		if err != nil {
			return err
		}
		if err := savePersonalPart(c.Context(), tx, m, e, setN, notif, setC, color); err != nil {
			return err
		}
		if err := alarms.flush(c.Context(), tx); err != nil {
			return err
		}
		if err := addCalendarModelEvent(c.Context(), tx, m.CalendarID, calModelEvent, e.ID, calActionUpdate, m.ID); err != nil {
			return err
		}
		res, err = eventResult(tx, c.userID, m.CalendarID, e.ID)
		return err
	})
	return res, err
}

// calendarEventsByUID answers getEventByUID: the events with a UID (and
// RecurrenceID) in every calendar the caller may read, optionally of one
// CALENDAR_TYPE, paged ({Events, More}).
func (s *Server) calendarEventsByUID(c *ctx) (J, error) {
	q := c.r.URL.Query()
	uid := q.Get("UID")
	if uid == "" {
		return nil, errBadInput
	}
	page, size, err := pageParams(c)
	if err != nil {
		return nil, err
	}
	args := []any{uid, c.userID, calPermRead}
	typeFilter := ""
	if q.Get("CalendarType") != "" {
		typ, err := queryInt(c, "CalendarType", 0)
		if err != nil {
			return nil, err
		}
		typeFilter, args = " AND cal.type=?", append(args, typ)
	}
	where := ""
	if q.Get("RecurrenceID") != "" {
		rid, err := queryInt(c, "RecurrenceID", 0)
		if err != nil {
			return nil, err
		}
		where, args = " AND recurrence_id=?", append(args, rid)
	}
	query := `SELECT ` + calEventCols + ` FROM calendar_events WHERE uid=? AND calendar_id IN
		(SELECT cm.calendar_id FROM calendar_members cm JOIN calendars cal ON cal.id=cm.calendar_id
		WHERE cm.user_id=? AND cm.permissions & ? <> 0` + typeFilter + `)` + where
	events, err := queryCalEvents(c.db(), query+` ORDER BY calendar_id, COALESCE(recurrence_id, 0), id LIMIT ? OFFSET ?`,
		append(args, size+1, page*size)...)
	if err != nil {
		return nil, err
	}
	more := 0
	if int64(len(events)) > size {
		events, more = events[:size], 1
	}
	out, err := calendarEventsJSON(c.db(), c.userID, events, false)
	if err != nil {
		return nil, err
	}
	return J{"Events": out, "More": more}, nil
}

// canonicalAddresses answers getCanonicalAddresses: the canonical form of
// each address in Emails[], from which the client derives attendee tokens.
func (s *Server) canonicalAddresses(c *ctx) (J, error) {
	q := c.r.URL.Query()
	emails := append(q["Emails[]"], q["Emails"]...)
	if len(emails) == 0 || len(emails) > canonicalEmailsMax {
		return nil, errBadInput
	}
	out := make([]J, 0, len(emails))
	for _, e := range emails {
		out = append(out, J{"Email": e, "Response": J{"Code": codeOK, "CanonicalEmail": canonicalEmail(e)}})
	}
	return J{"Code": codeOKMany, "Responses": out}, nil
}
