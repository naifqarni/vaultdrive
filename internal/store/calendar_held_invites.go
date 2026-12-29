package store

import (
	"context"
	"database/sql"
	"errors"
)

// Held invitations: an invitation to an attendee hosted here who has no
// calendar yet waits in calendar_held_invites until they set one up.

// HeldInviteExists reports whether an invitation to a shared event is held
// for a user.
func HeldInviteExists(ctx context.Context, q Querier, sharedID, userID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_held_invites WHERE shared_event_id=? AND invitee_user_id=?`,
		sharedID, userID).Scan(&n)
	return n > 0, err
}

// RefreshHeldInvite updates the invitation held for a user to a shared
// event: address, key packet, sender and expiry.
func RefreshHeldInvite(ctx context.Context, q Querier, sharedID, userID, addressID, keyPacket, senderID string, expires int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_held_invites SET invitee_address_id=?, address_key_packet=?, sender_user_id=?, expires=?
		WHERE shared_event_id=? AND invitee_user_id=?`, addressID, keyPacket, senderID, expires, sharedID, userID)
	return err
}

// HeldInviteCounts counts the invitations held that expire after now: for
// the invitee, by the sender, and by the sender for the invitee.
func HeldInviteCounts(ctx context.Context, q Querier, inviteeID, senderID string, now int64) (forInvitee, bySender, pair int, err error) {
	err = q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM calendar_held_invites WHERE invitee_user_id=?1 AND expires>?3),
		(SELECT COUNT(*) FROM calendar_held_invites WHERE sender_user_id=?2 AND expires>?3),
		(SELECT COUNT(*) FROM calendar_held_invites WHERE invitee_user_id=?1 AND sender_user_id=?2 AND expires>?3)`,
		inviteeID, senderID, now).Scan(&forInvitee, &bySender, &pair)
	return forInvitee, bySender, pair, err
}

// HeldInvite is an invitation held for an attendee, with the organizer's
// copy of its shared event ("" when the event has no organizer record any
// more).
type HeldInvite struct {
	ID, SharedEventID, InviteeUserID, AddressID, SenderID, KeyPacket string
	Created, Expires                                                 int64
	OrganizerEventID, OrganizerCalendarID                            string
}

// AddHeldInvite holds an invitation.
func AddHeldInvite(ctx context.Context, q Querier, h *HeldInvite) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_held_invites(id,shared_event_id,invitee_user_id,invitee_address_id,sender_user_id,
		address_key_packet,created,expires) VALUES(?,?,?,?,?,?,?,?)`,
		h.ID, h.SharedEventID, h.InviteeUserID, h.AddressID, h.SenderID, h.KeyPacket, h.Created, h.Expires)
	return err
}

// UserHeldInvites lists the invitations held for a user, oldest first.
func UserHeldInvites(ctx context.Context, q Querier, userID string) ([]*HeldInvite, error) {
	rows, err := q.QueryContext(ctx, `SELECT h.id, h.shared_event_id, h.invitee_address_id, h.sender_user_id, h.address_key_packet, h.created, h.expires,
		COALESCE(se.organizer_event_id,''), COALESCE(se.organizer_calendar_id,'')
		FROM calendar_held_invites h LEFT JOIN calendar_shared_events se ON se.shared_event_id=h.shared_event_id
		WHERE h.invitee_user_id=? ORDER BY h.created, h.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*HeldInvite{}
	for rows.Next() {
		h := HeldInvite{InviteeUserID: userID}
		if err := rows.Scan(&h.ID, &h.SharedEventID, &h.AddressID, &h.SenderID, &h.KeyPacket, &h.Created, &h.Expires,
			&h.OrganizerEventID, &h.OrganizerCalendarID); err != nil {
			return nil, err
		}
		out = append(out, &h)
	}
	return out, rows.Err()
}

// DeleteUserHeldInvites deletes the invitations held for a user.
func DeleteUserHeldInvites(ctx context.Context, q Querier, userID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_held_invites WHERE invitee_user_id=?`, userID)
	return err
}

// PruneHeldInvites deletes the invitations that expired at now.
func PruneHeldInvites(ctx context.Context, q Querier, now int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_held_invites WHERE expires<=?`, now)
	return err
}

// AddressEmail returns an address's email, or ErrNotFound.
func AddressEmail(ctx context.Context, q Querier, addressID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM addresses WHERE id=?`, addressID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return email, err
}

// CalendarMemberEmail returns the address of a member a user has in a
// calendar, or ErrNotFound.
func CalendarMemberEmail(ctx context.Context, q Querier, calendarID, userID string) (string, error) {
	var email string
	err := q.QueryRowContext(ctx, `SELECT email FROM calendar_members WHERE calendar_id=? AND user_id=?`, calendarID, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return email, err
}

// HasAttendeeToken reports whether a shared event has an attendee with a
// token.
func HasAttendeeToken(ctx context.Context, q Querier, sharedID, token string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_event_attendees WHERE shared_event_id=? AND token=?`, sharedID, token).Scan(&n)
	return n > 0, err
}

// CalendarOwnerTenant returns the organization of a calendar's owner (a
// member with any ownerPerm bit), "" when it has none.
func CalendarOwnerTenant(ctx context.Context, q Querier, calendarID string, ownerPerm int) (string, error) {
	var tenant string
	err := q.QueryRowContext(ctx, `SELECT u.tenant_id FROM calendar_members m JOIN users u ON u.id=m.user_id
		WHERE m.calendar_id=? AND m.permissions & ? <> 0`, calendarID, ownerPerm).Scan(&tenant)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return tenant, err
}
