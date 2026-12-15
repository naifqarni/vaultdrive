package server

import (
	"database/sql"
	"net/http"
)

// Tightening the sharing policy (docs/isolation.md).
//
// The policy (org_links.go) is checked whenever someone shares, so it
// decides what can be shared from now on. On its own it would leave in
// place what was shared before: an organization that closes itself to the
// outside would still have members' files open to guests and to linked
// organizations. So when an administrator makes the policy stricter, the
// access it no longer allows goes too, in the same transaction:
//
//   - memberships and pending invitations of people outside the
//     organization on its shares: guests from "linked organizations only"
//     up, people of organizations that are not linked from "linked
//     organizations only", everyone outside at "nobody outside";
//   - invitations by email (which would make a guest) from "linked
//     organizations only" up;
//   - the organization's own members' memberships and invitations on other
//     organizations' shares, under the same rules, since the policy is
//     checked on both sides of a share.
//
// Public links are not people and stay as they are.
//
// Nothing is removed unasked. A change that would remove anything is
// refused with the counts (errConfirmOutsideRemoval), and goes through
// when it is sent again with RemoveOutsideAccess set to the total it was
// shown; if the total changed in between, it is refused again with the new
// counts, so the administrator always confirms what actually goes.

// outsideCounts is what a stricter policy would take away.
type outsideCounts struct {
	Members             int // memberships of shares
	Invitations         int // pending invitations to accounts
	ExternalInvitations int // pending invitations by email
}

func (o outsideCounts) total() int { return o.Members + o.Invitations + o.ExternalInvitations }

func (o outsideCounts) json() J {
	return J{"Members": o.Members, "Invitations": o.Invitations, "ExternalInvitations": o.ExternalInvitations, "Total": o.total()}
}

// errConfirmOutsideRemoval asks the administrator to confirm what a
// stricter policy removes.
func errConfirmOutsideRemoval(o outsideCounts) error {
	return &apiError{Status: http.StatusConflict, Code: codeInvalidRequirements,
		Message: "This policy removes access that people outside the organization have now. Confirm to remove it",
		Details: o.json()}
}

// The conditions below take ?1 the organization, ?2 the new policy and ?3
// the state of an active link. u is the account that has or is invited to
// the access, v the volume of the share.
const (
	// Outsiders on the organization's own shares.
	outgoingSQL = `(v.tenant_id=?1 AND ((u.guest_of=?1 AND ?2>=1) OR (u.tenant_id<>?1 AND (?2>=2 OR (?2=1 AND (u.guest_of<>'' OR NOT ` +
		`EXISTS (SELECT 1 FROM org_links l WHERE l.state=?3 AND ((l.org_a=?1 AND l.org_b=u.tenant_id) OR (l.org_a=u.tenant_id AND l.org_b=?1)))))))))`
	// The organization's members on other organizations' shares.
	incomingSQL = `(v.tenant_id<>?1 AND u.tenant_id=?1 AND u.guest_of='' AND (?2>=2 OR (?2=1 AND NOT ` +
		`EXISTS (SELECT 1 FROM org_links l WHERE l.state=?3 AND ((l.org_a=?1 AND l.org_b=v.tenant_id) OR (l.org_a=v.tenant_id AND l.org_b=?1))))))`
	brokenSQL = `(` + outgoingSQL + ` OR ` + incomingSQL + `)`

	brokenMembersSQL = `SELECT m.id, m.share_id, m.user_id, m.email FROM members m
		JOIN users u ON u.id=m.user_id JOIN shares s ON s.id=m.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE ` + brokenSQL
	brokenInvitationsSQL = `SELECT i.id FROM invitations i
		JOIN users u ON u.id=i.invitee_user_id JOIN shares s ON s.id=i.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE ` + brokenSQL
	brokenExternalSQL = `SELECT e.id FROM external_invitations e
		JOIN shares s ON s.id=e.share_id JOIN volumes v ON v.id=s.volume_id
		WHERE v.tenant_id=?1 AND ?2>=1`
)

type brokenMember struct{ id, shareID, userID, email string }

// outsideAccess lists what policy p no longer allows for organization org.
func outsideAccess(q querier, org string, p int) (members []brokenMember, invitations, external []string, err error) {
	rows, err := q.Query(brokenMembersSQL, org, p, orgLinkActive)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var m brokenMember
		if err := rows.Scan(&m.id, &m.shareID, &m.userID, &m.email); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		members = append(members, m)
	}
	if err := closeRows(rows); err != nil {
		return nil, nil, nil, err
	}
	ids := func(query string, args ...any) ([]string, error) {
		rows, err := q.Query(query, args...)
		if err != nil {
			return nil, err
		}
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, id)
		}
		return out, closeRows(rows)
	}
	if invitations, err = ids(brokenInvitationsSQL, org, p, orgLinkActive); err != nil {
		return nil, nil, nil, err
	}
	if external, err = ids(brokenExternalSQL, org, p); err != nil {
		return nil, nil, nil, err
	}
	return members, invitations, external, nil
}

func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	return rows.Close()
}

// tightenSharing removes what policy p no longer allows, once the
// administrator has confirmed the total (confirmed is nil when they have
// not been asked yet). It runs in the transaction that changes the policy.
func tightenSharing(tx *sql.Tx, actor, org string, p int, confirmed *int) (outsideCounts, error) {
	members, invitations, external, err := outsideAccess(tx, org, p)
	if err != nil {
		return outsideCounts{}, err
	}
	counts := outsideCounts{Members: len(members), Invitations: len(invitations), ExternalInvitations: len(external)}
	if counts.total() == 0 {
		return counts, nil
	}
	if confirmed == nil || *confirmed != counts.total() {
		return counts, errConfirmOutsideRemoval(counts)
	}
	for _, m := range members {
		if _, err := tx.Exec(`DELETE FROM members WHERE id=?`, m.id); err != nil {
			return counts, err
		}
		if err := shareActivity(tx, m.shareID, activity{Action: actShareRemove, Actor: actor, Target: m.userID, Detail: m.email}); err != nil {
			return counts, err
		}
		if err := addUserEvent(tx, m.userID, userEventShare); err != nil {
			return counts, err
		}
	}
	for _, id := range invitations {
		if _, err := tx.Exec(`DELETE FROM invitations WHERE id=?`, id); err != nil {
			return counts, err
		}
	}
	for _, id := range external {
		if _, err := tx.Exec(`DELETE FROM external_invitations WHERE id=?`, id); err != nil {
			return counts, err
		}
	}
	return counts, nil
}
