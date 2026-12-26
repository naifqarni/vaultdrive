// Sections added to the organization's Security page (web/scripts/org-policies.mjs):
//   TwoFactorDeadlineSection: the two-factor grace period and lock-out
//     PUT /core/v4/organizations/require2fa (GracePeriodDays), PUT .../settings (TwoFactorLockout)
//   ResetByCodeSection: password reset by a code sent by email or text message
//     PUT /core/v4/organizations/settings (PasswordResetByCodeDisabled)
//   AllowedNetworksSection: the networks members may reach the organization from
//     GET/PUT /core/v4/organizations/networks
// The server checks every rule again (internal/server/org_2fa_enforce.go, org_networks.go,
// account_reset_email.go); these pages only show and send them. docs/org-policies.md.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useOrganization } from '@proton/account/organization/hooks';
import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import Radio from '@proton/components/components/input/Radio';
import Toggle from '@proton/components/components/toggle/Toggle';
import { InputField as InputFieldTwo } from '@proton/components/components/v2/field/InputField';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import useLoading from '@proton/hooks/useLoading';

import { Hint, OnOff, Row } from './OrgPolicyParts';

type OrgSettings = {
    TwoFactorLockout?: boolean;
    TwoFactorGraceDays?: number;
    ServerTwoFactorGraceDays?: number;
    PasswordResetByCodeDisabled?: boolean;
    VDResetByCodeAvailable?: boolean;
};

const useOrgSettings = () => {
    const api = useApi();
    const [settings, setSettings] = useState<OrgSettings>();
    const load = () =>
        api<OrgSettings>({ url: 'core/v4/organizations/settings', method: 'get' }).then(setSettings, () => undefined);
    useEffect(() => {
        void load();
    }, []);
    return { settings, setSettings, reload: load };
};

export const TwoFactorDeadlineSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [organization] = useOrganization();
    const { settings, setSettings } = useOrgSettings();
    const [own, setOwn] = useState<boolean>();
    const [days, setDays] = useState('');
    const [saving, withSaving] = useLoading();
    const [locking, withLocking] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    useEffect(() => {
        if (settings && own === undefined) {
            const d = settings.TwoFactorGraceDays ?? -1;
            setOwn(d >= 0);
            setDays(String(d >= 0 ? d : (settings.ServerTwoFactorGraceDays ?? 14)));
        }
    }, [settings]);

    if (!settings || own === undefined) {
        return <CircleLoader />;
    }
    const required = organization?.TwoFactorRequired ?? 0;
    const serverDays = settings.ServerTwoFactorGraceDays ?? 14;
    const n = Number(days);
    const valid = !own || (days !== '' && Number.isInteger(n) && n >= 0 && n <= 90);

    const saveGrace = () =>
        withSaving(
            api({
                url: 'core/v4/organizations/require2fa',
                method: 'put',
                data: { Require: required, GracePeriodDays: own ? n : -1 },
            }).then(async () => {
                setSettings(await api<OrgSettings>({ url: 'core/v4/organizations/settings', method: 'get' }));
                createNotification({ text: c('vd:OrgPolicies').t`Grace period saved` });
            })
        ).catch(() => undefined);

    const setLockout = (on: boolean) =>
        withLocking(
            api<OrgSettings>({ url: 'core/v4/organizations/settings', method: 'put', data: { TwoFactorLockout: on } }).then(
                (s) => {
                    setSettings(s);
                    createNotification({
                        text: on
                            ? c('vd:OrgPolicies').t`Members without a second factor are locked out after the grace period`
                            : c('vd:OrgPolicies').t`Members without a second factor can still set one up after the grace period`,
                    });
                }
            )
        ).catch(() => undefined);

    return (
        <>
            {confirmModal}
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`When two-factor authentication is required, members get a grace period to set it up. After it, they can only reach the page that sets it up, or, with lock-out on, nothing at all until an administrator gives them a new grace period.`}
            </SettingsParagraph>
            {required === 0 && (
                <SettingsParagraph className="color-weak" data-testid="vd-2fa-not-required">
                    {c('vd:OrgPolicies').t`Require two-factor authentication above to set a grace period.`}
                </SettingsParagraph>
            )}
            <Row label={c('vd:OrgPolicies').t`Grace period`}>
                <div className="flex flex-column gap-2" data-testid="vd-2fa-grace">
                    <Radio
                        id="vd-2fa-grace-server"
                        name="vd-2fa-grace"
                        checked={!own}
                        disabled={required === 0}
                        onChange={() => setOwn(false)}
                    >
                        {c('vd:OrgPolicies').t`The server's: ${serverDays} days`}
                    </Radio>
                    <Radio
                        id="vd-2fa-grace-own"
                        name="vd-2fa-grace"
                        checked={own}
                        disabled={required === 0}
                        onChange={() => setOwn(true)}
                    >
                        {c('vd:OrgPolicies').t`Our own`}
                    </Radio>
                    {own && (
                        <InputFieldTwo
                            id="vd-2fa-grace-days"
                            type="number"
                            min={0}
                            max={90}
                            value={days}
                            onValue={setDays}
                            disabled={required === 0}
                            label={c('vd:OrgPolicies').t`Days, from 0 to 90`}
                            error={valid ? undefined : c('vd:OrgPolicies').t`Enter a number of days from 0 to 90`}
                        />
                    )}
                    <div>
                        <Button
                            color="norm"
                            disabled={required === 0 || !valid}
                            loading={saving}
                            onClick={() => void saveGrace()}
                            data-testid="vd-2fa-grace-save"
                        >
                            {c('vd:OrgPolicies').t`Save`}
                        </Button>
                    </div>
                </div>
            </Row>
            <Row label={c('vd:OrgPolicies').t`Lock out after the grace period`} htmlFor="vd-2fa-lockout">
                <div className="flex items-center gap-2">
                    <Toggle
                        id="vd-2fa-lockout"
                        checked={!!settings.TwoFactorLockout}
                        loading={locking}
                        onChange={(e) => {
                            const on = e.target.checked;
                            if (!on) {
                                void setLockout(false);
                                return;
                            }
                            showConfirm({
                                title: c('vd:OrgPolicies').t`Lock out members without a second factor?`,
                                canUndo: true,
                                message: c('vd:OrgPolicies')
                                    .t`Once their grace period is over, members who still have no second factor cannot use their account at all, not even to set one up. To let one back in, give them a new grace period on the Users page. You need a second factor on your own account first.`,
                                submitText: c('vd:OrgPolicies').t`Turn on`,
                                actionType: 'danger',
                                onSubmit: () => setLockout(true),
                            });
                        }}
                    />
                    <OnOff on={!!settings.TwoFactorLockout} testId="vd-2fa-lockout-status" />
                </div>
                <Hint>{c('vd:OrgPolicies').t`Only an Owner can change this.`}</Hint>
            </Row>
        </>
    );
};

export const ResetByCodeSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const { settings, setSettings } = useOrgSettings();
    const [busy, withBusy] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    if (!settings) {
        return <CircleLoader />;
    }
    const allowed = settings.PasswordResetByCodeDisabled === false;
    const save = (allow: boolean) =>
        withBusy(
            api<OrgSettings>({
                url: 'core/v4/organizations/settings',
                method: 'put',
                data: { PasswordResetByCodeDisabled: !allow },
            }).then((s) => {
                setSettings(s);
                createNotification({
                    text: allow
                        ? c('vd:OrgPolicies').t`Members can now reset a forgotten password with a code`
                        : c('vd:OrgPolicies').t`Password reset by code is off`,
                });
            })
        ).catch(() => undefined);

    return (
        <>
            {confirmModal}
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`A member who forgot their password can always use their recovery phrase or recovery file. You can also let them reset it with a code sent to their recovery email address or phone. Then whoever controls that mailbox or phone number can take over the account, so it is off unless you turn it on. Files encrypted with the old password stay locked until the member unlocks them with their recovery phrase, recovery file or a recovery contact.`}
            </SettingsParagraph>
            {settings.VDResetByCodeAvailable === false && (
                <SettingsParagraph className="color-weak" data-testid="vd-reset-code-unavailable">
                    {c('vd:OrgPolicies')
                        .t`This server does not send reset codes, so this setting has no effect until your server operator turns them on.`}
                </SettingsParagraph>
            )}
            <Row label={c('vd:OrgPolicies').t`Allow reset by email or text code`} htmlFor="vd-reset-code">
                <div className="flex items-center gap-2">
                    <Toggle
                        id="vd-reset-code"
                        checked={allowed}
                        loading={busy}
                        onChange={(e) => {
                            const allow = e.target.checked;
                            if (!allow) {
                                void save(false);
                                return;
                            }
                            showConfirm({
                                title: c('vd:OrgPolicies').t`Allow password reset by code?`,
                                canUndo: true,
                                message: c('vd:OrgPolicies')
                                    .t`Members can then turn on reset by email or text message in their own settings. Anyone who gets into a member's recovery mailbox or phone could then reset their password. You will be asked for your password.`,
                                submitText: c('vd:OrgPolicies').t`Allow`,
                                actionType: 'danger',
                                onSubmit: () => save(true),
                            });
                        }}
                    />
                    <OnOff on={allowed} testId="vd-reset-code-status" />
                </div>
                <Hint>{c('vd:OrgPolicies').t`Only an Owner can change this. Turning it off stops every code already sent.`}</Hint>
            </Row>
        </>
    );
};

type Network = { CIDR: string; Label: string };
type Networks = { Enabled: number; IncludeGuests: number; Networks: Network[]; YourIP: string; UpdateTime: number };

// covers says whether a network written as CIDR (or a single address) holds ip. A hint only:
// the server decides, and refuses a list that leaves out the address it sees.
const covers = (cidr: string, ip: string) => {
    // An address as a list of bits, 32 for IPv4 and 128 for IPv6.
    const bits = (s: string): number[] | undefined => {
        const out: number[] = [];
        const push = (v: number, n: number) => {
            for (let i = n - 1; i >= 0; i--) {
                out.push((v >> i) & 1);
            }
        };
        if (s.includes(':')) {
            const [head, tail = ''] = s.split('::');
            const h = head ? head.split(':') : [];
            const t = s.includes('::') ? (tail ? tail.split(':') : []) : [];
            const parts = s.includes('::') ? [...h, ...Array(Math.max(0, 8 - h.length - t.length)).fill('0'), ...t] : h;
            if (parts.length !== 8 || parts.some((p) => !/^[0-9a-fA-F]{1,4}$/.test(p))) {
                return undefined;
            }
            parts.forEach((p) => push(parseInt(p, 16), 16));
            return out;
        }
        const o = s.split('.');
        if (o.length !== 4 || o.some((x) => !/^\d{1,3}$/.test(x) || Number(x) > 255)) {
            return undefined;
        }
        o.forEach((x) => push(Number(x), 8));
        return out;
    };
    const [base, prefix] = cidr.trim().split('/');
    const a = bits(base);
    const b = bits(ip);
    if (!a || !b || a.length !== b.length) {
        return false;
    }
    const n = prefix === undefined ? a.length : Number(prefix);
    for (let i = 0; i < n && i < a.length; i++) {
        if (a[i] !== b[i]) {
            return false;
        }
    }
    return true;
};

export const AllowedNetworksSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [state, setState] = useState<Networks>();
    const [list, setList] = useState<Network[]>([]);
    const [enabled, setEnabled] = useState(false);
    const [guests, setGuests] = useState(false);
    const [cidr, setCidr] = useState('');
    const [label, setLabel] = useState('');
    const [saving, withSaving] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    const apply = (n: Networks) => {
        setState(n);
        setList(n.Networks);
        setEnabled(n.Enabled === 1);
        setGuests(n.IncludeGuests === 1);
    };
    useEffect(() => {
        void api<{ Networks: Networks }>({ url: 'core/v4/organizations/networks', method: 'get' }).then(
            (r) => apply(r.Networks),
            () => undefined
        );
    }, []);

    if (!state) {
        return <CircleLoader />;
    }
    const yourIP = state.YourIP;
    const youAreIn = list.some((n) => covers(n.CIDR, yourIP));
    const changed =
        enabled !== (state.Enabled === 1) ||
        guests !== (state.IncludeGuests === 1) ||
        JSON.stringify(list) !== JSON.stringify(state.Networks);

    const add = (value: string, name: string) => {
        const v = value.trim();
        if (!v || list.some((n) => n.CIDR === v)) {
            return;
        }
        setList([...list, { CIDR: v, Label: name.trim() }]);
        setCidr('');
        setLabel('');
    };

    const send = () =>
        withSaving(
            api<{ Networks: Networks }>({
                url: 'core/v4/organizations/networks',
                method: 'put',
                data: { Enabled: enabled ? 1 : 0, IncludeGuests: guests ? 1 : 0, Networks: list },
            }).then((r) => {
                apply(r.Networks);
                createNotification({ text: c('vd:OrgPolicies').t`Allowed networks saved` });
            })
        ).catch(() => undefined);

    const save = () => {
        // Turning the list on, or changing a list that is on, can lock people out: say so first.
        if (!enabled) {
            void send();
            return;
        }
        showConfirm({
            title: c('vd:OrgPolicies').t`Only allow these networks?`,
            canUndo: true,
            message: youAreIn
                ? c('vd:OrgPolicies')
                      .t`Everyone in the organization, you included, will only reach it from these networks. Open sessions elsewhere stop working within seconds. You are on ${yourIP}, which is in the list. If you lose access from every network on it, only your server operator can turn the list off.`
                : c('vd:OrgPolicies')
                      .t`Everyone in the organization, you included, will only reach it from these networks. You are on ${yourIP}, which does not look like it is in the list: the server will refuse the change if it isn't.`,
            submitText: c('vd:OrgPolicies').t`Save and apply`,
            actionType: 'danger',
            onSubmit: () => send(),
        });
    };

    return (
        <>
            {confirmModal}
            <SettingsParagraph>
                {c('vd:OrgPolicies')
                    .t`Limit where your people reach the organization from, for example your office networks and your VPN. It covers every app, file uploads and downloads, and the password step of sign-in, for administrators and the owner too. Public links are not covered: turn them off under Outside sharing if you need to.`}
            </SettingsParagraph>
            <SettingsParagraph data-testid="vd-networks-your-ip">
                {c('vd:OrgPolicies').t`The server sees you on ${yourIP}.`}{' '}
                {!list.some((n) => n.CIDR === yourIP) && (
                    <Button shape="underline" color="norm" size="small" onClick={() => add(yourIP, c('vd:OrgPolicies').t`My address`)}>
                        {c('vd:OrgPolicies').t`Add my address`}
                    </Button>
                )}
            </SettingsParagraph>
            {list.length > 0 && (
                <table className="simple-table mb-4" data-testid="vd-networks-list">
                    <thead>
                        <tr>
                            <th scope="col">{c('vd:OrgPolicies').t`Network`}</th>
                            <th scope="col">{c('vd:OrgPolicies').t`Label`}</th>
                            <th scope="col" className="text-right">
                                <span className="sr-only">{c('vd:OrgPolicies').t`Actions`}</span>
                            </th>
                        </tr>
                    </thead>
                    <tbody>
                        {list.map((n) => (
                            <tr key={n.CIDR}>
                                <td>
                                    <code>{n.CIDR}</code>
                                </td>
                                <td>{n.Label}</td>
                                <td className="text-right">
                                    <Button
                                        size="small"
                                        shape="outline"
                                        onClick={() => setList(list.filter((x) => x.CIDR !== n.CIDR))}
                                    >
                                        {c('vd:OrgPolicies').t`Remove`}
                                    </Button>
                                </td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            )}
            <form
                className="flex gap-2 items-end mb-4"
                onSubmit={(e) => {
                    e.preventDefault();
                    add(cidr, label);
                }}
            >
                <InputFieldTwo
                    id="vd-networks-cidr"
                    label={c('vd:OrgPolicies').t`Address or range`}
                    placeholder="203.0.113.0/24"
                    value={cidr}
                    onValue={setCidr}
                    dir="ltr"
                />
                <InputFieldTwo
                    id="vd-networks-label"
                    label={c('vd:OrgPolicies').t`Label (optional)`}
                    placeholder={c('vd:OrgPolicies').t`Head office`}
                    value={label}
                    onValue={setLabel}
                />
                <Button type="submit" disabled={!cidr.trim()} data-testid="vd-networks-add">
                    {c('vd:OrgPolicies').t`Add`}
                </Button>
            </form>
            <Row label={c('vd:OrgPolicies').t`Only allow these networks`} htmlFor="vd-networks-enabled">
                <div className="flex items-center gap-2">
                    <Toggle id="vd-networks-enabled" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
                    <OnOff on={enabled} testId="vd-networks-status" />
                </div>
                {enabled && list.length > 0 && !youAreIn && (
                    <Hint testId="vd-networks-warning">
                        <span className="color-danger">
                            {c('vd:OrgPolicies')
                                .t`Your address ${yourIP} does not look like it is in the list. Add it, or you would lose access yourself.`}
                        </span>
                    </Hint>
                )}
            </Row>
            <Row label={c('vd:OrgPolicies').t`Include guests`} htmlFor="vd-networks-guests">
                <Toggle id="vd-networks-guests" checked={guests} onChange={(e) => setGuests(e.target.checked)} />
                <Hint>{c('vd:OrgPolicies').t`People outside the organization that members shared with.`}</Hint>
            </Row>
            <Button color="norm" disabled={!changed} loading={saving} onClick={save} data-testid="vd-networks-save">
                {c('vd:OrgPolicies').t`Save`}
            </Button>
        </>
    );
};
