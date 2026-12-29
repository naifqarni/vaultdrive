package server

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/naifqarni/vaultdrive/internal/store"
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

// outsideAccess lists what policy p no longer allows for organization org.
func outsideAccess(q querier, org string, p int) ([]store.OutsideMember, []string, []string, error) {
	return store.OutsideAccess(context.TODO(), q, org, p, orgLinkActive)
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
		if err := store.DeleteMember(context.TODO(), tx, m.ID); err != nil {
			return counts, err
		}
		if err := shareActivity(tx, m.ShareID, activity{Action: actShareRemove, Actor: actor, Target: m.UserID, Detail: m.Email}); err != nil {
			return counts, err
		}
		if err := addUserEvent(tx, m.UserID, userEventShare); err != nil {
			return counts, err
		}
	}
	for _, id := range invitations {
		if err := store.DeleteInvitationByID(context.TODO(), tx, id); err != nil {
			return counts, err
		}
	}
	for _, id := range external {
		if err := store.DeleteExternalInvitationByID(context.TODO(), tx, id); err != nil {
			return counts, err
		}
	}
	return counts, nil
}
