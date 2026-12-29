package store

import (
	"context"
	"database/sql"
	"errors"
)

// Calendar sharing: invitations to a calendar, and the members they make.
// An invitation carries the calendar's passphrase encrypted to the
// invitee; accepting it makes a member with that copy.

// CalendarInvitation is one row of calendar_invitations, with the
// calendar's name and colour as the inviter sees it.
type CalendarInvitation struct {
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

func scanCalendarInvitation(row interface{ Scan(...any) error }) (*CalendarInvitation, error) {
	var v CalendarInvitation
	err := row.Scan(&v.ID, &v.CalendarID, &v.InviterMemberID, &v.InviterAddressID, &v.InviterEmail,
		&v.InviteeEmail, &v.InviteeUserID, &v.InviteeAddressID, &v.Permissions, &v.PassphraseID, &v.Passphrase, &v.Signature,
		&v.Status, &v.CreateTime, &v.ExpirationTime, &v.CalendarName, &v.CalendarColor)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// calendarInvitations lists the invitations matching where (constant SQL
// with ? arguments), oldest first.
func calendarInvitations(ctx context.Context, q Querier, where string, args ...any) ([]*CalendarInvitation, error) {
	rows, err := q.QueryContext(ctx, calInvitationSelect+` WHERE `+where+` ORDER BY i.create_time, i.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CalendarInvitation{}
	for rows.Next() {
		v, err := scanCalendarInvitation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// PassphraseInvitations lists the invitations carrying a passphrase.
func PassphraseInvitations(ctx context.Context, q Querier, passphraseID string) ([]*CalendarInvitation, error) {
	return calendarInvitations(ctx, q, `i.passphrase_id=?`, passphraseID)
}

// UserInvitations lists the invitations to a user with a status.
func UserInvitations(ctx context.Context, q Querier, userID string, status int) ([]*CalendarInvitation, error) {
	return calendarInvitations(ctx, q, `i.invitee_user_id=? AND i.status=?`, userID, status)
}

// CalendarInvitations lists a calendar's invitations.
func CalendarInvitations(ctx context.Context, q Querier, calendarID string) ([]*CalendarInvitation, error) {
	return calendarInvitations(ctx, q, `i.calendar_id=?`, calendarID)
}

// AddressInvitations lists the invitations to a calendar of one of a
// user's addresses with a status.
func AddressInvitations(ctx context.Context, q Querier, calendarID, addressID, userID string, status int) ([]*CalendarInvitation, error) {
	return calendarInvitations(ctx, q, `i.calendar_id=? AND i.invitee_address_id=? AND i.invitee_user_id=? AND i.status=?`,
		calendarID, addressID, userID, status)
}

// GetCalendarInvitation returns an invitation of a calendar, or
// ErrNotFound.
func GetCalendarInvitation(ctx context.Context, q Querier, calendarID, id string) (*CalendarInvitation, error) {
	v, err := scanCalendarInvitation(q.QueryRowContext(ctx, calInvitationSelect+` WHERE i.id=? AND i.calendar_id=?`, id, calendarID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// AddCalendarInvitation stores a new invitation.
func AddCalendarInvitation(ctx context.Context, q Querier, v *CalendarInvitation) error {
	_, err := q.ExecContext(ctxWrite(ctx), `INSERT INTO calendar_invitations(id,calendar_id,inviter_member_id,inviter_address_id,inviter_email,invitee_email,
		invitee_user_id,invitee_address_id,permissions,passphrase_id,passphrase,signature,status,create_time,expiration_time)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, v.ID, v.CalendarID, v.InviterMemberID, v.InviterAddressID, v.InviterEmail, v.InviteeEmail,
		v.InviteeUserID, v.InviteeAddressID, v.Permissions, v.PassphraseID, v.Passphrase, v.Signature, v.Status, v.CreateTime, v.ExpirationTime)
	return err
}

// SetInvitationPermissions changes an invitation's permissions.
func SetInvitationPermissions(ctx context.Context, q Querier, id string, perms int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_invitations SET permissions=? WHERE id=?`, perms, id)
	return err
}

// SetInvitationStatus changes an invitation's status.
func SetInvitationStatus(ctx context.Context, q Querier, id string, status int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_invitations SET status=? WHERE id=?`, status, id)
	return err
}

// DeleteCalendarInvitation deletes an invitation of a calendar, or
// returns ErrNotFound.
func DeleteCalendarInvitation(ctx context.Context, q Querier, calendarID, id string) error {
	return affected(q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_invitations WHERE id=? AND calendar_id=?`, id, calendarID))
}

// DeleteAddressInvitations deletes the invitations of an address to a
// calendar.
func DeleteAddressInvitations(ctx context.Context, q Querier, calendarID, addressID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_invitations WHERE calendar_id=? AND invitee_address_id=?`, calendarID, addressID)
	return err
}

// DeleteCalendarInvitations deletes every invitation of a calendar.
func DeleteCalendarInvitations(ctx context.Context, q Querier, calendarID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_invitations WHERE calendar_id=?`, calendarID)
	return err
}

// CurrentMemberPassphrase returns the passphrase that locks a calendar's
// newest key with the flag, as memberID's armored copy, or ErrNotFound.
func CurrentMemberPassphrase(ctx context.Context, q Querier, calendarID, memberID string, flag int) (id, armored string, err error) {
	err = q.QueryRowContext(ctx, `SELECT k.passphrase_id, mp.passphrase FROM calendar_keys k
		JOIN calendar_member_passphrases mp ON mp.passphrase_id=k.passphrase_id
		WHERE k.calendar_id=? AND k.flags & ? <> 0 AND mp.member_id=? ORDER BY k.created DESC LIMIT 1`, calendarID, flag, memberID).Scan(&id, &armored)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return id, armored, err
}

// CalendarPassphraseExists reports whether a calendar passphrase exists.
func CalendarPassphraseExists(ctx context.Context, q Querier, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_passphrases WHERE id=?`, id).Scan(&n)
	return n > 0, err
}

// CalendarSeatsTaken counts a calendar's members without the owner perm
// and its pending invitations that expire after now.
func CalendarSeatsTaken(ctx context.Context, q Querier, calendarID string, ownerPerm, pending int, now int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM calendar_members WHERE calendar_id=?1 AND permissions & ?2 = 0) +
		(SELECT COUNT(*) FROM calendar_invitations WHERE calendar_id=?1 AND status=?3 AND expiration_time>?4)`,
		calendarID, ownerPerm, pending, now).Scan(&n)
	return n, err
}

// UserCalendarAccess counts a user's members of a calendar without the
// lost flag and their pending invitations to it that expire after now.
func UserCalendarAccess(ctx context.Context, q Querier, calendarID, userID string, lostFlag, pending int, now int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM calendar_members WHERE calendar_id=?1 AND user_id=?2 AND flags & ?3 = 0) +
		(SELECT COUNT(*) FROM calendar_invitations WHERE calendar_id=?1 AND invitee_user_id=?2 AND status=?4 AND expiration_time>?5)`,
		calendarID, userID, lostFlag, pending, now).Scan(&n)
	return n, err
}

// SetCalendarMemberPermissions changes a member's permissions.
func SetCalendarMemberPermissions(ctx context.Context, q Querier, id string, perms int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE calendar_members SET permissions=? WHERE id=?`, perms, id)
	return err
}

// CalendarMemberAtAddress returns the member of a calendar for an
// address, or ErrNotFound.
func CalendarMemberAtAddress(ctx context.Context, q Querier, calendarID, addressID string) (*CalendarMember, error) {
	m, err := scanCalendarMember(q.QueryRowContext(ctx, `SELECT `+calMemberCols+` FROM calendar_members WHERE calendar_id=? AND address_id=?`, calendarID, addressID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return m, err
}

// CalendarOwnerLook returns the name, description and colour the owner
// (the first member with ownerPerm, else the first member) gave a
// calendar, or ErrNotFound.
func CalendarOwnerLook(ctx context.Context, q Querier, calendarID string, ownerPerm int) (name, description, color string, err error) {
	err = q.QueryRowContext(ctx, `SELECT name, description, color FROM calendar_members WHERE calendar_id=?
		ORDER BY permissions & ? DESC, created LIMIT 1`, calendarID, ownerPerm).Scan(&name, &description, &color)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, description, color, err
}

// DeleteSharedCalendarMember deletes a member with its copies of the
// passphrase, its settings and its address's invitation with
// acceptedStatus.
func DeleteSharedCalendarMember(ctx context.Context, q Querier, m *CalendarMember, acceptedStatus int) error {
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM calendar_member_passphrases WHERE member_id=?`, []any{m.ID}},
		{`DELETE FROM calendar_settings WHERE member_id=?`, []any{m.ID}},
		{`DELETE FROM calendar_invitations WHERE calendar_id=? AND invitee_address_id=? AND status=?`, []any{m.CalendarID, m.AddressID, acceptedStatus}},
		{`DELETE FROM calendar_members WHERE id=?`, []any{m.ID}},
	} {
		if _, err := q.ExecContext(ctxWrite(ctx), stmt.sql, stmt.args...); err != nil {
			return err
		}
	}
	return nil
}

// Calendars shared across organizations: the calendars whose owner (a
// member with ownerPerm) is an account of tenant owner, and the accounts
// of tenant other that are not guests.
const (
	ofOwnerTenant = `calendar_id IN (SELECT om.calendar_id FROM calendar_members om JOIN users ou ON ou.id=om.user_id
		WHERE om.permissions & ?1 <> 0 AND ou.tenant_id=?2)`
	ofOtherTenant = `IN (SELECT id FROM users WHERE tenant_id=?3 AND guest_of='')`
)

// CalendarMembersAcross lists the members (without ownerPerm) that
// accounts of tenant other have of calendars owned in tenant owner.
func CalendarMembersAcross(ctx context.Context, q Querier, owner, other string, ownerPerm int) ([]*CalendarMember, error) {
	return calendarMemberList(ctx, q, `SELECT `+calMemberCols+` FROM calendar_members WHERE permissions & ?1 = 0 AND `+ofOwnerTenant+`
		AND user_id `+ofOtherTenant+` ORDER BY created, id`, ownerPerm, owner, other)
}

// DeleteInvitationsAcross deletes the invitations with a status to
// accounts of tenant other to calendars owned in tenant owner, and returns
// how many.
func DeleteInvitationsAcross(ctx context.Context, q Querier, owner, other string, ownerPerm, status int) (int, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM calendar_invitations WHERE status=?4 AND `+ofOwnerTenant+` AND invitee_user_id `+ofOtherTenant,
		ownerPerm, owner, other, status)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
