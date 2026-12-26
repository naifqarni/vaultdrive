// The "Sessions and devices" page of an organization's settings: how long members and
// administrators stay signed in, how many browsers and devices one person may be signed in on at
// once, people with their own limits, and each member's sign-ins with a way to sign one out. It uses
// vaultdrive's own routes (internal/server/org_sessions.go, org_session_limits.go,
// docs/org-sessions.md):
//   GET/PUT /core/v4/organizations/session-policy
//   GET /core/v4/organizations/session-policy/members, PUT/DELETE .../members/{id}
//   GET /core/v4/members/{id}/sign-ins, DELETE /core/v4/members/{id}/sessions/{uid}
// web/scripts/org-sessions.mjs adds the page to the Account app.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { Badge } from '@proton/components/components/badge/Badge';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import Toggle from '@proton/components/components/toggle/Toggle';
import { InputField as InputFieldTwo } from '@proton/components/components/v2/field/InputField';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import SettingsSectionWide from '@proton/components/containers/account/SettingsSectionWide';
import useLoading from '@proton/hooks/useLoading';
import type { APP_NAMES } from '@proton/shared/lib/constants';

type Policy = {
    MaxSessionHours: number;
    IdleTimeoutMinutes: number;
    DefaultMaxSessionHours: number;
    DefaultIdleTimeoutMinutes: number;
    EffectiveMaxSessionHours: number;
    EffectiveIdleTimeoutMinutes: number;
    ServerMaxSessionHours: number;
    AdminMaxSessionHours: number;
    AdminIdleTimeoutMinutes: number;
    DefaultAdminMaxSessionHours: number;
    DefaultAdminIdleTimeoutMinutes: number;
    EffectiveAdminMaxSessionHours: number;
    EffectiveAdminIdleTimeoutMinutes: number;
    MaxBrowserSessions: number;
    MaxDeviceSessions: number;
    OnlySignedInMayEndOthers: number;
};
type MemberRule = { MemberID: string; Exempt: number; MaxBrowserSessions: number; MaxDeviceSessions: number };
type Member = { ID: string; Name?: string; Addresses?: { Email: string }[] };
type SignIn = {
    ID: string;
    Kind: 'Browser' | 'Device';
    ClientName: string;
    DeviceName: string;
    CreateTime: number;
    LastUsedTime: number;
    Held: number;
    Waiting: number;
    ByAdmin: number;
    Current: boolean;
    Sessions: number;
};

const when = (t: number) => new Date(t * 1000).toLocaleString();
const memberName = (m?: Member) => m?.Addresses?.[0]?.Email || m?.Name || '';
const num = (v: string) => (v.trim() === '' ? 0 : Math.floor(Number(v)));

// The four numbers of the session length form, as text while they are edited.
type LengthForm = { maxHours: string; idleMinutes: string; adminMaxHours: string; adminIdleMinutes: string };
const lengthForm = (p: Policy): LengthForm => ({
    maxHours: p.MaxSessionHours ? `${p.MaxSessionHours}` : '',
    idleMinutes: p.IdleTimeoutMinutes ? `${p.IdleTimeoutMinutes}` : '',
    adminMaxHours: p.AdminMaxSessionHours ? `${p.AdminMaxSessionHours}` : '',
    adminIdleMinutes: p.AdminIdleTimeoutMinutes ? `${p.AdminIdleTimeoutMinutes}` : '',
});

const OrgSessionsPage = (_: { app: APP_NAMES }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [policy, setPolicy] = useState<Policy>();
    const [form, setForm] = useState<LengthForm>();
    const [limits, setLimits] = useState({ browsers: '', devices: '' });
    const [rules, setRules] = useState<MemberRule[]>([]);
    const [members, setMembers] = useState<Member[]>([]);
    const [ruleMember, setRuleMember] = useState('');
    const [ruleExempt, setRuleExempt] = useState(true);
    const [ruleLimits, setRuleLimits] = useState({ browsers: '', devices: '' });
    const [viewMember, setViewMember] = useState('');
    const [signIns, setSignIns] = useState<SignIn[]>();
    const [busy, withBusy] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    const applyPolicy = (p: Policy) => {
        setPolicy(p);
        setForm(lengthForm(p));
        setLimits({
            browsers: p.MaxBrowserSessions ? `${p.MaxBrowserSessions}` : '',
            devices: p.MaxDeviceSessions ? `${p.MaxDeviceSessions}` : '',
        });
    };

    const loadRules = () =>
        api<{ MemberRules: MemberRule[] }>({ url: 'core/v4/organizations/session-policy/members', method: 'get' }).then(
            (r) => setRules(r.MemberRules)
        );

    // Every member, page by page (the server sends at most 500 at once).
    const loadMembers = async () => {
        const all: Member[] = [];
        for (let page = 0; page < 100; page++) {
            const r = await api<{ Members: Member[] }>({
                url: 'core/v4/members',
                method: 'get',
                params: { Page: page, PageSize: 500 },
            });
            all.push(...(r.Members || []));
            if ((r.Members || []).length < 500) {
                break;
            }
        }
        return all;
    };

    useEffect(() => {
        void Promise.all([
            api<{ SessionPolicy: Policy }>({ url: 'core/v4/organizations/session-policy', method: 'get' }).then((r) =>
                applyPolicy(r.SessionPolicy)
            ),
            loadRules(),
            loadMembers().then(setMembers),
        ]).catch(() => undefined);
    }, []);

    const save = (data: Record<string, number>, done: string) =>
        withBusy(
            api<{ SessionPolicy: Policy }>({
                url: 'core/v4/organizations/session-policy',
                method: 'put',
                data,
            }).then((r) => {
                applyPolicy(r.SessionPolicy);
                createNotification({ text: done });
            })
        );

    const loadSignIns = (id: string) => {
        setViewMember(id);
        setSignIns(undefined);
        if (!id) {
            return;
        }
        void api<{ SignIns: SignIn[] }>({ url: `core/v4/members/${encodeURIComponent(id)}/sign-ins`, method: 'get' })
            .then((r) => setSignIns(r.SignIns))
            .catch(() => setSignIns([]));
    };

    if (!policy || !form) {
        return (
            <SettingsSectionWide>
                <CircleLoader />
            </SettingsSectionWide>
        );
    }

    const byID = new Map(members.map((m) => [m.ID, m]));
    const defMax = policy.DefaultMaxSessionHours;
    const defIdle = policy.DefaultIdleTimeoutMinutes;
    const defAdminMax = policy.DefaultAdminMaxSessionHours;
    const defAdminIdle = policy.DefaultAdminIdleTimeoutMinutes;
    const effMax = policy.EffectiveMaxSessionHours;
    const effIdle = policy.EffectiveIdleTimeoutMinutes;
    const effAdminMax = policy.EffectiveAdminMaxSessionHours;
    const effAdminIdle = policy.EffectiveAdminIdleTimeoutMinutes;
    const limitText = (n: number) => (n === -1 ? c('vd:Sessions').t`Organization's` : n === 0 ? c('vd:Sessions').t`No limit` : `${n}`);

    const signOut = (s: SignIn) =>
        showConfirm({
            title: c('vd:Sessions').t`Sign out of this browser or device?`,
            message: c('vd:Sessions').t`It signs out at once, with every app it opened. The person can sign in again.`,
            submitText: c('vd:Sessions').t`Sign out`,
            actionType: 'danger',
            canUndo: true,
            onSubmit: async () => {
                await api({ url: `core/v4/members/${encodeURIComponent(viewMember)}/sessions/${encodeURIComponent(s.ID)}`, method: 'delete' });
                createNotification({ text: c('vd:Sessions').t`Signed out` });
                loadSignIns(viewMember);
            },
        });

    return (
        <>
            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:Sessions').t`How long people stay signed in`}</h2>
                <SettingsParagraph>
                    {c('vd:Sessions')
                        .t`A session ends this long after sign-in, or after this long without use, whichever comes first. An open app counts as use. Leave a field empty for the recommended default.`}
                </SettingsParagraph>
                <div className="grid gap-4 md:grid-cols-2 mb-2" style={{ maxWidth: '40rem' }}>
                    <InputFieldTwo
                        type="number"
                        min={1}
                        label={c('vd:Sessions').t`Members: session length (hours)`}
                        placeholder={`${defMax}`}
                        value={form.maxHours}
                        onValue={(v: string) => setForm({ ...form, maxHours: v })}
                        data-testid="sessions-max-hours"
                    />
                    <InputFieldTwo
                        type="number"
                        min={5}
                        label={c('vd:Sessions').t`Members: sign out after inactivity (minutes)`}
                        placeholder={`${defIdle}`}
                        value={form.idleMinutes}
                        onValue={(v: string) => setForm({ ...form, idleMinutes: v })}
                        data-testid="sessions-idle-minutes"
                    />
                    <InputFieldTwo
                        type="number"
                        min={1}
                        label={c('vd:Sessions').t`Administrators: session length (hours)`}
                        placeholder={`${defAdminMax}`}
                        value={form.adminMaxHours}
                        onValue={(v: string) => setForm({ ...form, adminMaxHours: v })}
                        data-testid="sessions-admin-max-hours"
                    />
                    <InputFieldTwo
                        type="number"
                        min={5}
                        label={c('vd:Sessions').t`Administrators: sign out after inactivity (minutes)`}
                        placeholder={`${defAdminIdle}`}
                        value={form.adminIdleMinutes}
                        onValue={(v: string) => setForm({ ...form, adminIdleMinutes: v })}
                        data-testid="sessions-admin-idle-minutes"
                    />
                </div>
                <SettingsParagraph className="color-weak text-sm">
                    {c('vd:Sessions')
                        .t`Now: members ${effMax} hours and ${effIdle} minutes, administrators ${effAdminMax} hours and ${effAdminIdle} minutes. The defaults follow NIST SP 800-63B. Administrators never stay signed in longer than members.`}
                </SettingsParagraph>
                <Button
                    color="norm"
                    loading={busy}
                    onClick={() =>
                        void save(
                            {
                                MaxSessionHours: num(form.maxHours),
                                IdleTimeoutMinutes: num(form.idleMinutes),
                                AdminMaxSessionHours: num(form.adminMaxHours),
                                AdminIdleTimeoutMinutes: num(form.adminIdleMinutes),
                            },
                            c('vd:Sessions').t`Session length saved`
                        )
                    }
                    className="mb-8"
                    data-testid="sessions-save-length"
                >
                    {c('vd:Sessions').t`Save`}
                </Button>
            </SettingsSectionWide>

            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:Sessions').t`Browsers and devices at once`}</h2>
                <SettingsParagraph>
                    {c('vd:Sessions')
                        .t`The most browsers and devices (apps on a computer or phone) one person may be signed in on at the same time. Each browser counts once, however many apps it opens. Someone past the limit is asked to sign out of another one first. The limits count sign-ins as each app reports itself, so they keep people to an agreed number but do not stop someone who already holds a session. Leave empty for no limit.`}
                </SettingsParagraph>
                <div className="grid gap-4 md:grid-cols-2 mb-2" style={{ maxWidth: '40rem' }}>
                    <InputFieldTwo
                        type="number"
                        min={0}
                        max={100}
                        label={c('vd:Sessions').t`Browsers`}
                        placeholder={c('vd:Sessions').t`No limit`}
                        value={limits.browsers}
                        onValue={(v: string) => setLimits({ ...limits, browsers: v })}
                        data-testid="sessions-max-browsers"
                    />
                    <InputFieldTwo
                        type="number"
                        min={0}
                        max={100}
                        label={c('vd:Sessions').t`Devices`}
                        placeholder={c('vd:Sessions').t`No limit`}
                        value={limits.devices}
                        onValue={(v: string) => setLimits({ ...limits, devices: v })}
                        data-testid="sessions-max-devices"
                    />
                </div>
                <div className="flex flex-nowrap gap-2 items-start mb-4" style={{ maxWidth: '40rem' }}>
                    <Toggle
                        className="shrink-0"
                        id="sessions-only-signed-in"
                        checked={policy.OnlySignedInMayEndOthers === 1}
                        loading={busy}
                        onChange={({ target }) =>
                            void save(
                                { OnlySignedInMayEndOthers: target.checked ? 1 : 0 },
                                c('vd:Sessions').t`Saved`
                            )
                        }
                    />
                    <label htmlFor="sessions-only-signed-in" className="flex-1 min-w-0">
                        <span className="block">{c('vd:Sessions').t`Only a browser or device that is already signed in can sign others out`}</span>
                        <span className="block color-weak text-sm">
                            {c('vd:Sessions')
                                .t`Safer: when a person is at the limit, a new sign-in cannot sign their other browsers or devices out, even with the password. They have to sign out from a device they already use, or ask you. Below the limit, a new sign-in works as usual. Administrators can always choose which to sign out.`}
                        </span>
                    </label>
                </div>
                <Button
                    color="norm"
                    loading={busy}
                    onClick={() =>
                        void save(
                            { MaxBrowserSessions: num(limits.browsers), MaxDeviceSessions: num(limits.devices) },
                            c('vd:Sessions').t`Limits saved`
                        )
                    }
                    className="mb-8"
                    data-testid="sessions-save-limits"
                >
                    {c('vd:Sessions').t`Save`}
                </Button>
            </SettingsSectionWide>

            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:Sessions').t`People with their own limits`}</h2>
                <SettingsParagraph>
                    {c('vd:Sessions')
                        .t`Exempt someone from the limits, such as a shared reception computer's account, or give them limits of their own.`}
                </SettingsParagraph>
                <div className="flex flex-wrap gap-2 items-end mb-4">
                    <label className="flex flex-column">
                        <span className="text-semibold mb-1">{c('vd:Sessions').t`Person`}</span>
                        <select
                            className="field"
                            value={ruleMember}
                            onChange={(e) => setRuleMember(e.target.value)}
                            data-testid="sessions-rule-member"
                        >
                            <option value="">{c('vd:Sessions').t`Choose a person`}</option>
                            {members.map((m) => (
                                <option key={m.ID} value={m.ID}>
                                    {memberName(m)}
                                </option>
                            ))}
                        </select>
                    </label>
                    <label className="flex flex-nowrap gap-2 items-center mb-2">
                        <input type="checkbox" checked={ruleExempt} onChange={(e) => setRuleExempt(e.target.checked)} />
                        {c('vd:Sessions').t`No limit`}
                    </label>
                    {!ruleExempt && (
                        <>
                            <InputFieldTwo
                                type="number"
                                min={0}
                                max={100}
                                label={c('vd:Sessions').t`Browsers`}
                                value={ruleLimits.browsers}
                                onValue={(v: string) => setRuleLimits({ ...ruleLimits, browsers: v })}
                            />
                            <InputFieldTwo
                                type="number"
                                min={0}
                                max={100}
                                label={c('vd:Sessions').t`Devices`}
                                value={ruleLimits.devices}
                                onValue={(v: string) => setRuleLimits({ ...ruleLimits, devices: v })}
                            />
                        </>
                    )}
                    <Button
                        disabled={!ruleMember}
                        loading={busy}
                        onClick={() =>
                            void withBusy(
                                api({
                                    url: `core/v4/organizations/session-policy/members/${encodeURIComponent(ruleMember)}`,
                                    method: 'put',
                                    data: ruleExempt
                                        ? { Exempt: 1 }
                                        : {
                                              Exempt: 0,
                                              MaxBrowserSessions: ruleLimits.browsers.trim() === '' ? -1 : num(ruleLimits.browsers),
                                              MaxDeviceSessions: ruleLimits.devices.trim() === '' ? -1 : num(ruleLimits.devices),
                                          },
                                })
                                    .then(loadRules)
                                    .then(() => createNotification({ text: c('vd:Sessions').t`Saved` }))
                            )
                        }
                        data-testid="sessions-rule-save"
                    >
                        {c('vd:Sessions').t`Save`}
                    </Button>
                </div>
                {rules.length > 0 && (
                    <table className="simple-table" data-testid="sessions-rules">
                        <thead>
                            <tr>
                                <th scope="col">{c('vd:Sessions').t`Person`}</th>
                                <th scope="col">{c('vd:Sessions').t`Browsers`}</th>
                                <th scope="col">{c('vd:Sessions').t`Devices`}</th>
                                <th scope="col" className="text-right">
                                    <span className="sr-only">{c('vd:Sessions').t`Actions`}</span>
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {rules.map((r) => (
                                <tr key={r.MemberID}>
                                    <td>{memberName(byID.get(r.MemberID)) || r.MemberID}</td>
                                    <td>{r.Exempt ? c('vd:Sessions').t`No limit` : limitText(r.MaxBrowserSessions)}</td>
                                    <td>{r.Exempt ? c('vd:Sessions').t`No limit` : limitText(r.MaxDeviceSessions)}</td>
                                    <td className="text-right">
                                        <Button
                                            size="small"
                                            shape="outline"
                                            onClick={() =>
                                                void withBusy(
                                                    api({
                                                        url: `core/v4/organizations/session-policy/members/${encodeURIComponent(r.MemberID)}`,
                                                        method: 'delete',
                                                    }).then(loadRules)
                                                )
                                            }
                                        >
                                            {c('vd:Sessions').t`Remove`}
                                        </Button>
                                    </td>
                                </tr>
                            ))}
                        </tbody>
                    </table>
                )}
            </SettingsSectionWide>

            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:Sessions').t`Where someone is signed in`}</h2>
                <SettingsParagraph>
                    {c('vd:Sessions')
                        .t`See each browser and device a person is signed in on, and sign one out, for example a lost phone. To sign someone out everywhere, use Users and addresses.`}
                </SettingsParagraph>
                <label className="flex flex-column mb-4" style={{ maxWidth: '24rem' }}>
                    <span className="text-semibold mb-1">{c('vd:Sessions').t`Person`}</span>
                    <select
                        className="field"
                        value={viewMember}
                        onChange={(e) => loadSignIns(e.target.value)}
                        data-testid="sessions-view-member"
                    >
                        <option value="">{c('vd:Sessions').t`Choose a person`}</option>
                        {members.map((m) => (
                            <option key={m.ID} value={m.ID}>
                                {memberName(m)}
                            </option>
                        ))}
                    </select>
                </label>
                {viewMember && !signIns && <CircleLoader />}
                {signIns && signIns.length === 0 && (
                    <SettingsParagraph>{c('vd:Sessions').t`Not signed in anywhere.`}</SettingsParagraph>
                )}
                {signIns && signIns.length > 0 && (
                    <table className="simple-table" data-testid="sessions-sign-ins">
                        <thead>
                            <tr>
                                <th scope="col">{c('vd:Sessions').t`Browser or device`}</th>
                                <th scope="col">{c('vd:Sessions').t`Signed in`}</th>
                                <th scope="col">{c('vd:Sessions').t`Last used`}</th>
                                <th scope="col" className="text-right">
                                    <span className="sr-only">{c('vd:Sessions').t`Actions`}</span>
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {signIns.map((s) => (
                                <tr key={s.ID}>
                                    <td>
                                        <span className="block">
                                            {s.Kind === 'Browser' ? c('vd:Sessions').t`Browser` : c('vd:Sessions').t`Device`}
                                            {s.DeviceName ? ` · ${s.DeviceName}` : ''}
                                        </span>
                                        {s.ClientName && <span className="block color-weak text-sm">{s.ClientName}</span>}
                                        {s.Held === 1 && (
                                            <Badge type="warning">{c('vd:Sessions').t`Waiting: at the limit`}</Badge>
                                        )}
                                        {s.Waiting === 1 && (
                                            <Badge type="warning">{c('vd:Sessions').t`Not signed in yet: waiting for the second factor`}</Badge>
                                        )}
                                        {s.ByAdmin === 1 && (
                                            <Badge type="info">{c('vd:Sessions').t`Opened by an administrator`}</Badge>
                                        )}
                                    </td>
                                    <td>{when(s.CreateTime)}</td>
                                    <td>{when(s.LastUsedTime)}</td>
                                    <td className="text-right">
                                        {!s.Current && (
                                            <Button size="small" shape="outline" onClick={() => signOut(s)}>
                                                {c('vd:Sessions').t`Sign out`}
                                            </Button>
                                        )}
                                    </td>
                                </tr>
                            ))}
                        </tbody>
                    </table>
                )}
            </SettingsSectionWide>
            {confirmModal}
        </>
    );
};

export default OrgSessionsPage;
