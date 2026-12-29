package store

import "context"

// The conditions below take ?1 the organization, ?2 the new policy and ?3
// the state of an active link. u is the account that has or is invited to
// the access, v the volume of the share.
const (
	// Outsiders on the organization's own shares.
	cutOutgoingSQL = `(v.tenant_id=?1 AND ((u.guest_of=?1 AND ?2>=1) OR (u.tenant_id<>?1 AND (?2>=2 OR (?2=1 AND (u.guest_of<>'' OR NOT ` +
		`EXISTS (SELECT 1 FROM org_links l WHERE l.state=?3 AND ((l.org_a=?1 AND l.org_b=u.tenant_id) OR (l.org_a=u.tenant_id AND l.org_b=?1)))))))))`
	// The organization's members on other organizations' shares.
	cutIncomingSQL = `(v.tenant_id<>?1 AND u.tenant_id=?1 AND u.guest_of='' AND (?2>=2 OR (?2=1 AND NOT ` +
		`EXISTS (SELECT 1 FROM org_links l WHERE l.state=?3 AND ((l.org_a=?1 AND l.org_b=v.tenant_id) OR (l.org_a=v.tenant_id AND l.org_b=?1))))))`
	cutSQL = `(` + cutOutgoingSQL + ` OR ` + cutIncomingSQL + `)`
)

// OutsideMember is a membership a stricter sharing policy takes away.
type OutsideMember struct{ ID, ShareID, UserID, Email string }

// OutsideAccess lists what sharing policy p (0 guests and linked
// organizations, 1 linked
// organizations only, 2 nobody outside) no longer allows for organization
// org, linkActive being the state of an active organization link: the
// memberships and account invitations of outsiders on its shares and of
// its members on other organizations' shares, and the invitations by email
// on its shares.
func OutsideAccess(ctx context.Context, q Querier, org string, p, linkActive int) (members []OutsideMember, invitations, external []string, err error) {
	rows, err := q.QueryContext(ctx, `SELECT m.id, m.share_id, m.user_id, m.email FROM members m
		JOIN users u ON u.id=m.user_id JOIN shares s ON s.id=m.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE `+cutSQL, org, p, linkActive)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m OutsideMember
		if err := rows.Scan(&m.ID, &m.ShareID, &m.UserID, &m.Email); err != nil {
			return nil, nil, nil, err
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	if invitations, err = strings1(ctx, q, `SELECT i.id FROM invitations i
		JOIN users u ON u.id=i.invitee_user_id JOIN shares s ON s.id=i.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE `+cutSQL, org, p, linkActive); err != nil {
		return nil, nil, nil, err
	}
	if external, err = strings1(ctx, q, `SELECT e.id FROM external_invitations e
		JOIN shares s ON s.id=e.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE v.tenant_id=?1 AND ?2>=1`, org, p); err != nil {
		return nil, nil, nil, err
	}
	return members, invitations, external, nil
}

// DeleteInvitationByID deletes a pending invitation to an account.
func DeleteInvitationByID(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM invitations WHERE id=?`, id)
	return err
}

// DeleteExternalInvitationByID deletes a pending invitation by email.
func DeleteExternalInvitationByID(ctx context.Context, q Querier, id string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM external_invitations WHERE id=?`, id)
	return err
}
