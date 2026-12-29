package store

import "context"

// MemberReportRow is one member in an organization's members report.
type MemberReportRow struct {
	MemberID, Display, Name, Email string
	Role, State, Private           int
	UsedSpace, MaxSpace            int64
	Created, LastActive, Rotated   int64
	Sessions, TOTP, SecurityKeys   int
	SSO                            bool
}

// MemberReport lists up to limit members of orgID, oldest first: who they
// are, their storage, state and role, their sessions and second factors.
func MemberReport(ctx context.Context, q Querier, orgID string, limit int) ([]MemberReportRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, COALESCE(u.display_name,''), COALESCE(u.name, m.invite_email),
		COALESCE((SELECT email FROM addresses a WHERE a.user_id=m.user_id ORDER BY a.ord, a.email LIMIT 1), m.invite_email),
		m.role, m.state, m.private,
		COALESCE((SELECT SUM(vu.bytes) FROM volume_usage vu JOIN volumes v ON v.id=vu.volume_id WHERE v.user_id=m.user_id AND v.org_id=''),0),
		COALESCE(u.max_space, m.invite_max_space), m.created,
		(SELECT COALESCE(MAX(s.created),0) FROM sessions s WHERE s.user_id=m.user_id),
		(SELECT COALESCE(MAX(s.rotated_at),0) FROM sessions s WHERE s.user_id=m.user_id),
		(SELECT COUNT(*) FROM sessions s WHERE s.user_id=m.user_id),
		(SELECT COUNT(*) FROM totp t WHERE t.user_id=m.user_id AND t.secret IS NOT NULL),
		(SELECT COUNT(*) FROM fido2_keys f WHERE f.user_id=m.user_id),
		COALESCE(u.sso,0)
		FROM org_members m LEFT JOIN users u ON u.id=m.user_id WHERE m.org_id=? ORDER BY m.created, m.id LIMIT ?`, orgID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberReportRow{}
	for rows.Next() {
		var r MemberReportRow
		if err := rows.Scan(&r.MemberID, &r.Display, &r.Name, &r.Email, &r.Role, &r.State, &r.Private, &r.UsedSpace, &r.MaxSpace,
			&r.Created, &r.LastActive, &r.Rotated, &r.Sessions, &r.TOTP, &r.SecurityKeys, &r.SSO); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SharingReportRow is one way an organization's files reach outside it.
// Kind is public_link, external_invitation, invitation_outside or
// member_outside; Expires, LastAccess, Accesses and CustomPassword are
// only for public links.
type SharingReportRow struct {
	Kind, ShareID, LinkID, VolumeID, Owner, Recipient string
	Permissions                                       int
	Created, Expires, LastAccess, Accesses            int64
	CustomPassword                                    bool
}

// reportOrgVolumes selects the volumes of an organization: its members' own and
// its shared drives. ?1 is the organization.
const reportOrgVolumes = `(SELECT id FROM volumes WHERE org_id=?1 OR (org_id='' AND user_id IN (SELECT user_id FROM org_members WHERE org_id=?1 AND user_id IS NOT NULL)))`

// reportOrgEmails selects the addresses of an organization's members.
const reportOrgEmails = `(SELECT lower(a.email) FROM addresses a JOIN org_members m ON m.user_id=a.user_id WHERE m.org_id=?1)`

// SharingReport lists what in orgID's drives reaches outside it: public
// links, invitations by email, invitations of and memberships held by
// addresses that are not the organization's, up to limit of each, in
// that order.
func SharingReport(ctx context.Context, q Querier, orgID string, limit int) ([]SharingReportRow, error) {
	out := []SharingReportRow{}
	add := func(query string, scan func(interface{ Scan(...any) error }) (SharingReportRow, error)) error {
		rows, err := q.QueryContext(ctx, query, orgID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scan(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}
	if err := add(`SELECT u.share_id, sh.link_id, sh.volume_id, u.creator_email, u.permissions, u.flags, u.created, COALESCE(u.expires,0),
		u.num_accesses, COALESCE(u.last_access,0)
		FROM share_urls u JOIN shares sh ON sh.id=u.share_id WHERE sh.volume_id IN `+reportOrgVolumes+` ORDER BY u.created LIMIT ?2`,
		func(sc interface{ Scan(...any) error }) (SharingReportRow, error) {
			r := SharingReportRow{Kind: "public_link", Recipient: "anyone with the link"}
			var flags int
			err := sc.Scan(&r.ShareID, &r.LinkID, &r.VolumeID, &r.Owner, &r.Permissions, &flags, &r.Created, &r.Expires, &r.Accesses, &r.LastAccess)
			r.CustomPassword = flags&1 != 0
			return r, err
		}); err != nil {
		return nil, err
	}
	other := func(kind string) func(interface{ Scan(...any) error }) (SharingReportRow, error) {
		return func(sc interface{ Scan(...any) error }) (SharingReportRow, error) {
			r := SharingReportRow{Kind: kind}
			err := sc.Scan(&r.ShareID, &r.LinkID, &r.VolumeID, &r.Owner, &r.Recipient, &r.Permissions, &r.Created)
			return r, err
		}
	}
	if err := add(`SELECT i.share_id, sh.link_id, sh.volume_id, i.inviter_email, i.invitee_email, i.permissions, i.created
		FROM external_invitations i JOIN shares sh ON sh.id=i.share_id WHERE sh.volume_id IN `+reportOrgVolumes+` ORDER BY i.created LIMIT ?2`,
		other("external_invitation")); err != nil {
		return nil, err
	}
	if err := add(`SELECT i.share_id, sh.link_id, sh.volume_id, i.inviter_email, i.invitee_email, i.permissions, i.created
		FROM invitations i JOIN shares sh ON sh.id=i.share_id WHERE sh.volume_id IN `+reportOrgVolumes+`
		AND lower(i.invitee_email) NOT IN `+reportOrgEmails+` ORDER BY i.created LIMIT ?2`,
		other("invitation_outside")); err != nil {
		return nil, err
	}
	if err := add(`SELECT m.share_id, sh.link_id, sh.volume_id, m.inviter_email, m.email, m.permissions, m.created
		FROM members m JOIN shares sh ON sh.id=m.share_id WHERE sh.volume_id IN `+reportOrgVolumes+`
		AND lower(m.email) NOT IN `+reportOrgEmails+` ORDER BY m.created LIMIT ?2`,
		other("member_outside")); err != nil {
		return nil, err
	}
	return out, nil
}
