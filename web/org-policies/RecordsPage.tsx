// The "Records and reports" page of an organization's settings (web/scripts/org-policies.mjs,
// docs/org-policies.md):
//   how long the audit log is kept   PUT /core/v4/organizations/settings/audit-retention
//   legal holds                      GET/POST /core/v4/organizations/legal-holds, DELETE .../{id}
//   the audit log's check and export GET /account/organization/events/integrity,
//                                    GET /account/organization/events/export/organization?Format=jsonl
//   members and sharing reports      GET /core/v4/organizations/reports/{members,sharing}/export
// The server checks who may do what (internal/server/retention.go, org_holds.go, audit_verify.go,
// org_reports.go) and asks for the password where it should; this page shows and sends.
import { useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { useMembers } from '@proton/account/members/hooks';
import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { Badge } from '@proton/components/components/badge/Badge';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import Radio from '@proton/components/components/input/Radio';
import { InputField as InputFieldTwo } from '@proton/components/components/v2/field/InputField';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import SettingsSectionWide from '@proton/components/containers/account/SettingsSectionWide';
import useLoading from '@proton/hooks/useLoading';
import type { APP_NAMES } from '@proton/shared/lib/constants';

import { Hint, Row, date, dateTime, downloadFrom, today } from './OrgPolicyParts';

type Hold = {
    ID: string;
    Name: string;
    Scope: 'organization' | 'member';
    MemberID: string | null;
    CreateTime: number;
    Active: boolean;
    ReleaseTime: number | null;
};

type Integrity = {
    Intact: boolean;
    Events: number;
    LegacyEvents: number;
    CheckedAt: number;
    Problems: string[] | null;
    Notes: string[] | null;
    Unsigned: number;
};

const Heading = ({ children }: { children: string }) => <h2 className="text-bold text-xl mb-2">{children}</h2>;

const RetentionSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [current, setCurrent] = useState<{ days: number; server: number }>();
    const [mode, setMode] = useState<'server' | 'forever' | 'days'>('server');
    const [days, setDays] = useState('');
    const [busy, withBusy] = useLoading();

    const apply = (s: { AuditRetentionDays: number; ServerAuditRetentionDays: number }) => {
        setCurrent({ days: s.AuditRetentionDays, server: s.ServerAuditRetentionDays });
        setMode(s.AuditRetentionDays === 0 ? 'server' : s.AuditRetentionDays < 0 ? 'forever' : 'days');
        setDays(String(s.AuditRetentionDays > 0 ? s.AuditRetentionDays : 365));
    };
    useEffect(() => {
        void api<{ AuditRetentionDays: number; ServerAuditRetentionDays: number }>({
            url: 'core/v4/organizations/settings',
            method: 'get',
        }).then(apply, () => undefined);
    }, []);

    if (!current) {
        return <CircleLoader />;
    }
    const n = Number(days);
    const valid = mode !== 'days' || (Number.isInteger(n) && n >= 90 && n <= 36500);
    const wanted = mode === 'server' ? 0 : mode === 'forever' ? -1 : n;
    const server = current.server;

    const save = () =>
        withBusy(
            api<{ AuditRetentionDays: number; ServerAuditRetentionDays: number }>({
                url: 'core/v4/organizations/settings/audit-retention',
                method: 'put',
                data: { Days: wanted },
            }).then((s) => {
                apply(s);
                createNotification({ text: c('vd:OrgPolicies').t`Audit log retention saved` });
            })
        ).catch(() => undefined);

    return (
        <SettingsSectionWide>
            <Heading>{c('vd:OrgPolicies').t`Audit log retention`}</Heading>
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`How long the audit log is kept. Files are never deleted by time: they stay until people delete them. While any legal hold is active, the whole audit log is kept.`}
            </SettingsParagraph>
            <div className="flex flex-column gap-2 mb-4" data-testid="vd-retention">
                <Radio id="vd-retention-server" name="vd-retention" checked={mode === 'server'} onChange={() => setMode('server')}>
                    {server < 0
                        ? c('vd:OrgPolicies').t`The server's: forever`
                        : c('vd:OrgPolicies').t`The server's: ${server} days`}
                </Radio>
                <Radio id="vd-retention-forever" name="vd-retention" checked={mode === 'forever'} onChange={() => setMode('forever')}>
                    {c('vd:OrgPolicies').t`Keep forever`}
                </Radio>
                <Radio id="vd-retention-days" name="vd-retention" checked={mode === 'days'} onChange={() => setMode('days')}>
                    {c('vd:OrgPolicies').t`A number of days`}
                </Radio>
                {mode === 'days' && (
                    <InputFieldTwo
                        id="vd-retention-days-input"
                        type="number"
                        min={90}
                        max={36500}
                        value={days}
                        onValue={setDays}
                        label={c('vd:OrgPolicies').t`Days, from 90 to 36,500`}
                        error={valid ? undefined : c('vd:OrgPolicies').t`Enter a number of days from 90 to 36,500`}
                    />
                )}
            </div>
            <Button
                color="norm"
                disabled={!valid || wanted === current.days}
                loading={busy}
                onClick={() => void save()}
                data-testid="vd-retention-save"
            >
                {c('vd:OrgPolicies').t`Save`}
            </Button>
            <Hint>
                {c('vd:OrgPolicies')
                    .t`Keeping it for less time than now asks for your password: the next clean-up removes the older events, and that is recorded too.`}
            </Hint>
        </SettingsSectionWide>
    );
};

const HoldsSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [members = []] = useMembers();
    const [holds, setHolds] = useState<Hold[]>();
    const [name, setName] = useState('');
    const [who, setWho] = useState('');
    const [busy, withBusy] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    const load = () =>
        api<{ LegalHolds: Hold[] }>({ url: 'core/v4/organizations/legal-holds', method: 'get' }).then(
            (r) => setHolds(r.LegalHolds),
            () => setHolds([])
        );
    useEffect(() => {
        void load();
    }, []);

    if (!holds) {
        return <CircleLoader />;
    }
    const memberName = (id: string | null) => {
        const m = members.find((x) => x.ID === id);
        return m ? m.Name || m.Addresses?.[0]?.Email || '' : c('vd:OrgPolicies').t`A former member`;
    };
    const joined = members.filter((m) => m.State === 1);

    const place = () =>
        withBusy(
            api({
                url: 'core/v4/organizations/legal-holds',
                method: 'post',
                data: { Name: name.trim(), MemberID: who || null },
            }).then(async () => {
                setName('');
                setWho('');
                createNotification({ text: c('vd:OrgPolicies').t`Legal hold placed` });
                await load();
            })
        ).catch(() => undefined);

    const release = (h: Hold) => {
        const holdName = h.Name;
        showConfirm({
            title: c('vd:OrgPolicies').t`Release legal hold`,
            message: c('vd:OrgPolicies')
                .t`Files covered by "${holdName}" can be deleted for good again, unless another hold covers them. The hold stays in the list as released. You will be asked for your password.`,
            submitText: c('vd:OrgPolicies').t`Release`,
            actionType: 'danger',
            onSubmit: () =>
                withBusy(
                    api({ url: `core/v4/organizations/legal-holds/${h.ID}`, method: 'delete' }).then(async () => {
                        createNotification({ text: c('vd:OrgPolicies').t`Legal hold released` });
                        await load();
                    })
                ).catch(() => undefined),
        });
    };

    const active = holds.filter((h) => h.Active).length;

    return (
        <SettingsSectionWide>
            {confirmModal}
            <Heading>{c('vd:OrgPolicies').t`Legal holds`}</Heading>
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`A legal hold stops files from being deleted for good, for example during an investigation. Moving to the trash and restoring still work. A held member cannot be removed, leave the organization, or delete their account. A hold does not let administrators read the files: they stay encrypted, and only the people they are shared with can open them.`}
            </SettingsParagraph>
            <form
                className="flex gap-2 items-end mb-4 flex-wrap"
                onSubmit={(e) => {
                    e.preventDefault();
                    void place();
                }}
            >
                <InputFieldTwo
                    id="vd-hold-name"
                    label={c('vd:OrgPolicies').t`Name`}
                    placeholder={c('vd:OrgPolicies').t`Case 2027-014`}
                    maxLength={200}
                    value={name}
                    onValue={setName}
                />
                <div className="flex flex-column">
                    <label className="text-semibold mb-1" htmlFor="vd-hold-scope">
                        {c('vd:OrgPolicies').t`Covers`}
                    </label>
                    <select
                        id="vd-hold-scope"
                        className="field"
                        value={who}
                        onChange={(e) => setWho(e.target.value)}
                        data-testid="vd-hold-scope"
                    >
                        <option value="">{c('vd:OrgPolicies').t`The whole organization`}</option>
                        {joined.map((m) => (
                            <option key={m.ID} value={m.ID}>
                                {m.Name || m.Addresses?.[0]?.Email}
                            </option>
                        ))}
                    </select>
                </div>
                <Button type="submit" color="norm" disabled={!name.trim()} loading={busy} data-testid="vd-hold-place">
                    {c('vd:OrgPolicies').t`Place hold`}
                </Button>
            </form>
            <Hint>{c('vd:OrgPolicies').t`Only an Owner can place and release a hold. Up to 100 can be active at once.`}</Hint>
            {holds.length === 0 ? (
                <SettingsParagraph className="mt-4" data-testid="vd-holds-none">
                    {c('vd:OrgPolicies').t`No legal holds.`}
                </SettingsParagraph>
            ) : (
                <>
                    <SettingsParagraph className="mt-4">
                        {c('vd:OrgPolicies').ngettext(msgid`${active} active hold`, `${active} active holds`, active)}
                    </SettingsParagraph>
                    <table className="simple-table" data-testid="vd-holds">
                        <thead>
                            <tr>
                                <th scope="col">{c('vd:OrgPolicies').t`Name`}</th>
                                <th scope="col">{c('vd:OrgPolicies').t`Covers`}</th>
                                <th scope="col">{c('vd:OrgPolicies').t`Status`}</th>
                                <th scope="col" className="text-right">
                                    <span className="sr-only">{c('vd:OrgPolicies').t`Actions`}</span>
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {holds.map((h) => {
                                const placed = date(h.CreateTime);
                                const released = date(h.ReleaseTime || 0);
                                return (
                                    <tr key={h.ID}>
                                        <td>{h.Name}</td>
                                        <td>
                                            {h.Scope === 'organization'
                                                ? c('vd:OrgPolicies').t`The whole organization`
                                                : memberName(h.MemberID)}
                                        </td>
                                        <td>
                                            {h.Active ? (
                                                <Badge type="warning">{c('vd:OrgPolicies').t`Active since ${placed}`}</Badge>
                                            ) : (
                                                <Badge type="light">{c('vd:OrgPolicies').t`Released ${released}`}</Badge>
                                            )}
                                        </td>
                                        <td className="text-right">
                                            {h.Active && (
                                                <Button size="small" shape="outline" onClick={() => release(h)}>
                                                    {c('vd:OrgPolicies').t`Release`}
                                                </Button>
                                            )}
                                        </td>
                                    </tr>
                                );
                            })}
                        </tbody>
                    </table>
                </>
            )}
        </SettingsSectionWide>
    );
};

const AuditSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [result, setResult] = useState<Integrity>();
    const [checking, withChecking] = useLoading();
    const [exporting, withExporting] = useLoading();

    const check = () =>
        withChecking(
            api<{ Integrity: Integrity }>({ url: 'account/organization/events/integrity', method: 'get' }).then((r) =>
                setResult(r.Integrity)
            )
        ).catch(() => undefined);

    const exportJSON = () =>
        withExporting(
            downloadFrom(
                api,
                'account/organization/events/export/organization?Format=jsonl',
                `audit-log-${today()}.jsonl`
            ).then(() => createNotification({ text: c('vd:OrgPolicies').t`Audit log downloaded` }))
        ).catch(() => undefined);

    const events = result?.Events ?? 0;
    const when = result ? dateTime(result.CheckedAt) : '';

    return (
        <SettingsSectionWide>
            <Heading>{c('vd:OrgPolicies').t`Audit log integrity`}</Heading>
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`Every event is sealed into a chain of hashes that the server signs, so an event that was changed, removed or put out of order shows up. Check the whole chain here, or download it, with its signed head, to keep in your own log store and check it there. To browse and filter events, or download them as a spreadsheet, use the Activity monitor.`}
            </SettingsParagraph>
            <div className="flex gap-2 mb-4">
                <Button color="norm" loading={checking} onClick={() => void check()} data-testid="vd-audit-check">
                    {c('vd:OrgPolicies').t`Check the audit log`}
                </Button>
                <Button shape="outline" loading={exporting} onClick={() => void exportJSON()} data-testid="vd-audit-export">
                    {c('vd:OrgPolicies').t`Download for your log store (JSON lines)`}
                </Button>
            </div>
            {result && (
                <div data-testid="vd-audit-result">
                    <Row label={c('vd:OrgPolicies').t`Result`}>
                        {result.Intact ? (
                            <Badge type="success">{c('vd:OrgPolicies').t`Intact`}</Badge>
                        ) : (
                            <Badge type="error">{c('vd:OrgPolicies').t`Problems found`}</Badge>
                        )}
                        <Hint>
                            {c('vd:OrgPolicies').ngettext(
                                msgid`${events} event checked on ${when}`,
                                `${events} events checked on ${when}`,
                                events
                            )}
                        </Hint>
                    </Row>
                    {!!result.Problems?.length && (
                        <Row label={c('vd:OrgPolicies').t`Problems`}>
                            <ul className="m-0" dir="ltr">
                                {result.Problems.map((p) => (
                                    <li key={p}>{p}</li>
                                ))}
                            </ul>
                            <Hint>{c('vd:OrgPolicies').t`Tell your server operator and keep a download of the log as it is now.`}</Hint>
                        </Row>
                    )}
                    {!!result.Notes?.length && (
                        <Row label={c('vd:OrgPolicies').t`Notes`}>
                            <ul className="m-0" dir="ltr">
                                {result.Notes.map((p) => (
                                    <li key={p}>{p}</li>
                                ))}
                            </ul>
                        </Row>
                    )}
                </div>
            )}
        </SettingsSectionWide>
    );
};

const ReportsSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [members, withMembers] = useLoading();
    const [sharing, withSharing] = useLoading();
    const get = (kind: 'members' | 'sharing') =>
        downloadFrom(api, `core/v4/organizations/reports/${kind}/export`, `${kind}-report-${today()}.csv`).then(() =>
            createNotification({ text: c('vd:OrgPolicies').t`Report downloaded` })
        );

    return (
        <SettingsSectionWide>
            <Heading>{c('vd:OrgPolicies').t`Reports`}</Heading>
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`Spreadsheets (CSV) for reviews and audits, up to 50,000 rows each. Items appear as IDs and owners, because their names are encrypted. Every download is recorded in the audit log.`}
            </SettingsParagraph>
            <Row label={c('vd:OrgPolicies').t`Members`}>
                <Button shape="outline" loading={members} onClick={() => void withMembers(get('members')).catch(() => undefined)} data-testid="vd-report-members">
                    {c('vd:OrgPolicies').t`Download members report`}
                </Button>
                <Hint>
                    {c('vd:OrgPolicies')
                        .t`Each member and pending invitation: address, role, storage, last active, sessions, and how they sign in. Owners and User Admins.`}
                </Hint>
            </Row>
            <Row label={c('vd:OrgPolicies').t`Sharing outside`}>
                <Button shape="outline" loading={sharing} onClick={() => void withSharing(get('sharing')).catch(() => undefined)} data-testid="vd-report-sharing">
                    {c('vd:OrgPolicies').t`Download sharing report`}
                </Button>
                <Hint>
                    {c('vd:OrgPolicies')
                        .t`Everything shared outside the organization: public links, email invitations, guests and linked organizations, who shared it and when. Owners and Security Admins.`}
                </Hint>
            </Row>
        </SettingsSectionWide>
    );
};

const RecordsPage = (_: { app: APP_NAMES }) => (
    // PrivateMainSettingsAreaBase does not space its children as Proton's subsections are.
    <div className="flex flex-column gap-12">
        <RetentionSection />
        <HoldsSection />
        <AuditSection />
        <ReportsSection />
    </div>
);

export default RecordsPage;
