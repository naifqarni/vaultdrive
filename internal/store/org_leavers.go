package store

import (
	"context"
	"database/sql"
	"errors"
)

// What changes when someone leaves an organization, or the organization
// closes an account it made: calendars shared by colleagues, the shared
// drives the person held, their memberships of what stays behind, and the
// public links they handed out. The server decides when each runs
// (org_volumes.go); the queries here are only ever about one person.

// colleagueCalendars is the condition on a calendar a colleague of user ?3
// in organization ?2 holds with permission ?1 (the super owner).
const colleagueCalendars = `calendar_id IN (SELECT om.calendar_id FROM calendar_members om JOIN users ou ON ou.id=om.user_id
	WHERE om.permissions & ?1 <> 0 AND ou.tenant_id=?2 AND ou.id<>?3)`

// ColleagueCalendarMemberships lists a user's memberships of calendars that
// colleagues in an organization own (superOwner is the owner's permission).
func ColleagueCalendarMemberships(ctx context.Context, q Querier, orgID, userID string, superOwner int) ([]*CalendarMember, error) {
	return calendarMemberList(ctx, q, `SELECT `+calMemberCols+` FROM calendar_members WHERE user_id=?3 AND permissions & ?1 = 0 AND `+colleagueCalendars+`
		ORDER BY created, id`, superOwner, orgID, userID)
}

// WithdrawColleagueCalendarInvites withdraws a user's pending invitations
// to colleagues' calendars, and the event invitations from colleagues held
// for them.
func WithdrawColleagueCalendarInvites(ctx context.Context, q Querier, orgID, userID string, superOwner, pending int) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `DELETE FROM calendar_invitations WHERE invitee_user_id=?3 AND status=?4 AND `+colleagueCalendars,
		superOwner, orgID, userID, pending); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `DELETE FROM calendar_held_invites WHERE invitee_user_id=?3 AND shared_event_id IN
		(SELECT shared_event_id FROM calendar_shared_events WHERE organizer_`+colleagueCalendars+`)`, superOwner, orgID, userID)
	return err
}

// UserCalendarMemberships lists all of a user's calendar memberships.
func UserCalendarMemberships(ctx context.Context, q Querier, userID string) ([]*CalendarMember, error) {
	return calendarMemberList(ctx, q, `SELECT `+calMemberCols+` FROM calendar_members WHERE user_id=? ORDER BY created, id`, userID)
}

// DeleteUserCalendarInvites deletes every calendar and held event
// invitation to a user.
func DeleteUserCalendarInvites(ctx context.Context, q Querier, userID string) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `DELETE FROM calendar_invitations WHERE invitee_user_id=?`, userID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `DELETE FROM calendar_held_invites WHERE invitee_user_id=?`, userID)
	return err
}

// HeldVolume is a shared drive and its main share.
type HeldVolume struct{ ID, ShareID string }

// HeldOrgVolumes lists the active shared drives of an organization a user
// holds.
func HeldOrgVolumes(ctx context.Context, q Querier, orgID, userID string) ([]HeldVolume, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, share_id FROM volumes WHERE org_id=? AND user_id=? AND state=1 ORDER BY created, id`, orgID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HeldVolume{}
	for rows.Next() {
		var v HeldVolume
		if err := rows.Scan(&v.ID, &v.ShareID); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Heir is the member of a share who takes a shared drive over.
type Heir struct {
	MemberID, UserID, AddressID, KeyPacket, KeyID string
}

// VolumeHeir is the longest-standing member of a share, other than userID,
// who has role in the organization; with their address's newest primary
// key. ErrNotFound when there is none.
func VolumeHeir(ctx context.Context, q Querier, orgID string, role int, shareID, userID string) (*Heir, error) {
	h := &Heir{}
	err := q.QueryRowContext(ctx, `SELECT m.id, m.user_id, m.address_id, m.key_packet, k.id FROM members m
		JOIN org_members o ON o.user_id=m.user_id AND o.org_id=? AND o.role=?
		JOIN address_keys k ON k.address_id=m.address_id AND k.is_primary=1
		WHERE m.share_id=? AND m.user_id<>? ORDER BY m.created, m.id, k.key_version DESC LIMIT 1`, orgID, role, shareID, userID).
		Scan(&h.MemberID, &h.UserID, &h.AddressID, &h.KeyPacket, &h.KeyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return h, err
}

// SharePassphrase is a share's passphrase.
func SharePassphrase(ctx context.Context, q Querier, shareID string) (string, error) {
	var pass string
	err := q.QueryRowContext(ctx, `SELECT passphrase FROM shares WHERE id=?`, shareID).Scan(&pass)
	return pass, err
}

// HandOverVolume makes an heir a shared drive's holder: the main share is
// theirs, with passphrase, and their memberships of the drive's shares go
// (a holder has no row in members).
func HandOverVolume(ctx context.Context, q Querier, v HeldVolume, h *Heir, passphrase string, now int64) error {
	w := ctxWrite(ctx)
	if _, err := q.ExecContext(w, `UPDATE shares SET address_id=?, address_key_id=?, passphrase=? WHERE id=?`,
		h.AddressID, h.KeyID, passphrase, v.ShareID); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `DELETE FROM members WHERE id=?`, h.MemberID); err != nil {
		return err
	}
	if _, err := q.ExecContext(w, `DELETE FROM members WHERE share_id IN (SELECT id FROM shares WHERE volume_id=?) AND user_id=?`, v.ID, h.UserID); err != nil {
		return err
	}
	_, err := q.ExecContext(w, `UPDATE volumes SET user_id=?, modified=? WHERE id=?`, h.UserID, now, v.ID)
	return err
}

// staysWithOrg is the condition on a volume v whose shares stay with the
// organization ?1 when the user ?2 leaves it: its shared drives, and the
// volumes of its other members. The leaver's own volumes move out with
// them (the tenant triggers), so they are left alone.
const staysWithOrg = `(v.org_id=?1 OR (v.tenant_id=?1 AND v.user_id<>?2))`

// ofOrgShares is the condition on a row's share_id that the share stays
// with organization ?1 when user ?2 leaves.
const ofOrgShares = `share_id IN (SELECT s.id FROM shares s JOIN volumes v ON v.id=s.volume_id WHERE ` + staysWithOrg + `)`

// Membership is a user's membership of a share.
type Membership struct{ ID, ShareID, Email string }

// LeaverMemberships lists a leaving user's memberships of shares that stay
// with the organization.
func LeaverMemberships(ctx context.Context, q Querier, orgID, userID string) ([]Membership, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, share_id, email FROM members WHERE user_id=?2 AND `+ofOrgShares+` ORDER BY created, id`, orgID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Membership{}
	for rows.Next() {
		var m Membership
		if err := rows.Scan(&m.ID, &m.ShareID, &m.Email); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteMember deletes a membership.
func DeleteMember(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM members WHERE id=?`, id)
	return err
}

// DeleteLeaverInvitations deletes a leaving user's unanswered invitations to
// shares that stay with the organization, and counts them.
func DeleteLeaverInvitations(ctx context.Context, q Querier, orgID, userID string) (int64, error) {
	res, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM invitations WHERE invitee_user_id=?2 AND `+ofOrgShares, orgID, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PublicLinkRef is a Drive public link, its share, and the item it opens.
type PublicLinkRef struct{ ID, ShareID, VolumeID, LinkID string }

func publicLinkRefs(ctx context.Context, q Querier, query string, args ...any) ([]PublicLinkRef, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicLinkRef{}
	for rows.Next() {
		var r PublicLinkRef
		if err := rows.Scan(&r.ID, &r.ShareID, &r.VolumeID, &r.LinkID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LeaverPublicLinks lists the public links a leaving user made, by any of
// their addresses regardless of case, on shares that stay with the
// organization.
func LeaverPublicLinks(ctx context.Context, q Querier, orgID, userID string) ([]PublicLinkRef, error) {
	return publicLinkRefs(ctx, q, `SELECT u.id, u.share_id, s.volume_id, s.link_id FROM share_urls u
		JOIN shares s ON s.id=u.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE `+staysWithOrg+` AND LOWER(u.creator_email) IN (SELECT LOWER(email) FROM addresses WHERE user_id=?2)
		ORDER BY u.created, u.id`, orgID, userID)
}

// OwnVolumePublicLinks lists the public links on a user's own volumes,
// whoever made them.
func OwnVolumePublicLinks(ctx context.Context, q Querier, userID string) ([]PublicLinkRef, error) {
	return publicLinkRefs(ctx, q, `SELECT u.id, u.share_id, s.volume_id, s.link_id FROM share_urls u
		JOIN shares s ON s.id=u.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE v.user_id=?1 ORDER BY u.created, u.id`, userID)
}

// CalendarURLRef is a calendar's public link.
type CalendarURLRef struct{ ID, CalendarID string }

// OwnedCalendarURLs lists the public links of the calendars a user owns.
func OwnedCalendarURLs(ctx context.Context, q Querier, userID string) ([]CalendarURLRef, error) {
	rows, err := q.QueryContext(ctx, `SELECT cu.id, cu.calendar_id FROM calendar_urls cu JOIN calendars c ON c.id=cu.calendar_id
		WHERE c.owner_user_id=? ORDER BY cu.create_time, cu.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarURLRef{}
	for rows.Next() {
		var r CalendarURLRef
		if err := rows.Scan(&r.ID, &r.CalendarID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
