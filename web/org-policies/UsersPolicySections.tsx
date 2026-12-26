// Sections added to the organization's Users page (web/scripts/org-policies.mjs):
//   StorageTiersSection: named storage sizes that the identity provider assigns
//     GET/POST /core/v4/organizations/storage-tiers, PUT/DELETE .../storage-tiers/{name}
//   InviteExistingSection: invite an account that already exists on this server
//     POST /core/v4/members/invitations
// The server checks the roles and the storage pool (internal/server/org_storage_tiers.go,
// org_admin.go). docs/org-policies.md.
import { useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { membersThunk } from '@proton/account/members';
import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import Checkbox from '@proton/components/components/input/Checkbox';
import { InputField as InputFieldTwo } from '@proton/components/components/v2/field/InputField';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import useLoading from '@proton/hooks/useLoading';
import { useDispatch } from '@proton/redux-shared-store/sharedProvider';
import { CacheType } from '@proton/redux-utilities/interface';

import { GiB, Hint } from './OrgPolicyParts';

type Tier = { Name: string; MaxSpace: number; Default: number; Members: number };

const gib = (bytes: number) => {
    const n = bytes / GiB;
    return Number.isInteger(n) ? String(n) : n.toFixed(1);
};

export const StorageTiersSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [tiers, setTiers] = useState<Tier[]>();
    const [name, setName] = useState('');
    const [size, setSize] = useState('');
    const [isDefault, setIsDefault] = useState(false);
    const [editing, setEditing] = useState<{ name: string; size: string }>();
    const [busy, withBusy] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    const load = () =>
        api<{ Tiers: Tier[] }>({ url: 'core/v4/organizations/storage-tiers', method: 'get' }).then(
            (r) => setTiers(r.Tiers),
            () => setTiers([])
        );
    useEffect(() => {
        void load();
    }, []);

    if (!tiers) {
        return <CircleLoader />;
    }
    const bytes = (v: string) => Math.round(Number(v) * GiB);
    const validSize = (v: string) => v !== '' && Number(v) > 0 && Number.isFinite(Number(v));

    const create = () =>
        withBusy(
            api({
                url: 'core/v4/organizations/storage-tiers',
                method: 'post',
                data: { Name: name.trim(), MaxSpace: bytes(size), Default: isDefault ? 1 : 0 },
            }).then(async () => {
                setName('');
                setSize('');
                setIsDefault(false);
                createNotification({ text: c('vd:OrgPolicies').t`Storage tier added` });
                await load();
            })
        ).catch(() => undefined);

    const update = (t: Tier, data: { MaxSpace?: number; Default?: number }) =>
        withBusy(
            api({ url: `core/v4/organizations/storage-tiers/${encodeURIComponent(t.Name)}`, method: 'put', data }).then(
                async () => {
                    setEditing(undefined);
                    createNotification({ text: c('vd:OrgPolicies').t`Storage tier saved` });
                    await load();
                }
            )
        ).catch(() => undefined);

    const remove = (t: Tier) => {
        const tierName = t.Name;
        showConfirm({
            title: c('vd:OrgPolicies').t`Remove storage tier`,
            message: c('vd:OrgPolicies')
                .t`"${tierName}" is removed. Only a tier nobody is on, and that is not the default, can be removed.`,
            submitText: c('vd:OrgPolicies').t`Remove`,
            actionType: 'danger',
            onSubmit: () =>
                withBusy(
                    api({ url: `core/v4/organizations/storage-tiers/${encodeURIComponent(t.Name)}`, method: 'delete' }).then(load)
                ).catch(() => undefined),
        });
    };

    return (
        <>
            {confirmModal}
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`A tier is a named size, such as "Standard" at 50 GB, that sets the storage of everyone on it. Your identity provider decides who is on which tier (the storageTier attribute in SCIM, or the operator's storage groups); you decide what each tier means. The default tier applies to single sign-on members the provider puts on none. Making a tier smaller never deletes files.`}
            </SettingsParagraph>
            {tiers.length > 0 && (
                <table className="simple-table mb-4" data-testid="vd-tiers">
                    <thead>
                        <tr>
                            <th scope="col">{c('vd:OrgPolicies').t`Tier`}</th>
                            <th scope="col">{c('vd:OrgPolicies').t`Storage`}</th>
                            <th scope="col">{c('vd:OrgPolicies').t`Members`}</th>
                            <th scope="col" className="text-right">
                                <span className="sr-only">{c('vd:OrgPolicies').t`Actions`}</span>
                            </th>
                        </tr>
                    </thead>
                    <tbody>
                        {tiers.map((t) => {
                            const n = t.Members;
                            const g = gib(t.MaxSpace);
                            return (
                                <tr key={t.Name}>
                                    <td>
                                        {t.Name}
                                        {t.Default === 1 && (
                                            <span className="color-weak"> · {c('vd:OrgPolicies').t`Default`}</span>
                                        )}
                                    </td>
                                    <td>
                                        {editing?.name === t.Name ? (
                                            <InputFieldTwo
                                                id={`vd-tier-size-${t.Name}`}
                                                type="number"
                                                min={1}
                                                value={editing.size}
                                                onValue={(v: string) => setEditing({ name: t.Name, size: v })}
                                                suffix="GB"
                                            />
                                        ) : (
                                            c('vd:OrgPolicies').t`${g} GB`
                                        )}
                                    </td>
                                    <td>{c('vd:OrgPolicies').ngettext(msgid`${n} member`, `${n} members`, n)}</td>
                                    <td className="text-right">
                                        <div className="inline-flex gap-2">
                                            {editing?.name === t.Name ? (
                                                <>
                                                    <Button
                                                        size="small"
                                                        color="norm"
                                                        disabled={!validSize(editing.size)}
                                                        loading={busy}
                                                        onClick={() => void update(t, { MaxSpace: bytes(editing.size) })}
                                                    >
                                                        {c('vd:OrgPolicies').t`Save`}
                                                    </Button>
                                                    <Button size="small" shape="outline" onClick={() => setEditing(undefined)}>
                                                        {c('vd:OrgPolicies').t`Cancel`}
                                                    </Button>
                                                </>
                                            ) : (
                                                <>
                                                    <Button
                                                        size="small"
                                                        shape="outline"
                                                        onClick={() => setEditing({ name: t.Name, size: gib(t.MaxSpace) })}
                                                    >
                                                        {c('vd:OrgPolicies').t`Change size`}
                                                    </Button>
                                                    {t.Default !== 1 && (
                                                        <Button size="small" shape="outline" onClick={() => void update(t, { Default: 1 })}>
                                                            {c('vd:OrgPolicies').t`Make default`}
                                                        </Button>
                                                    )}
                                                    <Button size="small" shape="outline" onClick={() => remove(t)}>
                                                        {c('vd:OrgPolicies').t`Remove`}
                                                    </Button>
                                                </>
                                            )}
                                        </div>
                                    </td>
                                </tr>
                            );
                        })}
                    </tbody>
                </table>
            )}
            <form
                className="flex gap-2 items-end flex-wrap"
                onSubmit={(e) => {
                    e.preventDefault();
                    void create();
                }}
            >
                <InputFieldTwo
                    id="vd-tier-name"
                    label={c('vd:OrgPolicies').t`Tier name`}
                    placeholder={c('vd:OrgPolicies').t`Standard`}
                    maxLength={64}
                    value={name}
                    onValue={setName}
                />
                <InputFieldTwo
                    id="vd-tier-size"
                    type="number"
                    min={1}
                    label={c('vd:OrgPolicies').t`Storage (GB)`}
                    value={size}
                    onValue={setSize}
                />
                <Checkbox id="vd-tier-default" checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)}>
                    {c('vd:OrgPolicies').t`Default tier`}
                </Checkbox>
                <Button
                    type="submit"
                    color="norm"
                    disabled={!name.trim() || !validSize(size)}
                    loading={busy}
                    data-testid="vd-tier-add"
                >
                    {c('vd:OrgPolicies').t`Add tier`}
                </Button>
            </form>
            <Hint>{c('vd:OrgPolicies').t`Only an Owner can add, change and remove tiers. GB here means 1,024 MB.`}</Hint>
        </>
    );
};

export const InviteExistingSection = () => {
    const api = useApi();
    const dispatch = useDispatch();
    const { createNotification } = useNotifications();
    const [email, setEmail] = useState('');
    const [size, setSize] = useState('5');
    const [busy, withBusy] = useLoading();

    const invite = () =>
        withBusy(
            api({
                url: 'core/v4/members/invitations',
                method: 'post',
                data: { Email: email.trim(), MaxSpace: Math.round(Number(size) * GiB) },
            }).then(async () => {
                setEmail('');
                createNotification({ text: c('vd:OrgPolicies').t`Invitation sent` });
                await dispatch(membersThunk({ cache: CacheType.None })).catch(() => undefined);
            })
        ).catch(() => undefined);

    return (
        <>
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`Someone who already has an account on this server, and is in no other organization, can join yours with their account and files. Nothing is emailed: they accept or decline in their own settings, and the invitation takes a seat until then.`}
            </SettingsParagraph>
            <form
                className="flex gap-2 items-end flex-wrap"
                onSubmit={(e) => {
                    e.preventDefault();
                    void invite();
                }}
            >
                <InputFieldTwo
                    id="vd-invite-email"
                    type="email"
                    label={c('vd:OrgPolicies').t`Their email address`}
                    value={email}
                    onValue={setEmail}
                    dir="ltr"
                />
                <InputFieldTwo
                    id="vd-invite-size"
                    type="number"
                    min={0}
                    label={c('vd:OrgPolicies').t`Storage (GB)`}
                    value={size}
                    onValue={setSize}
                />
                <Button
                    type="submit"
                    color="norm"
                    disabled={!email.trim() || !(Number(size) >= 0)}
                    loading={busy}
                    data-testid="vd-invite-existing"
                >
                    {c('vd:OrgPolicies').t`Invite`}
                </Button>
            </form>
        </>
    );
};
