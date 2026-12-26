#!/usr/bin/env node
// Offers "Reset two-factor authentication" on the Account app's Users page, for a member who lost
// their authenticator app or security key (docs/two-factor-and-recovery.md, "Lost factor").
//
// Proton has no such action: its support team does it. Here the organization's administrator
// does, through PUT core/v4/members/{id}/2fa-reset (internal/server/org_2fa_reset.go). The server
// decides who may be reset (not yourself, not an owner, not a single sign-on member, only by an
// administrator who has a second factor of their own, another administrator only by an owner) and
// asks for the administrator's password and second factor with the usual missing-scope prompt, so
// the patch only shows the action where it can work and asks the administrator to confirm.
//
//   node web/scripts/member-2fa-reset.mjs <WebClients checkout>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

export const file = 'packages/settings/src/containers/members/MemberActions.tsx';

const marker = '/* vaultdrive: member-2fa-reset */';

const edits = [
    [
        `import { useFlag } from '@proton/unleash/useFlag';`,
        `import { useFlag } from '@proton/unleash/useFlag';
${marker}
import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';`,
    ],
    [
        `    return {
        canAddAddress,
        canDelete,`,
        `    // vaultdrive: the server refuses the rest (web/scripts/member-2fa-reset.mjs)
    const canResetTwoFactor = Boolean(
        !isSelf &&
            !isMemberSSO &&
            hasUpdatePermission &&
            !member.Subscriber &&
            (member.Role !== MEMBER_ROLE.ORGANIZATION_ADMIN || isOwner) &&
            (member as any)['2faStatus']
    );

    return {
        canResetTwoFactor,
        canAddAddress,
        canDelete,`,
    ],
    [
        `        canRetryRoleAssignment,
        isOrganizationDelinquent,
    },
}: Props) => {
    const [loading, withLoading] = useLoading();`,
        `        canRetryRoleAssignment,
        isOrganizationDelinquent,
        canResetTwoFactor,
    },
}: Props) => {
    const [loading, withLoading] = useLoading();
    const vdApi = useApi();
    const { createNotification: vdNotify } = useNotifications();
    const [vdConfirmModal, vdShowConfirm] = useConfirmActionModal();
    const vdResetTwoFactor = () =>
        vdShowConfirm({
            title: c('vd:MemberTwoFactor').t\`Reset two-factor authentication?\`,
            message: c('vd:MemberTwoFactor')
                .t\`This removes the user's authenticator app, recovery codes and security keys, and signs them out on every device. Their password and files are not touched. Where your organization requires two-factor authentication, they must set up a new one as soon as they sign in. People pretending to be a locked-out colleague are a common attack: first check that it is really them asking, for example by calling them back on a number you already know.\`,
            submitText: c('vd:MemberTwoFactor').t\`Reset\`,
            onSubmit: async () => {
                const res = await vdApi<{ Emailed?: number }>({ url: \`core/v4/members/\${member.ID}/2fa-reset\`, method: 'put' });
                vdNotify({
                    text: res?.Emailed
                        ? c('vd:MemberTwoFactor').t\`Two-factor authentication was reset. The user was emailed about it.\`
                        : c('vd:MemberTwoFactor').t\`Two-factor authentication was reset. No email could reach the user, so tell them yourself.\`,
                });
            },
        });`,
    ],
    [
        `        canDelete &&
            ({
                key: 'delete',`,
        `        canResetTwoFactor && {
            key: 'vdResetTwoFactor',
            text: c('vd:MemberTwoFactor').t\`Reset two-factor authentication\`,
            disabled: isOrganizationDelinquent,
            onClick: vdResetTwoFactor,
        },
        canDelete &&
            ({
                key: 'delete',`,
    ],
    [
        `    if (!list.length) {
        return null;
    }

    return (
        <DropdownActionsIcon
            loading={loading}
            list={list}
            size="small"
            iconElement={<IcThreeDotsVertical alt={c('Title').t\`Open actions dropdown\`} />}
            shape="ghost"
        />
    );`,
        `    if (!list.length) {
        return null;
    }

    return (
        <>
            {vdConfirmModal}
            <DropdownActionsIcon
                loading={loading}
                list={list}
                size="small"
                iconElement={<IcThreeDotsVertical alt={c('Title').t\`Open actions dropdown\`} />}
                shape="ghost"
            />
        </>
    );`,
    ],
];

/** Returns the patched source, or null when the upstream code moved. Patching twice changes nothing. */
export const patchSource = (text) => {
    if (text.includes(marker)) {
        return text;
    }
    for (const [from, to] of edits) {
        if (!text.includes(from)) {
            return null;
        }
        text = text.replace(from, to);
    }
    return text;
};

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
    const root = process.argv[2];
    if (!root) {
        console.error('usage: member-2fa-reset.mjs <WebClients checkout>');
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
        console.error(`member-2fa-reset: ${file}: the Users page's member actions moved; update this patch`);
        process.exit(1);
    }
    writeFileSync(join(root, file), patched);
    console.log('member-2fa-reset: the Users page offers Reset two-factor authentication');
}
