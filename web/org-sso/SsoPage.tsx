// The Single sign-on page of an organization's settings, as vaultdrive serves it: sign-in
// through the organization's identity provider over OpenID Connect (Keycloak and the like),
// from GET and PUT /core/v4/organizations/sso (internal/server/org_sso.go).
//
// Proton's own page sets up SAML against Proton's servers and verifies domains over DNS, which
// this server does not do, so this file stands in for it (web/scripts/org-sso.mjs). The
// server's operator decides which email domain an organization signs in; the administrators
// see the state here and keep the provider's details.
import type { FormEvent } from 'react';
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
import SettingsLayout from '@proton/components/containers/account/SettingsLayout';
import SettingsLayoutLeft from '@proton/components/containers/account/SettingsLayoutLeft';
import SettingsLayoutRight from '@proton/components/containers/account/SettingsLayoutRight';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import SettingsSectionWide from '@proton/components/containers/account/SettingsSectionWide';
import useLoading from '@proton/hooks/useLoading';
import type { APP_NAMES } from '@proton/shared/lib/constants';

type Provider = { Domain: string; Issuer: string; ClientID: string; Enabled: boolean; Required: boolean; Members: number };
type Status = { SSO: Provider | null; Ready: boolean; CallbackURL: string; CallbackPath: string };

const Row = ({ label, children }: { label: string; children: React.ReactNode }) => (
    <SettingsLayout>
        <SettingsLayoutLeft>
            <span className="text-semibold">{label}</span>
        </SettingsLayoutLeft>
        <SettingsLayoutRight className="pt-2">{children}</SettingsLayoutRight>
    </SettingsLayout>
);

// A value to paste into the identity provider, with a button that copies it.
const Copyable = ({ value, testId }: { value: string; testId: string }) => {
    const { createNotification } = useNotifications();
    return (
        <div className="flex flex-nowrap items-start gap-2">
            <code className="user-select text-break flex-1 min-w-0" data-testid={testId}>
                {value}
            </code>
            <Button
                size="small"
                shape="outline"
                className="shrink-0"
                onClick={() =>
                    void navigator.clipboard
                        ?.writeText(value)
                        .then(() => createNotification({ text: c('vd:OrgSSO').t`Copied` }))
                }
            >
                {c('vd:OrgSSO').t`Copy`}
            </Button>
        </div>
    );
};

const OnOff = ({ on, testId }: { on: boolean; testId: string }) => (
    <Badge type={on ? 'success' : 'light'} className="" data-testid={testId}>
        {on ? c('vd:OrgSSO').t`On` : c('vd:OrgSSO').t`Off`}
    </Badge>
);

interface ScimStatus {
    State: 0 | 1;
    SCIMBaseURL: string;
    Users: number;
}

// Who lets a single sign-on member's new browser open their files
// (GET/PUT /core/v4/organizations/device-approval, internal/server/org_device_approval.go).
// With administrator approval off, only the member's own signed-in browsers or their backup
// password can, so whoever controls the identity provider cannot approve their own browser.
const DeviceApprovalSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [on, setOn] = useState<boolean>();
    const [busy, withBusy] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    useEffect(() => {
        void api<{ AdminApproval: number }>({ url: 'core/v4/organizations/device-approval', method: 'get' }).then(
            (r) => setOn(r.AdminApproval === 1),
            () => undefined
        );
    }, []);

    if (on === undefined) {
        return null;
    }
    const save = (next: boolean) =>
        withBusy(
            api<{ AdminApproval: number }>({
                url: 'core/v4/organizations/device-approval',
                method: 'put',
                data: { AdminApproval: next ? 1 : 0 },
            }).then((r) => {
                setOn(r.AdminApproval === 1);
                createNotification({
                    text: next
                        ? c('vd:OrgSSO').t`Administrators can approve members' new devices`
                        : c('vd:OrgSSO').t`Only members themselves can approve their new devices`,
                });
            })
        ).catch(() => undefined);

    return (
        <>
            {confirmModal}
            <h3 className="text-bold text-lg mt-8 mb-2">{c('vd:OrgSSO').t`New devices`}</h3>
            <SettingsParagraph>
                {c('vd:OrgSSO')
                    .t`A member who signs in on a new browser needs it approved before it can open their files: by one of their own signed-in browsers, their backup password, or an administrator who holds the organization key. Turn off administrator approval so that whoever controls your identity provider cannot let their own browser into a member's files. Members who lose every device and their backup password then cannot get their files back.`}
            </SettingsParagraph>
            <Row label={c('vd:OrgSSO').t`Administrators can approve`}>
                <div className="flex items-center gap-2">
                    <Toggle
                        id="vd-device-approval"
                        checked={on}
                        loading={busy}
                        onChange={(e) => {
                            const next = e.target.checked;
                            if (next) {
                                void save(true);
                                return;
                            }
                            showConfirm({
                                title: c('vd:OrgSSO').t`Turn off administrator approval?`,
                                canUndo: true,
                                message: c('vd:OrgSSO')
                                    .t`Devices waiting for an administrator go back to waiting for the member. A member who has no other signed-in browser and forgot their backup password will not be able to open their files.`,
                                submitText: c('vd:OrgSSO').t`Turn off`,
                                actionType: 'danger',
                                onSubmit: () => save(false),
                            });
                        }}
                    />
                    <label htmlFor="vd-device-approval">
                        <OnOff on={on} testId="vd-device-approval-status" />
                    </label>
                </div>
                <div className="color-weak text-sm mt-1">
                    {c('vd:OrgSSO')
                        .t`Only an Owner chosen here (not one made by a group in your identity provider) can change this. Turning it back on needs the organization key.`}
                </div>
            </Row>
        </>
    );
};

// User provisioning (SCIM): the identity provider tells the server who the organization's
// users are. The token is made here, in the browser, and shown once; the server keeps a hash.
const ScimSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [scim, setScim] = useState<ScimStatus>();
    const [token, setToken] = useState('');
    const [working, withWorking] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    useEffect(() => {
        const ac = new AbortController();
        void api<ScimStatus>({ url: 'core/v4/organizations/scim', method: 'get', signal: ac.signal })
            .then(setScim)
            .catch(() => undefined);
        return () => ac.abort();
    }, []);

    if (!scim) {
        return null;
    }

    const generate = async () => {
        const bytes = crypto.getRandomValues(new Uint8Array(32));
        const Password = btoa(String.fromCharCode(...bytes))
            .replace(/\+/g, '-')
            .replace(/\//g, '_')
            .replace(/=+$/, '');
        setScim(
            await api<ScimStatus>(
                scim.State
                    ? { url: 'core/v4/organizations/scim', method: 'put', data: { State: 1, Password } }
                    : { url: 'core/v4/organizations/scim', method: 'post', data: { Password } }
            )
        );
        setToken(Password);
        createNotification({ text: c('vd:OrgSSO').t`User provisioning is on` });
    };

    const turnOff = async () => {
        setScim(await api<ScimStatus>({ url: 'core/v4/organizations/scim', method: 'put', data: { State: 0 } }));
        setToken('');
        createNotification({ text: c('vd:OrgSSO').t`User provisioning is off` });
    };

    return (
        <div className="mt-8" data-testid="org-scim">
            {confirmModal}
            <h3 className="text-bold text-rg mb-2">{c('vd:OrgSSO').t`User provisioning (SCIM)`}</h3>
            <SettingsParagraph>
                {c('vd:OrgSSO')
                    .t`Let your identity provider manage who has an account. While this is on, only people your provider has assigned get an account when they first sign in, and deactivating someone there ends their access here at once. Their files are kept until an administrator deletes the user.`}
            </SettingsParagraph>
            <Row label={c('vd:OrgSSO').t`Status`}>
                <OnOff on={!!scim.State} testId="org-scim-status" />
            </Row>
            {!!scim.State && (
                <>
                    <Row label={c('vd:OrgSSO').t`SCIM base URL`}>
                        <Copyable value={scim.SCIMBaseURL} testId="org-scim-url" />
                    </Row>
                    <Row label={c('vd:OrgSSO').t`SCIM token`}>
                        {token ? (
                            <>
                                <Copyable value={token} testId="org-scim-token" />
                                <div className="color-weak text-sm">
                                    {c('vd:OrgSSO')
                                        .t`Copy the token into your identity provider now. It is not shown again.`}
                                </div>
                            </>
                        ) : (
                            <span className="color-weak" data-testid="org-scim-token-hidden">
                                {c('vd:OrgSSO')
                                    .t`The token is hidden. If you lost it, make a new one and update your identity provider.`}
                            </span>
                        )}
                    </Row>
                    <Row label={c('vd:OrgSSO').t`People in the directory`}>
                        <span data-testid="org-scim-users">{scim.Users}</span>
                    </Row>
                </>
            )}
            <Row label="">
                <div className="flex gap-2">
                    <Button
                        color="norm"
                        shape={scim.State ? 'outline' : 'solid'}
                        loading={working}
                        onClick={() =>
                            scim.State
                                ? showConfirm({
                                      title: c('vd:OrgSSO').t`Make a new token`,
                                      message: c('vd:OrgSSO')
                                          .t`The current token stops working at once. Provisioning pauses until you paste the new token into your identity provider.`,
                                      submitText: c('vd:OrgSSO').t`Make a new token`,
                                      actionType: 'danger',
                                      onSubmit: () => withWorking(generate()).catch(() => undefined),
                                  })
                                : void withWorking(generate()).catch(() => undefined)
                        }
                        data-testid="org-scim-generate"
                    >
                        {scim.State ? c('vd:OrgSSO').t`Make a new token` : c('vd:OrgSSO').t`Turn on provisioning`}
                    </Button>
                    {!!scim.State && (
                        <Button
                            color="danger"
                            shape="outline"
                            disabled={working}
                            onClick={() =>
                                showConfirm({
                                    title: c('vd:OrgSSO').t`Turn off provisioning`,
                                    message: c('vd:OrgSSO')
                                        .t`Your identity provider can no longer add or deactivate people here. Accounts stay as they are, and you can turn it on again with a new token.`,
                                    submitText: c('vd:OrgSSO').t`Turn off`,
                                    actionType: 'danger',
                                    canUndo: true,
                                    onSubmit: () => withWorking(turnOff()).catch(() => undefined),
                                })
                            }
                            data-testid="org-scim-off"
                        >
                            {c('vd:OrgSSO').t`Turn off provisioning`}
                        </Button>
                    )}
                </div>
            </Row>
        </div>
    );
};

const SsoPage = (_: { app: APP_NAMES }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [status, setStatus] = useState<Status>();
    const [issuer, setIssuer] = useState('');
    const [clientID, setClientID] = useState('');
    const [secret, setSecret] = useState('');
    const [saving, withSaving] = useLoading();
    const [toggling, withToggling] = useLoading();
    const [requiring, withRequiring] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    const show = (next: Status) => {
        setStatus(next);
        setIssuer(next.SSO?.Issuer ?? '');
        setClientID(next.SSO?.ClientID ?? '');
        setSecret('');
    };

    useEffect(() => {
        const ac = new AbortController();
        void api<Status>({ url: 'core/v4/organizations/sso', method: 'get', signal: ac.signal })
            .then(show)
            .catch(() => undefined);
        return () => ac.abort();
    }, []);

    if (!status) {
        return (
            <SettingsSectionWide>
                <CircleLoader />
            </SettingsSectionWide>
        );
    }

    const sso = status.SSO;
    const callback = status.CallbackURL || `${window.location.origin}${status.CallbackPath}`;

    if (!sso) {
        return (
            <SettingsSectionWide>
                <SettingsParagraph data-testid="org-sso-none">
                    {c('vd:OrgSSO')
                        .t`Single sign-on is not set up for your organization. With it, people sign in with your company's own identity provider, such as Keycloak, instead of a password here. Ask the operator of this server to set your organization's email domain; after that you can manage the provider's details on this page.`}
                </SettingsParagraph>
            </SettingsSectionWide>
        );
    }

    const put = (data: { Issuer: string; ClientID: string; ClientSecret: string; Enabled?: boolean; Required?: boolean }) =>
        api<Status>({ url: 'core/v4/organizations/sso', method: 'put', data });

    const save = async (e: FormEvent) => {
        e.preventDefault();
        show(await put({ Issuer: issuer.trim(), ClientID: clientID.trim(), ClientSecret: secret }));
        createNotification({ text: c('vd:OrgSSO').t`Single sign-on settings saved` });
    };

    const toggle = async (Enabled: boolean) => {
        show(await put({ Issuer: sso.Issuer, ClientID: sso.ClientID, ClientSecret: '', Enabled }));
        createNotification({
            text: Enabled ? c('vd:OrgSSO').t`Single sign-on is on` : c('vd:OrgSSO').t`Single sign-on is off`,
        });
    };

    const require = async (Required: boolean) => {
        show(await put({ Issuer: sso.Issuer, ClientID: sso.ClientID, ClientSecret: '', Required }));
        createNotification({
            text: Required
                ? c('vd:OrgSSO').t`Single sign-on is now required`
                : c('vd:OrgSSO').t`Single sign-on is no longer required`,
        });
    };

    const domain = <strong key="domain">{sso.Domain}</strong>;

    return (
        <SettingsSectionWide>
            {confirmModal}
            <SettingsParagraph>
                {c('vd:OrgSSO')
                    .jt`People whose email address ends in @${domain} sign in with your organization's identity provider. Their accounts are created the first time they sign in.`}
            </SettingsParagraph>
            {!status.Ready && (
                <SettingsParagraph className="color-danger" data-testid="org-sso-not-ready">
                    {c('vd:OrgSSO')
                        .t`Your organization has no key yet, so new people cannot be added when they sign in. Activate multi-user support under Users and addresses first.`}
                </SettingsParagraph>
            )}
            <Row label={c('vd:OrgSSO').t`Status`}>
                <div className="flex items-center gap-2">
                    <Toggle
                        id="org-sso-enabled"
                        checked={sso.Enabled}
                        loading={toggling}
                        onChange={(e) => void withToggling(toggle(e.target.checked)).catch(() => undefined)}
                    />
                    <label htmlFor="org-sso-enabled">
                        <OnOff on={sso.Enabled} testId="org-sso-status" />
                    </label>
                </div>
            </Row>
            <Row label={c('vd:OrgSSO').t`Require single sign-on`}>
                <div className="flex items-center gap-2">
                    <Toggle
                        id="org-sso-required"
                        checked={sso.Required}
                        loading={requiring}
                        onChange={(e) => {
                            const on = e.target.checked;
                            if (!on) {
                                void withRequiring(require(false)).catch(() => undefined);
                                return;
                            }
                            showConfirm({
                                title: c('vd:OrgSSO').t`Require single sign-on`,
                                message: c('vd:OrgSSO')
                                    .t`Everyone on this domain will have to sign in through your identity provider from their next sign-in. Someone who has been moved cannot go back to signing in with a password. Check that your identity provider works for everyone first.`,
                                submitText: c('vd:OrgSSO').t`Require`,
                                actionType: 'danger',
                                onSubmit: () => withRequiring(require(true)).catch(() => undefined),
                            });
                        }}
                    />
                    <label htmlFor="org-sso-required">
                        <OnOff on={sso.Required} testId="org-sso-required-status" />
                    </label>
                </div>
                <div className="color-weak text-sm mt-1">
                    {c('vd:OrgSSO')
                        .t`When on, people in your organization with an address on this domain can no longer sign in with a password: at their next sign-in they go through your identity provider, and their old password becomes the backup password that opens their files on a new device. This cannot be undone for someone who has been moved. The organization's owner keeps a password.`}
                </div>
            </Row>
            <Row label={c('vd:OrgSSO').t`Email domain`}>
                <span data-testid="org-sso-domain">{sso.Domain}</span>
                <div className="color-weak text-sm">{c('vd:OrgSSO').t`Set by the operator of this server.`}</div>
            </Row>
            <Row label={c('vd:OrgSSO').t`People who signed in`}>
                <span data-testid="org-sso-members">{sso.Members}</span>
            </Row>
            <Row label={c('vd:OrgSSO').t`Redirect URI`}>
                <Copyable value={callback} testId="org-sso-callback" />
                <div className="color-weak text-sm">
                    {c('vd:OrgSSO').t`Enter this as the valid redirect URI of the client in your identity provider.`}
                </div>
            </Row>
            <form onSubmit={(e) => void withSaving(save(e)).catch(() => undefined)}>
                <Row label={c('vd:OrgSSO').t`Issuer`}>
                    <InputFieldTwo
                        id="org-sso-issuer"
                        value={issuer}
                        onValue={setIssuer}
                        placeholder="https://keycloak.example.com/realms/acme"
                        assistiveText={c('vd:OrgSSO').t`The OpenID Connect issuer URL of your identity provider.`}
                        required
                    />
                </Row>
                <Row label={c('vd:OrgSSO').t`Client ID`}>
                    <InputFieldTwo id="org-sso-client" value={clientID} onValue={setClientID} required />
                </Row>
                <Row label={c('vd:OrgSSO').t`Client secret`}>
                    <InputFieldTwo
                        id="org-sso-secret"
                        type="password"
                        autoComplete="new-password"
                        value={secret}
                        onValue={setSecret}
                        assistiveText={c('vd:OrgSSO').t`Leave empty to keep the current secret.`}
                    />
                </Row>
                <Row label="">
                    <Button type="submit" color="norm" loading={saving} data-testid="org-sso-save">
                        {c('vd:OrgSSO').t`Save`}
                    </Button>
                </Row>
            </form>
            <DeviceApprovalSection />
            <ScimSection />
        </SettingsSectionWide>
    );
};

export default SsoPage;
