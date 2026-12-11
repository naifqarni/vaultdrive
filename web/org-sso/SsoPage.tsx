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

interface ScimStatus {
    State: 0 | 1;
    SCIMBaseURL: string;
    Users: number;
}

// User provisioning (SCIM): the identity provider tells the server who the organization's
// users are. The token is made here, in the browser, and shown once; the server keeps a hash.
const ScimSection = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [scim, setScim] = useState<ScimStatus>();
    const [token, setToken] = useState('');
    const [working, withWorking] = useLoading();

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
            <h3 className="text-bold text-rg mb-2">{c('vd:OrgSSO').t`User provisioning (SCIM)`}</h3>
            <SettingsParagraph>
                {c('vd:OrgSSO')
                    .t`Let your identity provider manage who has an account. While this is on, only people your provider has assigned get an account when they first sign in, and deactivating someone there ends their access here at once. Their files are kept until an administrator deletes the user.`}
            </SettingsParagraph>
            <Row label={c('vd:OrgSSO').t`Status`}>
                <span data-testid="org-scim-status">{scim.State ? c('vd:OrgSSO').t`On` : c('vd:OrgSSO').t`Off`}</span>
            </Row>
            {!!scim.State && (
                <>
                    <Row label={c('vd:OrgSSO').t`SCIM base URL`}>
                        <code className="user-select text-break" data-testid="org-scim-url">
                            {scim.SCIMBaseURL}
                        </code>
                    </Row>
                    <Row label={c('vd:OrgSSO').t`SCIM token`}>
                        {token ? (
                            <>
                                <code className="user-select text-break" data-testid="org-scim-token">
                                    {token}
                                </code>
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
                        onClick={() => void withWorking(generate()).catch(() => undefined)}
                        data-testid="org-scim-generate"
                    >
                        {scim.State ? c('vd:OrgSSO').t`Make a new token` : c('vd:OrgSSO').t`Turn on provisioning`}
                    </Button>
                    {!!scim.State && (
                        <Button
                            color="danger"
                            shape="outline"
                            disabled={working}
                            onClick={() => void withWorking(turnOff()).catch(() => undefined)}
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
                    <label htmlFor="org-sso-enabled" data-testid="org-sso-status">
                        {sso.Enabled ? c('vd:OrgSSO').t`On` : c('vd:OrgSSO').t`Off`}
                    </label>
                </div>
            </Row>
            <Row label={c('vd:OrgSSO').t`Require single sign-on`}>
                <div className="flex items-center gap-2">
                    <Toggle
                        id="org-sso-required"
                        checked={sso.Required}
                        loading={requiring}
                        onChange={(e) => void withRequiring(require(e.target.checked)).catch(() => undefined)}
                    />
                    <label htmlFor="org-sso-required" data-testid="org-sso-required-status">
                        {sso.Required ? c('vd:OrgSSO').t`On` : c('vd:OrgSSO').t`Off`}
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
                <code className="user-select text-break" data-testid="org-sso-callback">
                    {callback}
                </code>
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
            <ScimSection />
        </SettingsSectionWide>
    );
};

export default SsoPage;
