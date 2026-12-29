package store

import (
	"context"
	"database/sql"
	"errors"
)

// OrgEventFilter picks an organization's audit events: one of Actions, in
// a time range, and optionally by the actor's address (Email), a detail
// matching Search (a LIKE pattern, lower case, escaped with \), or a
// client IP. MembersOnly keeps only actors that are members of the
// organization with one of MemberEmails (none when it is empty).
type OrgEventFilter struct {
	OrgID        string
	Actions      []string
	Start, End   *int64
	Email        string
	Search       string
	MembersOnly  bool
	MemberEmails []string
	IP           string
	Asc          bool
	Limit        int
	Offset       int
}

// OrgEvent is one audit event as the Activity monitor shows it: its actor
// named as they were when they acted, and no IP for an actor from outside.
type OrgEvent struct {
	At                                 int64
	Action, Target, IP, Email, Display string
}

// orgEventFrom names each event's actor as they were when they acted
// (actor_email, actor_name). Events from before that record carry no name;
// they are named from the account only while it is still in the
// organization, never from what a person who left is called now.
const orgEventFrom = ` FROM audit_events e LEFT JOIN users u ON u.id=e.actor_user AND u.tenant_id=e.tenant_id
	LEFT JOIN addresses a ON a.user_id=u.id AND a.ord=(SELECT MIN(ord) FROM addresses WHERE user_id=u.id)`

// where is the filter's WHERE clause and its arguments. Lists go as one
// array parameter, so the statement's text does not depend on their length.
func (f OrgEventFilter) where() (string, []any) {
	w := ` WHERE e.tenant_id=? AND e.action = ANY(?)`
	args := []any{f.OrgID, f.Actions}
	if f.Start != nil {
		w, args = w+` AND e.time>=?`, append(args, *f.Start)
	}
	if f.End != nil {
		w, args = w+` AND e.time<=?`, append(args, *f.End)
	}
	if f.Email != "" {
		w, args = w+` AND LOWER(a.email)=?`, append(args, f.Email)
	}
	if f.Search != "" {
		// The detail as stored, or as shown: the address of the member an
		// event is about.
		w, args = w+` AND (LOWER(e.target) COLLATE "C" ILIKE ? ESCAPE '\' OR ((e.action COLLATE "C" ILIKE 'member.%' OR e.action COLLATE "C" ILIKE 'sso.%') AND e.target IN (
			SELECT k.prefix||m.id FROM org_members m JOIN (SELECT 'id=' AS prefix UNION ALL SELECT 'member=') k ON 1=1
			WHERE m.org_id=? AND LOWER(COALESCE((SELECT email FROM addresses WHERE user_id=m.user_id ORDER BY ord LIMIT 1), m.invite_email, '')) COLLATE "C" ILIKE ? ESCAPE '\')))`,
			append(args, f.Search, f.OrgID, f.Search)
	}
	if f.MembersOnly {
		emails := f.MemberEmails
		if emails == nil {
			emails = []string{} // ANY of an empty array: no actor at all
		}
		// Only members of this organization, whatever addresses are asked for.
		w, args = w+` AND e.actor_user IN (SELECT m.user_id FROM org_members m JOIN addresses ma ON ma.user_id=m.user_id
		WHERE m.org_id=? AND LOWER(ma.email) = ANY(?))`, append(args, f.OrgID, emails)
	}
	if f.IP != "" {
		w, args = w+` AND e.client_ip=?`, append(args, f.IP)
	}
	return w, args
}

// OrgEvents are a page of the events the filter picks, newest first unless
// Asc, and how many it picks in all.
func OrgEvents(ctx context.Context, q Querier, f OrgEventFilter) ([]OrgEvent, int64, error) {
	where, args := f.where()
	var total int64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*)`+orgEventFrom+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := ` ORDER BY e.id DESC`
	if f.Asc {
		order = ` ORDER BY e.id`
	}
	rows, err := q.QueryContext(ctx, `SELECT e.time, e.action, e.target,
		CASE WHEN e.actor_outside=1 THEN '' ELSE e.client_ip END, COALESCE(NULLIF(e.actor_email,''), a.email, ''),
		COALESCE(NULLIF(e.actor_name,''), NULLIF(u.display_name,''), u.name, '')`+orgEventFrom+where+order+` LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []OrgEvent{}
	for rows.Next() {
		var r OrgEvent
		if err := rows.Scan(&r.At, &r.Action, &r.Target, &r.IP, &r.Email, &r.Display); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// OrgMemberShownEmail is the address a member is shown by: their first
// address, or the one they were invited at; "" if neither, ErrNotFound if
// orgID has no such member.
func OrgMemberShownEmail(ctx context.Context, q Querier, orgID, memberID string) (string, error) {
	var email sql.NullString
	err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT email FROM addresses WHERE user_id=m.user_id ORDER BY ord LIMIT 1), m.invite_email)
		FROM org_members m WHERE m.id=? AND m.org_id=?`, memberID, orgID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email.String, err
}
