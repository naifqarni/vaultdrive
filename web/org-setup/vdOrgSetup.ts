// When an organization still needs its administrator to finish its setup: it is a company the
// operator created (it has a name; a person's own account sits in an unnamed one), it is active,
// its people need the organization's key, and no key has been made yet. A vaultdrive addition (see
// VdOrgSetupGate.tsx); it imports nothing, so `node --test` runs it as it is.

export type OrgLike = { Name?: string; State?: number; RequiresKey?: number; HasKeys?: number } | undefined;
export type UserLike = { isAdmin?: boolean } | undefined;

// ORGANIZATION_STATE.ACTIVE in @proton/shared/lib/constants.
const ACTIVE = 1;

export const needsOrgSetup = (user: UserLike, org: OrgLike): boolean =>
    !!user?.isAdmin && !!org && !!org.Name && org.State === ACTIVE && !!org.RequiresKey && !org.HasKeys;
