#!/usr/bin/env node
// Offers "Disable user" (and "Enable user") for every member who has joined, on the Account
// app's Users page, so that an administrator can suspend someone who leaves before handing over
// and removing (docs/admin/organization-admin-guide.md, "When a member leaves").
//
// Proton offers it only for members of type MANAGED (sub-users the organization made). This
// server answers every member as type 0 (a Proton account of their own), because the Account app
// gives such members the "Remove user?" dialog that matches what removing does here; so the
// action never showed. The server decides who may be disabled (PUT core/v4/members/{id}/disable,
// internal/server/org_members.go: not yourself, not the owner, not a pending invitation), so the
// patch only stops hiding it from members who joined. The flag it also needs,
// AccountSettingsUserDisableFE, is turned on by the server (frontendToggles).
//
//   node web/scripts/member-disable.mjs <WebClients checkout>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

export const file = 'packages/settings/src/containers/members/MemberActions.tsx';

const from = `    const canUpdateMemberState = !member.Self && member.Type === MEMBER_TYPE.MANAGED && hasUpdatePermission;`;
const to = `    /* vaultdrive: any member who joined, the server decides (web/scripts/member-disable.mjs) */
    const canUpdateMemberState = !member.Self && member.State !== MEMBER_STATE.STATUS_INVITED && hasUpdatePermission;`;

/** Returns the patched source, or null when the upstream code moved. Patching twice changes nothing. */
export const patchSource = (text) => {
    if (text.includes(to)) {
        return text;
    }
    return text.includes(from) ? text.replace(from, to) : null;
};

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
    const root = process.argv[2];
    if (!root) {
        console.error('usage: member-disable.mjs <WebClients checkout>');
        process.exit(2);
    }
    let text;
    try {
        text = readFileSync(join(root, file), 'utf8');
    } catch {
        process.exit(0); // a checkout without the Account settings (the Docs pin)
    }
    const patched = patchSource(text);
    if (patched === null) {
        console.error(`member-disable: ${file}: the Users page's disable action moved; update this patch`);
        process.exit(1);
    }
    writeFileSync(join(root, file), patched);
    console.log('member-disable: the Users page offers Disable user for members who joined');
}
