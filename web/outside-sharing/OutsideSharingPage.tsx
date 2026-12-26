// The "Outside sharing" page of an organization's settings: how far members may share outside
// the organization, the organizations it is linked with, and its guest accounts. It reads and
// changes them through vaultdrive's own routes (internal/server/org_links.go, guests.go):
//   GET/PUT /core/v4/organizations/sharing-policy (a stricter policy that removes access people
//     outside have now is refused with the counts, and confirmed by sending the total back)
//   PublicLinks in the same route: public links on or off for the whole organization
//   GET/POST /core/v4/organizations/links, POST .../links/accept, DELETE .../links/{id}
//   GET /core/v4/organizations/guests, DELETE .../guests/{id}
// web/scripts/outside-sharing.mjs adds the page to the Account app.
import { useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { Badge } from '@proton/components/components/badge/Badge';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import Radio from '@proton/components/components/input/Radio';
import Toggle from '@proton/components/components/toggle/Toggle';
import ModalTwo from '@proton/components/components/modalTwo/Modal';
import ModalTwoContent from '@proton/components/components/modalTwo/ModalContent';
import ModalTwoFooter from '@proton/components/components/modalTwo/ModalFooter';
import ModalTwoHeader from '@proton/components/components/modalTwo/ModalHeader';
import useModalState from '@proton/components/components/modalTwo/useModalState';
import { InputField as InputFieldTwo } from '@proton/components/components/v2/field/InputField';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import SettingsSectionWide from '@proton/components/containers/account/SettingsSectionWide';
import useLoading from '@proton/hooks/useLoading';
import type { APP_NAMES } from '@proton/shared/lib/constants';

type Link = {
    LinkID: string;
    State: number; // 1 waiting for the other organization, 2 linked
    PeerOrganizationName: string | null;
    RequestedByUs: boolean;
    CreateTime: number;
    ExpireTime: number | null;
};
type Guest = {
    GuestID: string;
    Email: string;
    CreateTime: number;
    Shares: number;
    PendingInvitations: number;
    Activated: number;
};

// What a stricter policy would remove (internal/server/sharing_policy_cut.go).
type Removal = { Members: number; Invitations: number; ExternalInvitations: number; Total: number };

const date = (t: number) => new Date(t * 1000).toLocaleDateString();

const OutsideSharingPage = (_: { app: APP_NAMES }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [policy, setPolicy] = useState<number>();
    const [publicLinks, setPublicLinks] = useState<boolean>();
    const [linksBusy, withLinksBusy] = useLoading();
    const [links, setLinks] = useState<Link[]>([]);
    const [guests, setGuests] = useState<Guest[]>([]);
    const [newCode, setNewCode] = useState('');
    const [code, setCode] = useState('');
    const [busy, withBusy] = useLoading();
    const [pendingPolicy, setPendingPolicy] = useState<{ value: number; removal: Removal }>();
    const [confirmProps, setConfirmOpen, renderConfirm] = useModalState();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    const load = async () => {
        const [p, l, g] = await Promise.all([
            api<{ ExternalSharing: number; PublicLinks: number }>({ url: 'core/v4/organizations/sharing-policy', method: 'get' }),
            api<{ Links: Link[] }>({ url: 'core/v4/organizations/links', method: 'get' }),
            api<{ Guests: Guest[] }>({ url: 'core/v4/organizations/guests', method: 'get' }),
        ]);
        setPolicy(p.ExternalSharing);
        setPublicLinks(p.PublicLinks !== 0);
        setLinks(l.Links);
        setGuests(g.Guests);
    };

    useEffect(() => {
        void load().catch(() => undefined);
    }, []);

    if (policy === undefined) {
        return (
            <SettingsSectionWide>
                <CircleLoader />
            </SettingsSectionWide>
        );
    }

    const choices = [
        { value: 0, label: c('vd:OutsideSharing').t`Guests and linked organizations` },
        { value: 1, label: c('vd:OutsideSharing').t`Linked organizations only` },
        { value: 2, label: c('vd:OutsideSharing').t`Nobody outside the organization` },
    ];

    const savePolicy = (value: number, confirmTotal?: number) =>
        withBusy(
            api<{ Removed: Removal }>({
                url: 'core/v4/organizations/sharing-policy',
                method: 'put',
                data: { ExternalSharing: value, RemoveOutsideAccess: confirmTotal },
                silence: true,
            }).then(
                (res) => {
                    setPolicy(value);
                    setConfirmOpen(false);
                    const n = res.Removed?.Total ?? 0;
                    createNotification({
                        text: n
                            ? c('vd:OutsideSharing').t`Sharing policy saved. Access removed: ${n}`
                            : c('vd:OutsideSharing').t`Sharing policy saved`,
                    });
                },
                (e: { status?: number; data?: { Error?: string; Details?: Removal } }) => {
                    if (e?.status === 409 && e.data?.Details) {
                        // People outside have access this policy no longer allows: say how much goes.
                        setPendingPolicy({ value, removal: e.data.Details });
                        setConfirmOpen(true);
                        return;
                    }
                    createNotification({
                        type: 'error',
                        text: e?.data?.Error || c('vd:OutsideSharing').t`The sharing policy could not be saved`,
                    });
                },
            ),
        );

    const savePublicLinks = (on: boolean) =>
        withLinksBusy(
            api<{ PublicLinks: number }>({
                url: 'core/v4/organizations/sharing-policy',
                method: 'put',
                data: { PublicLinks: on ? 1 : 0 },
            }).then((res) => {
                setPublicLinks(res.PublicLinks !== 0);
                createNotification({
                    text: on
                        ? c('vd:OutsideSharing').t`Public links are allowed again`
                        : c('vd:OutsideSharing').t`Public links are turned off for the organization`,
                });
            })
        ).catch(() => undefined);

    const requestLink = () =>
        withBusy(
            api<{ LinkCode: string }>({ url: 'core/v4/organizations/links', method: 'post' }).then(async (res) => {
                setNewCode(res.LinkCode);
                await load();
            }),
        );

    const acceptLink = () =>
        withBusy(
            api({ url: 'core/v4/organizations/links/accept', method: 'post', data: { LinkCode: code.trim() } }).then(
                async () => {
                    setCode('');
                    createNotification({ text: c('vd:OutsideSharing').t`Organizations linked` });
                    await load();
                },
            ),
        );

    const removeLink = (l: Link) => {
        const name = l.PeerOrganizationName || c('vd:OutsideSharing').t`the other organization`;
        showConfirm({
            title: l.State === 2 ? c('vd:OutsideSharing').t`Unlink organization` : c('vd:OutsideSharing').t`Cancel link code`,
            message:
                l.State === 2
                    ? c('vd:OutsideSharing')
                          .t`Members of both organizations stop finding each other, and new shares with ${name} are refused. What either side shared with the other is taken back.`
                    : c('vd:OutsideSharing').t`The code stops working. You can create a new one at any time.`,
            submitText: l.State === 2 ? c('vd:OutsideSharing').t`Unlink` : c('vd:OutsideSharing').t`Cancel code`,
            actionType: 'danger',
            canUndo: l.State !== 2,
            onSubmit: () => withBusy(api({ url: `core/v4/organizations/links/${l.LinkID}`, method: 'delete' }).then(load)),
        });
    };

    const removeGuest = (g: Guest) => {
        const email = g.Email;
        showConfirm({
            title: c('vd:OutsideSharing').t`Remove guest`,
            message: c('vd:OutsideSharing')
                .t`${email} loses access to everything shared with them and their guest account is deleted. Your members' files are not touched.`,
            submitText: c('vd:OutsideSharing').t`Remove`,
            actionType: 'danger',
            onSubmit: () => withBusy(api({ url: `core/v4/organizations/guests/${g.GuestID}`, method: 'delete' }).then(load)),
        });
    };

    const copyCode = () =>
        void navigator.clipboard?.writeText(newCode).then(() =>
            createNotification({ text: c('vd:OutsideSharing').t`Link code copied` })
        );

    return (
        <>
            {confirmModal}
            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:OutsideSharing').t`Who members can share with`}</h2>
                <SettingsParagraph>
                    {c('vd:OutsideSharing')
                        .t`People outside the organization get a guest account here that can only view what was shared with them. Linked organizations share with each other directly.`}
                </SettingsParagraph>
                <div className="flex flex-column gap-2 mb-8" data-testid="outside-sharing-policy">
                    {choices.map((choice) => (
                        <Radio
                            key={choice.value}
                            id={`external-sharing-${choice.value}`}
                            name="external-sharing"
                            checked={policy === choice.value}
                            disabled={busy}
                            onChange={() => void savePolicy(choice.value)}
                        >
                            {choice.label}
                        </Radio>
                    ))}
                </div>
            </SettingsSectionWide>
            {renderConfirm && pendingPolicy && (
                <ModalTwo size="small" {...confirmProps} data-testid="outside-sharing-confirm">
                    <ModalTwoHeader title={c('vd:OutsideSharing').t`Remove access from people outside?`} />
                    <ModalTwoContent>
                        <p className="mt-0">
                            {c('vd:OutsideSharing')
                                .t`This policy doesn't allow some of the sharing your members have now. Saving it removes:`}
                        </p>
                        <ul className="mb-2">
                            {pendingPolicy.removal.Members > 0 && (
                                <li>{c('vd:OutsideSharing').t`People outside who can open shared items: ${pendingPolicy.removal.Members}`}</li>
                            )}
                            {pendingPolicy.removal.Invitations > 0 && (
                                <li>{c('vd:OutsideSharing').t`Invitations to people outside: ${pendingPolicy.removal.Invitations}`}</li>
                            )}
                            {pendingPolicy.removal.ExternalInvitations > 0 && (
                                <li>{c('vd:OutsideSharing').t`Invitations by email: ${pendingPolicy.removal.ExternalInvitations}`}</li>
                            )}
                        </ul>
                        <p className="mb-0">{c('vd:OutsideSharing').t`They lose access at once. Public links are not affected.`}</p>
                    </ModalTwoContent>
                    <ModalTwoFooter>
                        <Button onClick={() => setConfirmOpen(false)}>{c('vd:OutsideSharing').t`Cancel`}</Button>
                        <Button
                            color="danger"
                            loading={busy}
                            data-testid="outside-sharing-confirm-remove"
                            onClick={() => void savePolicy(pendingPolicy.value, pendingPolicy.removal.Total)}
                        >
                            {c('vd:OutsideSharing').t`Remove and save`}
                        </Button>
                    </ModalTwoFooter>
                </ModalTwo>
            )}

            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:OutsideSharing').t`Public links`}</h2>
                <SettingsParagraph>
                    {c('vd:OutsideSharing')
                        .t`A public link opens a file or folder for anyone who has it, with no account. Turned off, members cannot create new links in Drive or Calendar, and the links they made stop opening until you turn them on again. Nothing is deleted.`}
                </SettingsParagraph>
                <div className="flex items-center gap-2 mb-8">
                    <Toggle
                        id="vd-public-links"
                        checked={!!publicLinks}
                        loading={linksBusy}
                        onChange={(e) => {
                            const on = e.target.checked;
                            if (on) {
                                void savePublicLinks(true);
                                return;
                            }
                            showConfirm({
                                title: c('vd:OutsideSharing').t`Turn off public links?`,
                                canUndo: true,
                                message: c('vd:OutsideSharing')
                                    .t`Every public link your members made stops opening at once, and no new ones can be made. Turning links on again makes the existing ones work as before.`,
                                submitText: c('vd:OutsideSharing').t`Turn off`,
                                actionType: 'danger',
                                onSubmit: () => savePublicLinks(false),
                            });
                        }}
                    />
                    <label htmlFor="vd-public-links" data-testid="vd-public-links-status">
                        {publicLinks
                            ? c('vd:OutsideSharing').t`Members can share public links`
                            : c('vd:OutsideSharing').t`Public links are off`}
                    </label>
                </div>
            </SettingsSectionWide>

            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:OutsideSharing').t`Linked organizations`}</h2>
                <SettingsParagraph>
                    {c('vd:OutsideSharing')
                        .t`To link with another organization, create a link code and give it to their administrator. The link starts when they enter it. Either side can remove it.`}
                </SettingsParagraph>
                <div className="flex gap-2 items-end mb-4">
                    <Button
                        color="norm"
                        loading={busy}
                        onClick={() => void requestLink()}
                        data-testid="outside-sharing-new-code"
                    >
                        {c('vd:OutsideSharing').t`Create link code`}
                    </Button>
                    {newCode && (
                        <>
                            <code className="user-select p-2 bg-weak rounded" data-testid="outside-sharing-code">
                                {newCode}
                            </code>
                            <Button shape="outline" onClick={copyCode}>
                                {c('vd:OutsideSharing').t`Copy`}
                            </Button>
                        </>
                    )}
                </div>
                <div className="flex gap-2 items-end mb-4">
                    <InputFieldTwo
                        label={c('vd:OutsideSharing').t`Link code from another organization`}
                        value={code}
                        onValue={setCode}
                        data-testid="outside-sharing-accept-code"
                    />
                    <Button disabled={!code.trim()} loading={busy} onClick={() => void acceptLink()}>
                        {c('vd:OutsideSharing').t`Link`}
                    </Button>
                </div>
                {links.length === 0 ? (
                    <SettingsParagraph data-testid="outside-sharing-no-links">
                        {c('vd:OutsideSharing').t`Not linked with any organization yet.`}
                    </SettingsParagraph>
                ) : (
                    <table className="simple-table" data-testid="outside-sharing-links">
                        <thead>
                            <tr>
                                <th scope="col">{c('vd:OutsideSharing').t`Organization`}</th>
                                <th scope="col">{c('vd:OutsideSharing').t`Status`}</th>
                                <th scope="col" className="text-right">
                                    <span className="sr-only">{c('vd:OutsideSharing').t`Actions`}</span>
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {links.map((l) => {
                                const expires = date(l.ExpireTime || 0);
                                return (
                                    <tr key={l.LinkID}>
                                        <td>
                                            {l.State === 2
                                                ? l.PeerOrganizationName || c('vd:OutsideSharing').t`Organization`
                                                : c('vd:OutsideSharing').t`Waiting for the other administrator`}
                                        </td>
                                        <td>
                                            {l.State === 2 ? (
                                                <Badge type="success">{c('vd:OutsideSharing').t`Linked`}</Badge>
                                            ) : (
                                                <Badge type="warning">{c('vd:OutsideSharing').t`Code expires ${expires}`}</Badge>
                                            )}
                                        </td>
                                        <td className="text-right">
                                            <Button
                                                size="small"
                                                shape="outline"
                                                onClick={() => removeLink(l)}
                                            >
                                                {l.State === 2
                                                    ? c('vd:OutsideSharing').t`Unlink`
                                                    : c('vd:OutsideSharing').t`Cancel`}
                                            </Button>
                                        </td>
                                    </tr>
                                );
                            })}
                        </tbody>
                    </table>
                )}
            </SettingsSectionWide>

            <SettingsSectionWide>
                <h2 className="text-bold text-xl mb-2">{c('vd:OutsideSharing').t`Guests`}</h2>
                <SettingsParagraph>
                    {c('vd:OutsideSharing')
                        .t`A guest is someone outside the organization a member shared with. Guests can only view what was shared with them.`}
                </SettingsParagraph>
                {guests.length === 0 ? (
                    <SettingsParagraph>{c('vd:OutsideSharing').t`No guests yet.`}</SettingsParagraph>
                ) : (
                    <table className="simple-table" data-testid="outside-sharing-guests">
                        <thead>
                            <tr>
                                <th scope="col">{c('vd:OutsideSharing').t`Email`}</th>
                                <th scope="col">{c('vd:OutsideSharing').t`Access`}</th>
                                <th scope="col" className="text-right">
                                    <span className="sr-only">{c('vd:OutsideSharing').t`Actions`}</span>
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {guests.map((g) => {
                                const since = date(g.CreateTime);
                                const shares = g.Shares;
                                const invitations = g.PendingInvitations;
                                return (
                                    <tr key={g.GuestID}>
                                        <td>{g.Email}</td>
                                        <td>
                                            {c('vd:OutsideSharing').t`Since ${since}`}
                                            {' · '}
                                            {c('vd:OutsideSharing').ngettext(
                                                msgid`${shares} shared item`,
                                                `${shares} shared items`,
                                                shares
                                            )}
                                            {invitations > 0 && (
                                                <>
                                                    {' · '}
                                                    {c('vd:OutsideSharing').ngettext(
                                                        msgid`${invitations} invitation not accepted`,
                                                        `${invitations} invitations not accepted`,
                                                        invitations
                                                    )}
                                                </>
                                            )}
                                            {!g.Activated && (
                                                <>
                                                    {' '}
                                                    <Badge type="light">{c('vd:OutsideSharing').t`Not signed in yet`}</Badge>
                                                </>
                                            )}
                                        </td>
                                        <td className="text-right">
                                            <Button
                                                size="small"
                                                shape="outline"
                                                color="danger"
                                                onClick={() => removeGuest(g)}
                                            >
                                                {c('vd:OutsideSharing').t`Remove`}
                                            </Button>
                                        </td>
                                    </tr>
                                );
                            })}
                        </tbody>
                    </table>
                )}
            </SettingsSectionWide>
        </>
    );
};

export default OutsideSharingPage;
