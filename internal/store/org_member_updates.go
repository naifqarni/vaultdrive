package store

import (
	"context"
	"fmt"
)

// LeaveOrg removes a member who leaves on their own, with their
// unprivatization request, invitation record and admin roles.
func LeaveOrg(ctx context.Context, q Querier, memberID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{`DELETE FROM org_members WHERE id=?`, `DELETE FROM org_unprivatizations WHERE member_id=?`,
		`DELETE FROM org_invited_members WHERE member_id=?`, `DELETE FROM org_role_assignments WHERE member_id=?`} {
		if _, err := q.ExecContext(ctx, s, memberID); err != nil {
			return err
		}
	}
	return nil
}

// ForgetMemberRecords deletes what hangs off a member an admin removes:
// their unprivatization request, invitation record, admin roles and join
// links, so an invitation email no longer signs them in.
func ForgetMemberRecords(ctx context.Context, q Querier, memberID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{`DELETE FROM org_unprivatizations WHERE member_id=?`, `DELETE FROM org_invited_members WHERE member_id=?`,
		`DELETE FROM org_role_assignments WHERE member_id=?`, `DELETE FROM org_join_tokens WHERE member_id=?`} {
		if _, err := q.ExecContext(ctx, s, memberID); err != nil {
			return err
		}
	}
	return nil
}

// CloseMemberAccount closes an account the organization made: its
// sessions, addresses, address keys, the organization's copies of its
// keys and its recovery phrase go, its login name is freed and its
// verifier replaced with one no password matches. closed_org keeps the
// organization's say over the shares it held.
func CloseMemberAccount(ctx context.Context, q Querier, orgID, userID string) error {
	ctx = ctxWrite(ctx)
	for _, s := range []string{
		`DELETE FROM sessions WHERE user_id=?`,
		`DELETE FROM org_address_keys WHERE key_id IN (SELECT k.id FROM address_keys k JOIN addresses a ON a.id=k.address_id WHERE a.user_id=?)`,
		`DELETE FROM address_keys WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
		`DELETE FROM address_settings WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
		`DELETE FROM signed_key_lists WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
		`DELETE FROM kt_verified_epochs WHERE address_id IN (SELECT id FROM addresses WHERE user_id=?)`,
		`DELETE FROM addresses WHERE user_id=?`,
		`DELETE FROM org_member_keys WHERE key_id IN (SELECT id FROM user_keys WHERE user_id=?)`,
		`DELETE FROM mnemonic_keys WHERE user_id=?`,
		`DELETE FROM mnemonics WHERE user_id=?`,
	} {
		if _, err := q.ExecContext(ctx, s, userID); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(ctx, `UPDATE users SET name=?, srp_verifier=?, closed_org=? WHERE id=?`, "deleted-"+userID, make([]byte, 256), orgID, userID)
	return err
}

// DeleteOrgMember deletes a membership.
func DeleteOrgMember(ctx context.Context, q Querier, memberID string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `DELETE FROM org_members WHERE id=?`, memberID)
	return err
}

// SetDisplayName sets an account's display name.
func SetDisplayName(ctx context.Context, q Querier, userID, name string) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE users SET display_name=? WHERE id=?`, name, userID)
	return err
}

// SetInviteMaxSpace sets the storage an invitation will get on joining.
func SetInviteMaxSpace(ctx context.Context, q Querier, memberID string, maxSpace int64) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET invite_max_space=? WHERE id=?`, maxSpace, memberID)
	return err
}

// Member limits SetMemberLimit may set.
const (
	LimitVPN  = "max_vpn"
	LimitAI   = "max_ai"
	LimitLumo = "max_lumo"
)

// SetMemberLimit sets one of a member's limits (LimitVPN, LimitAI,
// LimitLumo); any other column is refused.
func SetMemberLimit(ctx context.Context, q Querier, memberID, limit string, v int64) error {
	switch limit {
	case LimitVPN, LimitAI, LimitLumo:
	default:
		return fmt.Errorf("store: unknown member limit %q", limit)
	}
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET `+limit+`=? WHERE id=?`, v, memberID)
	return err
}

// SetOrgMemberState enables or disables a member.
func SetOrgMemberState(ctx context.Context, q Querier, memberID string, state int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET state=? WHERE id=?`, state, memberID)
	return err
}

// MakeAdmin gives a member the admin role, with keyState for the
// organization key they hold so far.
func MakeAdmin(ctx context.Context, q Querier, memberID string, keyState int) error {
	_, err := q.ExecContext(ctxWrite(ctx), `UPDATE org_members SET role=2, org_key_state=? WHERE id=?`, keyState, memberID)
	return err
}
