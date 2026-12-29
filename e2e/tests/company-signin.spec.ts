/**
 * A customer company's staff sign in with their company identity: single sign-on through the
 * organization's own identity provider (a real Keycloak), in the real Account, Drive and
 * Calendar web apps.
 *
 *   a. The operator gives the organization its email domain (the admin API); the organization's
 *      administrator, in the Account app's Single sign-on page, copies the redirect URI into
 *      the provider, enters the provider's issuer, client and secret, and turns sign-in on.
 *   b. A staff member types their company address on the normal sign-in page, signs in on the
 *      company's sign-in page, sets their backup password (the first time), and lands in
 *      Drive, where they upload a file and download it again.
 *   c. On a fresh browser they sign in again: the backup password opens their keys, and the
 *      file still decrypts.
 *   d. From that session the app switcher opens Calendar (its own app, signed in through the
 *      Account app) and Docs.
 *   e. Answers that do not belong to the sign-in are refused with the server's "Sign-in
 *      failed" page and no session: a callback with a made-up state, an error from the
 *      provider, a code from another organization's provider, and a code from another
 *      sign-in (PKCE).
 *   f. On the organization's own address the sign-in page offers a "Sign in with single sign-on"
 *      button and goes nowhere on its own: the IT administrator (the owner) signs in there with
 *      a password, and the staff member signs in with the button. English and Arabic, light
 *      and dark.
 *   g. The administrator offboards the staff member in the provider (disable, sign out):
 *      the provider's back-channel logout ends their open session, and they cannot sign in
 *      again.
 *
 * Needs a Keycloak with a bootstrap admin (E2E_KEYCLOAK_URL; E2E_KEYCLOAK_ADMIN and
 * E2E_KEYCLOAK_ADMIN_PASSWORD, default admin / admin): each run makes its own realms there and
 * deletes them at the end. The server needs the admin port, an operator's API token, and a
 * public URL; alice must own an organization ("Acme", scripts/sharing-users.sh), which she
 * sets up when she first opens the Account app:
 *
 *   vaultdrive serve -admin-addr 127.0.0.1:8097 \
 *       -public-url http://drive.vaultdrive.localhost:4173 ...
 *   E2E_ADMIN_URL=http://127.0.0.1:8097 E2E_ADMIN_TOKEN=vdop_... E2E_KEYCLOAK_URL=http://127.0.0.1:8180 \
 *   E2E_USERNAME=alice E2E_PASSWORD=... npx playwright test tests/company-signin.spec.ts
 *
 * scripts/ci-run.sh company-signin sets all of that up (with keycloak-setup.sh's variables in
 * the environment). Screenshots: results/company-signin-*.png.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { ApiRecorder, handleOnboarding, readDownload, row, selectItem, signedIn, sqlRun, startMailSink } from './helpers';

const smtpPort = Number(process.env.E2E_SMTP_PORT || 0);
const sqlDB = process.env.E2E_SQL_DB || '';
const adminURL = process.env.E2E_ADMIN_URL || '';
const adminToken = process.env.E2E_ADMIN_TOKEN || '';
const keycloakURL = (process.env.E2E_KEYCLOAK_URL || '').replace(/\/$/, '');
const port = Number(process.env.PORT || 4173);
const domain = 'vaultdrive.localhost';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;
// Keycloak calls the server itself for back-channel logout: straight to the API, not through
// the browser's host names.
const apiTarget = (process.env.API_TARGET || 'http://127.0.0.1:8080').replace(/\/$/, '');

// The flow makes realms and accounts. Refuse anything but this machine.
if (process.env.E2E_ALLOW_REMOTE !== '1') {
    for (const url of [adminURL, keycloakURL, apiTarget].filter(Boolean)) {
        const host = new URL(url).hostname;
        if (!['127.0.0.1', 'localhost', '[::1]', '::1'].includes(host) && !host.endsWith('.localhost')) {
            throw new Error(`${url} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
        }
    }
}

const run = Date.now().toString(36);
const realm = `company-${run}`;
const otherRealm = `other-${run}`;
const companyDomain = `company-${run}.test`;
const clientID = 'vaultdrive-drive';
const clientSecret = `client-secret-${run}-0123456789`;
const issuer = `${keycloakURL}/realms/${realm}`;
const staff = {
    user: 'sara',
    email: `sara@${companyDomain}`,
    password: `sara-idp-${run}`,
    backup: `sara backup ${run}`,
};
const orgName = `Company ${run}`;
// The organization's IT administrator, on the company's domain too: the owner keeps a password.
const itAdmin = { email: `it-${run}@${companyDomain}`, password: `it-admin-${run}-pass` };
const fileName = `contract-${run}.txt`;
const fileContent = `signed through the company sign-in ${run}\n`;

test.describe.configure({ mode: 'serial' });
test.skip(!adminURL || !adminToken || !smtpPort || !keycloakURL, 'set E2E_ADMIN_URL, E2E_ADMIN_TOKEN, E2E_SMTP_PORT and E2E_KEYCLOAK_URL');

// --- Keycloak, as the company's IT runs it --------------------------------------------------

const kcToken = async () => {
    const form = new URLSearchParams({
        grant_type: 'password',
        client_id: 'admin-cli',
        username: process.env.E2E_KEYCLOAK_ADMIN || 'admin',
        password: process.env.E2E_KEYCLOAK_ADMIN_PASSWORD || 'admin',
    });
    const res = await fetch(`${keycloakURL}/realms/master/protocol/openid-connect/token`, { method: 'POST', body: form });
    expect(res.status, 'Keycloak admin sign-in').toBe(200);
    return (await res.json()).access_token as string;
};

const kc = async (method: string, path: string, body?: unknown) => {
    const res = await fetch(`${keycloakURL}/admin/realms${path}`, {
        method,
        headers: { Authorization: `Bearer ${await kcToken()}`, 'Content-Type': 'application/json' },
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    expect(res.status, `Keycloak ${method} ${path}: ${res.status === 204 ? '' : await res.clone().text()}`).toBeLessThan(300);
    return res.status === 200 ? res.json() : undefined;
};

const kcUserID = async (r: string, user: string) => ((await kc('GET', `/${r}/users?username=${user}&exact=true`)) as { id: string }[])[0].id;

/** A realm with one client and one person in it. */
const makeRealm = async (r: string, client: { id: string; secret: string; redirect: string; backchannel?: string }, person: typeof staff) => {
    await kc('POST', '', { realm: r, enabled: true });
    await kc('POST', `/${r}/clients`, {
        clientId: client.id,
        enabled: true,
        publicClient: false,
        standardFlowEnabled: true,
        directAccessGrantsEnabled: false,
        clientAuthenticatorType: 'client-secret',
        secret: client.secret,
        redirectUris: [client.redirect],
        attributes: client.backchannel ? { 'backchannel.logout.url': client.backchannel, 'backchannel.logout.session.required': 'true' } : {},
    });
    await kc('POST', `/${r}/users`, {
        username: person.user,
        email: person.email,
        emailVerified: true,
        enabled: true,
        firstName: 'Sara',
        lastName: 'Company',
        credentials: [{ type: 'password', value: person.password, temporary: false }],
    });
};

// --- the operator ---------------------------------------------------------------------------

const operator = async (method: string, path: string, body?: unknown) => {
    const res = await fetch(`${adminURL}${path}`, {
        method,
        headers: { Authorization: `Bearer ${adminToken}`, 'X-Vaultdrive-Admin': '1', 'Content-Type': 'application/json' },
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    const json = await res.json().catch(() => ({}));
    expect(res.status, `${method} ${path}: ${JSON.stringify(json)}`).toBe(200);
    return json;
};

// --- the browser ----------------------------------------------------------------------------

let browser: Browser;
let mailSink: Awaited<ReturnType<typeof startMailSink>>;
let admin: { context: BrowserContext; page: Page };
let callbackURL = '';
let orgID = '';
const recorder = new ApiRecorder();
const serverErrors: string[] = [];
const shot = (page: Page, name: string) => page.screenshot({ path: `results/company-signin-${name}.png`, fullPage: true });

const newBrowser = async () => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    context.on('response', (r) => {
        if (r.status() >= 500 && new URL(r.url()).pathname.startsWith('/api/')) {
            serverErrors.push(`${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`);
        }
    });
    const page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page);
    return { context, page };
};

/** Answers the "confirm it's really you" password prompt if it shows up. */
const reauth = async (page: Page, pass: string, timeout = 6000) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: 'Authenticate' });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(pass);
    await button.click();
    await button.waitFor({ state: 'detached', timeout: 30_000 });
};

const inDrive = (page: Page) =>
    page.waitForURL((url) => url.host === `drive.${domain}:${port}` && /^\/u\/\d+\//.test(url.pathname), { timeout: 90_000 });

/**
 * Opens Drive, which sends the browser to the Account app's sign-in page, and types an
 * address there. Resolves to the company sign-in page the Account app opened (a new tab), or
 * null when it asked for a password instead.
 */
const typeAddress = async (context: BrowserContext, page: Page, email: string) => {
    await page.goto(hostUrl('drive'));
    await page.waitForURL((url) => url.host === `account.${domain}:${port}`, { timeout: 60_000 });
    await page.locator('#username').fill(email);
    const popup = context.waitForEvent('page', { timeout: 20_000 }).catch(() => null);
    await page.keyboard.press('Enter');
    const passwordBox = page
        .locator('#password')
        .waitFor({ timeout: 20_000 })
        .then(() => null)
        .catch(() => null);
    return Promise.race([popup, passwordBox.then(() => popup)]);
};

const keycloakSignIn = async (login: Page, who: typeof staff) => {
    await login.locator('#password').waitFor({ timeout: 30_000 });
    expect(new URL(login.url()).origin, 'the company sign-in page is the provider').toBe(new URL(keycloakURL).origin);
    if (await login.locator('#username').isVisible()) {
        await login.locator('#username').fill(who.user);
    }
    await login.locator('#password').fill(who.password);
    await login.locator('#kc-login').click();
};

/** Signs the staff member in on a fresh browser, through the provider, into Drive. */
const staffSignIn = async () => {
    const b = await newBrowser();
    const login = await typeAddress(b.context, b.page, staff.email);
    expect(login, 'the company address was asked for a password instead of going to the company sign-in').not.toBeNull();
    await keycloakSignIn(login!, staff);
    return b;
};

/** The answer the server shows in the provider's tab when it refuses a sign-in. */
const refusal = async (page: Page) => {
    await expect(page.getByRole('heading', { name: 'Sign-in failed' })).toBeVisible({ timeout: 30_000 });
    return page.locator('body').innerText();
};

test.beforeAll(async ({ browser: b }) => {
    browser = b;
    mailSink = await startMailSink(smtpPort);
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    recorder.reset();
    expect(serverErrors, 'server errors').toEqual([]);
});

test.afterAll(async () => {
    await admin?.context.close();
    mailSink?.close();
    if (keycloakURL) {
        for (const r of [realm, otherRealm]) {
            await fetch(`${keycloakURL}/admin/realms/${r}`, { method: 'DELETE', headers: { Authorization: `Bearer ${await kcToken()}` } }).catch(() => undefined);
        }
    }
});

test('a. the administrator links the company identity provider and turns single sign-on on', async () => {
    // The company's IT has a realm for its staff.
    await kc('POST', '', { realm, enabled: true });

    // The operator creates the organization; its IT administrator joins from the emailed link
    // and sets up the organization's key (as in org-onboarding.spec.ts).
    const created = await operator('POST', '/api/organizations', { Name: orgName, AdminEmail: itAdmin.email, AdminName: 'IT Admin', MaxMembers: 10 });
    expect(created.Invited, JSON.stringify(created)).toBe(true);
    // The operator sends the invitation once the organization is set up (operator_org_create.go).
    await operator('POST', `/api/organizations/${created.ID}/invite`);
    const mail = (await mailSink.waitFor(itAdmin.email)).replace(/=\r\n/g, '');
    const token = mail.match(/\/join#token=(?:3D)?([A-Za-z0-9_-]+)/)?.[1];
    expect(token, 'the join link in the invitation').toBeTruthy();
    admin = await newBrowser();
    const { page } = admin;
    await page.goto(hostUrl('account', `/join#token=${token}`));
    await expect(page.locator('#username')).toHaveValue(itAdmin.email, { timeout: 60_000 });
    await page.locator('#password').fill(itAdmin.password);
    await page.locator('#password-repeat').fill(itAdmin.password);
    await page.locator('form[name=loginForm] button[type=submit]').click();
    await page.waitForURL((u) => !u.pathname.startsWith('/join'), { timeout: 60_000 });
    // The shipped build goes on to Drive (helpers.ts, signedIn).
    await signedIn(page);

    // The operator gives the organization its email domain (nothing in the web app proves who
    // owns a domain). The provider stays off until the organization's administrator links it.
    const { Organizations } = await operator('GET', `/api/organizations?q=${encodeURIComponent(orgName)}`);
    const org = (Organizations as { ID: string; Name: string }[]).find((o) => o.Name === orgName);
    expect(org, 'the organization').toBeTruthy();
    orgID = org!.ID;
    await operator('PUT', `/api/organizations/${org!.ID}/sso`, {
        Domain: companyDomain, Issuer: issuer, ClientID: clientID, ClientSecret: 'set-by-the-organization', Enabled: false,
    });

    // A company the operator created: its administrator sets up the organization's key first.
    await page.goto(hostUrl('account', '/u/0/'));
    const gate = page.getByRole('dialog').filter({ has: page.getByTestId('vd-org-setup') });
    await expect(gate).toBeVisible({ timeout: 60_000 });
    await page.getByTestId('vd-org-setup:start').click();
    await reauth(page, itAdmin.password);
    await expect(page.locator('#organization-name')).toHaveValue(orgName, { timeout: 30_000 });
    await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
    await expect(page.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });

    // Then opens Single sign-on.
    await page.goto(hostUrl('account', '/u/0/drive/single-sign-on'));
    await expect(page.getByTestId('org-sso-domain')).toHaveText(companyDomain, { timeout: 60_000 });
    await expect(page.getByTestId('org-sso-status')).toHaveText('Off');
    await expect(page.getByTestId('org-sso-not-ready')).toHaveCount(0);

    // The redirect URI goes into the provider's client, with the back-channel logout address.
    callbackURL = (await page.getByTestId('org-sso-callback').innerText()).trim();
    expect(callbackURL).toBe(hostUrl('account', '/api/auth/sso/callback'));
    await kc('POST', `/${realm}/clients`, {
        clientId: clientID,
        enabled: true,
        publicClient: false,
        standardFlowEnabled: true,
        directAccessGrantsEnabled: false,
        clientAuthenticatorType: 'client-secret',
        secret: clientSecret,
        redirectUris: [callbackURL],
        attributes: { 'backchannel.logout.url': `${apiTarget}/api/auth/sso/backchannel-logout`, 'backchannel.logout.session.required': 'true' },
    });
    await kc('POST', `/${realm}/users`, {
        username: staff.user,
        email: staff.email,
        emailVerified: true,
        enabled: true,
        firstName: 'Sara',
        lastName: 'Company',
        credentials: [{ type: 'password', value: staff.password, temporary: false }],
    });

    // The provider's details, then sign-in on.
    await page.locator('#org-sso-issuer').fill(issuer);
    await page.locator('#org-sso-client').fill(clientID);
    await page.locator('#org-sso-secret').fill(clientSecret);
    // The notice shows for a few seconds, and only after a password prompt when the session has
    // no password scope left: watch for it from the click on, while the prompt (if any) is
    // answered.
    const saved = page.getByText('Single sign-on settings saved').first().waitFor({ timeout: 45_000 });
    await page.getByTestId('org-sso-save').click();
    await reauth(page, itAdmin.password);
    await saved;
    await page.locator('label[for=org-sso-enabled]').first().click();
    await reauth(page, itAdmin.password);
    await expect(page.getByTestId('org-sso-status')).toHaveText('On', { timeout: 30_000 });
    await shot(page, 'admin-sso-on');
});

test('b. a staff member signs in with the company identity, sets a backup password, and uploads and downloads a file', async () => {
    const { context, page } = await staffSignIn();
    try {
        // First time: they join the organization and choose the backup password that opens
        // their keys on a new device.
        const repeat = page.getByText('Repeat backup password');
        await expect(repeat).toBeVisible({ timeout: 60_000 });
        await shot(page, 'first-sign-in');
        const fields = page.locator('input[type=password]');
        await fields.nth(0).fill(staff.backup);
        await fields.nth(1).fill(staff.backup);
        await page.getByRole('button', { name: 'Continue' }).click();
        await inDrive(page);
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 90_000 });

        const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
        await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from(fileContent) });
        await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
        await selectItem(page, fileName);
        const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
        expect(download.name).toBe(fileName);
        expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
        await shot(page, 'drive');
    } finally {
        await context.close();
    }

    // The administrator sees one person signed in through the provider.
    await admin.page.reload();
    await expect(admin.page.getByTestId('org-sso-members')).toHaveText('1', { timeout: 60_000 });
});

let staffSession: { context: BrowserContext; page: Page };

test('c. on a fresh browser the staff member signs in again with the backup password, and the file decrypts', async () => {
    staffSession = await staffSignIn();
    const { page } = staffSession;
    // A browser the account has not used: the keys open with the backup password.
    const device = page.getByRole('button', { name: 'Use backup password instead' });
    await expect(device).toBeVisible({ timeout: 60_000 });
    await device.click();
    await page.locator('input[type=password]').first().fill(staff.backup);
    await page.keyboard.press('Enter');
    await inDrive(page);
    await expect(row(page, fileName)).toBeVisible({ timeout: 90_000 });
    await selectItem(page, fileName);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
});

test('d. Calendar and Docs open from the single sign-on session through the app switcher', async () => {
    const { context, page } = staffSession;
    const openSwitcher = async (on: Page) => {
        await on.getByTestId('vd-app-switcher').filter({ visible: true }).first().click();
        await expect(on.locator('.vd-switcher')).toBeVisible();
    };

    await openSwitcher(page);
    const calendarTab = context.waitForEvent('page');
    await page.locator('.vd-switcher').getByTestId('vd-app-switcher-calendar').click();
    const calendar = await calendarTab;
    await handleOnboarding(calendar);
    // Calendar signs in through the Account app, which already has the session: no second
    // trip to the provider, no backup password.
    await calendar.waitForURL((url) => url.host === `calendar.${domain}:${port}`, { timeout: 90_000 });
    await expect(calendar.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 90_000 });
    expect(new URL(calendar.url()).host).toBe(`calendar.${domain}:${port}`);
    await shot(calendar, 'calendar');
    await calendar.close();

    await openSwitcher(page);
    await page.locator('.vd-switcher').getByTestId('vd-app-switcher-docs').click();
    await expect(page).toHaveURL(/\/docs$/, { timeout: 30_000 });
    await expect(page.getByTestId('vd-docs-app')).toBeVisible({ timeout: 30_000 });
    await expect(page.getByTestId('vd-docs-new-document')).toBeVisible();
});

test('e. answers that do not belong to the sign-in are refused', async () => {
    // Another organization's provider, which knows a person with the same address.
    await makeRealm(otherRealm, { id: clientID, secret: `other-${clientSecret}`, redirect: callbackURL }, staff);

    const b = await newBrowser();
    try {
        const { context, page } = b;
        // 1. A callback nobody started.
        await page.goto(`${callbackURL}?state=made-up-${run}&code=made-up`);
        expect(await refusal(page)).toContain('expired or was already used');

        /** Starts a sign-in up to the provider's login page and returns that page and its state. */
        const start = async (on = b) => {
            const login = await typeAddress(on.context, on.page, staff.email);
            expect(login).not.toBeNull();
            await login!.locator('#password').waitFor({ timeout: 30_000 });
            return { login: login!, state: new URL(login!.url()).searchParams.get('state')! };
        };
        /**
         * A code the provider issued, caught on its way to the callback: the provider's answer
         * to the sign-in form is a redirect there, which is read and not followed. (Playwright
         * routes the first request of a redirect chain only, so the callback cannot be routed.)
         */
        const catchCode = async (login: Page, authURL?: string) => {
            let code = '';
            const toKeycloakForm = (url: URL) => url.href.startsWith(`${keycloakURL}/realms/`) && url.pathname.includes('/login-actions/authenticate');
            await login.route(toKeycloakForm, async (route) => {
                const answer = await route.fetch({ maxRedirects: 0 });
                const location = answer.headers()['location'] || '';
                if (!location.startsWith(`${callbackURL}?`)) {
                    await route.fulfill({ response: answer });
                    return;
                }
                code = new URL(location).searchParams.get('code') || '';
                await route.fulfill({ status: 200, contentType: 'text/plain', body: 'code caught' });
            });
            if (authURL) {
                await login.goto(authURL);
            }
            await keycloakSignIn(login, staff);
            await expect.poll(() => code, { timeout: 30_000 }).not.toBe('');
            await login.unroute(toKeycloakForm);
            return code;
        };

        // 2. The provider answers with an error (the person cancelled, say).
        let { login, state } = await start();
        await login.goto(`${callbackURL}?state=${state}&error=access_denied`);
        expect(await refusal(login)).toContain('did not sign you in (access_denied)');
        await shot(login, 'refused');
        await login.close();
        // Closing the tab hands the sign-in page back: it can be used again, nobody signed in.
        await expect(page.getByRole('button', { name: 'Continue' })).toBeEnabled({ timeout: 30_000 });
        await expect(page.locator('#username')).toHaveValue(staff.email);

        // 3. A code from another organization's provider, under this sign-in's state.
        ({ login, state } = await start());
        const otherAuth = new URL(`${keycloakURL}/realms/${otherRealm}/protocol/openid-connect/auth`);
        otherAuth.search = new URLSearchParams({ client_id: clientID, response_type: 'code', scope: 'openid email', redirect_uri: callbackURL, state: 'x' }).toString();
        const otherCode = await catchCode(login, otherAuth.toString());
        await login.goto(`${callbackURL}?state=${state}&code=${otherCode}`);
        expect(await refusal(login)).toContain('could not be verified');
        await login.close();

        // 4. A code from another sign-in of the same person (in another browser, so that the
        // provider asks for the password in this one again): its PKCE verifier and nonce are
        // not this one's.
        const elsewhere = await newBrowser();
        const first = await start(elsewhere);
        const firstCode = await catchCode(first.login);
        await elsewhere.context.close();
        const second = await start();
        await second.login.goto(`${callbackURL}?state=${second.state}&code=${firstCode}`);
        expect(await refusal(second.login)).toContain('could not be verified');
        // Nor does the first sign-in's code work there afterwards: each state is used once, and
        // only in the browser that started it (internal/server/idp_oidc_signin.go, login CSRF).
        await second.login.goto(`${callbackURL}?state=${first.state}&code=${firstCode}`);
        expect(await refusal(second.login)).toMatch(/could not be verified|expired or was already used|started in another browser/);
        await second.login.close();

        // None of it signed anyone in: the sign-in page is still there.
        await expect(page.locator('#username')).toBeVisible();
        await shot(page, 'still-signed-out');
        const sessions = recorder.find('POST', '/v4').filter((c) => ['/core/v4/auth', '/auth/v4'].includes(c.path) && c.status === 200);
        expect(sessions, 'a session was started').toEqual([]);
    } finally {
        await b.context.close();
    }
});

test('f. on the organization\'s own address the sign-in page offers single sign-on, and the owner still signs in with a password', async () => {
    test.skip(!sqlDB, 'set E2E_SQL_DB');
    // The organization's own address, as the operator's domain check would leave it. The server
    // reads its list of addresses every 30 seconds.
    const orgBase = `co-${run}.${domain}`;
    const orgUrl = (path = '/') => `http://account.${orgBase}:${port}${path}`;
    sqlRun(sqlDB, `INSERT INTO org_domains(org_id, domain, verified, checked, created) VALUES(?, ?, 1, 1, 0)`, [orgID, orgBase]);
    // The provider sends people back to the address they started on.
    const [client] = (await kc('GET', `/${realm}/clients?clientId=${clientID}`)) as { id: string; redirectUris: string[] }[];
    await kc('PUT', `/${realm}/clients/${client.id}`, { ...client, redirectUris: [...client.redirectUris, orgUrl('/api/auth/sso/callback')] });
    const button = (page: Page) => page.getByTestId('org-sso-signin-button');
    try {
        const probe = await (await browser.newContext()).newPage();
        await expect
            .poll(async () => JSON.parse(await (await probe.goto(orgUrl('/api/auth/sso/org?check=1')))!.text()).SSO, { timeout: 60_000, intervals: [2000] })
            .toBe(true);
        await probe.context().close();

        // The page stays: a button for the company sign-in, and the usual form under it.
        for (const [lang, theme] of [
            ['en', 'light'],
            ['en', 'dark'],
            ['ar', 'light'],
            ['ar', 'dark'],
        ] as const) {
            const context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
            const page = await context.newPage();
            try {
                await page.goto(orgUrl('/login'));
                await expect(button(page)).toBeVisible({ timeout: 60_000 });
                await expect(page.locator('#username')).toBeVisible();
                expect(new URL(page.url()).host, 'still on the sign-in page').toBe(`account.${orgBase}:${port}`);
                // Optional: the form first with Continue as the main button, single sign-on the
                // lighter second one, and no "Create account" on an organization's address.
                await expect(button(page)).toHaveClass(/button-outline-weak/);
                const formY = (await page.locator('#username').boundingBox())!.y;
                expect((await button(page).boundingBox())!.y, 'single sign-on under the form').toBeGreaterThan(formY);
                await expect(page.getByText(/Create account/)).toHaveCount(0);
                // The page's own theme and language pickers, at the top.
                if (theme === 'dark') {
                    await page.locator('button[aria-expanded]').filter({ hasNotText: /English|عربي/ }).first().click();
                    await page.getByRole('button', { name: 'Dark' }).click();
                    await page.keyboard.press('Escape');
                }
                if (lang === 'ar') {
                    await page.locator('button[aria-expanded]').filter({ hasText: 'English' }).first().click();
                    await page.locator('button[lang^="ar"]').first().click();
                    await expect(page.locator('html')).toHaveAttribute('lang', /^ar/, { timeout: 30_000 });
                }
                const name = `org-signin-${lang}-${theme}`;
                if (lang === 'ar') {
                    await expect(button(page)).toHaveText('الدخول عبر تسجيل الدخول الموحّد');
                } else {
                    await expect(button(page)).toHaveText('Sign in with single sign-on');
                }
                await shot(page, name);
            } finally {
                await context.close();
            }
        }

        // The owner signs in with a password on the organization's address.
        const owner = await newBrowser();
        try {
            await owner.page.goto(orgUrl('/login'));
            await expect(button(owner.page)).toBeVisible({ timeout: 60_000 });
            await owner.page.locator('#username').fill(itAdmin.email);
            await owner.page.keyboard.press('Enter');
            await owner.page.locator('#password').fill(itAdmin.password);
            await owner.page.keyboard.press('Enter');
            await owner.page.waitForURL((u) => /^\/u\/\d+\//.test(u.pathname), { timeout: 90_000 });
        } finally {
            await owner.context.close();
        }

        // Used once, the organization's address is the only one its accounts sign in on: the main
        // address answers the owner's name as an unknown one.
        const elsewhere = await newBrowser();
        try {
            await elsewhere.page.goto(hostUrl('account', '/login'));
            await elsewhere.page.locator('#username').fill(itAdmin.email);
            await elsewhere.page.keyboard.press('Enter');
            await elsewhere.page.locator('#password').fill(itAdmin.password);
            await elsewhere.page.keyboard.press('Enter');
            await expect(elsewhere.page.getByText(/Incorrect login credentials/i).first()).toBeVisible({ timeout: 30_000 });
            expect(new URL(elsewhere.page.url()).host).toBe(`account.${domain}:${port}`);
            await shot(elsewhere.page, 'main-address-refused');
        } finally {
            await elsewhere.context.close();
        }
        // The address the page needed before, for the owner's password form, still opens it.
        const old = await newBrowser();
        try {
            await old.page.goto(orgUrl('/login?password=1'));
            await expect(old.page.locator('#username')).toBeVisible({ timeout: 60_000 });
        } finally {
            await old.context.close();
        }

        // The staff member presses the button: the provider, then Drive, without typing an address.
        const b = await newBrowser();
        try {
            await b.page.goto(orgUrl('/login'));
            await button(b.page).click();
            await b.page.waitForURL((u) => u.origin === new URL(keycloakURL).origin, { timeout: 30_000 });
            await keycloakSignIn(b.page, staff);
            // A browser the account has not used: the keys open with the backup password.
            const device = b.page.getByRole('button', { name: 'Use backup password instead' });
            await expect(device).toBeVisible({ timeout: 60_000 });
            await device.click();
            await b.page.locator('input[type=password]').first().fill(staff.backup);
            await b.page.keyboard.press('Enter');
            await b.page.waitForURL((u) => /^\/u\/\d+\//.test(u.pathname), { timeout: 90_000 });
            await shot(b.page, 'org-signin-button-done');
        } finally {
            await b.context.close();
        }

        // A sign-in that fails there offers the way back to the organization's sign-in page.
        const f = await newBrowser();
        try {
            await f.page.goto(orgUrl('/api/auth/sso/callback?state=made-up&code=x'));
            await refusal(f.page);
            await f.page.getByRole('link', { name: 'Back to sign-in' }).click();
            await expect(button(f.page)).toBeVisible({ timeout: 60_000 });
        } finally {
            await f.context.close();
        }

        // Single sign-on required: one button, and a small link to the password form, which is
        // titled for it, says only the owner may use it, and leads back. The owner still signs in.
        sqlRun(sqlDB, `UPDATE sso_providers SET required=1 WHERE org_id=?`, [orgID]);
        const r = await newBrowser();
        try {
            await r.page.goto(orgUrl('/login'));
            await expect(button(r.page)).toHaveClass(/button-solid-norm/, { timeout: 60_000 });
            await expect(r.page.locator('#username')).toHaveCount(0);
            await expect(r.page.getByText(/Create account/)).toHaveCount(0);
            await shot(r.page, 'org-signin-required');
            await r.page.getByTestId('org-password-link').click();
            await expect(r.page.locator('#username')).toBeVisible();
            await expect(r.page.getByRole('heading', { name: 'Sign in with a password' })).toBeVisible();
            await expect(r.page.getByTestId('org-password-note')).toHaveText("Only the organization's owner and people outside its domain can use a password here.");
            await expect(button(r.page)).toHaveCount(0);
            await shot(r.page, 'org-signin-required-password');
            await r.page.getByTestId('org-sso-back').click();
            await expect(button(r.page)).toBeVisible();
            await expect(r.page.locator('#username')).toHaveCount(0);
            await r.page.getByTestId('org-password-link').click();
            await r.page.locator('#username').fill(itAdmin.email);
            await r.page.keyboard.press('Enter');
            await r.page.locator('#password').fill(itAdmin.password);
            await r.page.keyboard.press('Enter');
            await r.page.waitForURL((u) => /^\/u\/\d+\//.test(u.pathname), { timeout: 90_000 });
        } finally {
            await r.context.close();
        }
        // The same in Arabic and dark, and /login?password=1 opens the password form at once.
        const rd = await browser.newContext({ viewport: { width: 1400, height: 900 } });
        try {
            const page = await rd.newPage();
            await page.goto(orgUrl('/login'));
            await expect(button(page)).toBeVisible({ timeout: 60_000 });
            await page.locator('button[aria-expanded]').filter({ hasNotText: /English|عربي/ }).first().click();
            await page.getByRole('button', { name: 'Dark' }).click();
            await page.keyboard.press('Escape');
            await page.locator('button[aria-expanded]').filter({ hasText: 'English' }).first().click();
            await page.locator('button[lang^="ar"]').first().click();
            await expect(page.locator('html')).toHaveAttribute('lang', /^ar/, { timeout: 30_000 });
            await expect(page.getByTestId('org-password-link')).toHaveText('الدخول بكلمة المرور');
            await shot(page, 'org-signin-required-ar-dark');
            await page.getByTestId('org-password-link').click();
            await expect(page.getByTestId('org-sso-back')).toHaveText('العودة إلى تسجيل الدخول الموحّد');
            await shot(page, 'org-signin-required-password-ar-dark');
            await page.goto(orgUrl('/login?password=1'));
            await expect(page.locator('#username')).toBeVisible({ timeout: 60_000 });
            await expect(page.getByTestId('org-password-note')).toBeVisible();
        } finally {
            sqlRun(sqlDB, `UPDATE sso_providers SET required=0 WHERE org_id=?`, [orgID]);
            await rd.close();
        }
    } finally {
        // The next test signs in on the main address: the operator removes the address again
        // (which every node stops using at once).
        await operator('DELETE', `/api/organizations/${orgID}/domain`);
    }
});

test('g. staff disabled and signed out in the provider lose their open session and cannot sign in', async () => {
    // A session of its own: the staff member's sign-in on the organization's address (f) switched
    // the organization to its own address only, which ended the sessions on the main address,
    // staffSession's included (signInRefusal, PR 522).
    await staffSession.context.close();
    staffSession = await staffSignIn();
    const { page } = staffSession;
    const device = page.getByRole('button', { name: 'Use backup password instead' });
    await expect(device).toBeVisible({ timeout: 60_000 });
    await device.click();
    await page.locator('input[type=password]').first().fill(staff.backup);
    await page.keyboard.press('Enter');
    await inDrive(page);
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });

    // Offboarding in Keycloak: disable the person and sign them out everywhere. Keycloak sends
    // the back-channel logout to the server, which ends their sessions.
    const id = await kcUserID(realm, staff.user);
    await kc('PUT', `/${realm}/users/${id}`, { enabled: false });
    await kc('POST', `/${realm}/users/${id}/logout`);

    // Drive's session is gone: the next load goes back to the sign-in page.
    await expect
        .poll(
            async () => {
                await page.goto(hostUrl('drive'));
                await page.waitForURL((url) => url.host === `account.${domain}:${port}` || /^\/u\/\d+\//.test(url.pathname), { timeout: 60_000 });
                return new URL(page.url()).host;
            },
            { timeout: 60_000, intervals: [2000] }
        )
        .toBe(`account.${domain}:${port}`);
    await expect(page.locator('#username')).toBeVisible({ timeout: 30_000 });
    await staffSession.context.close();

    // And the provider no longer signs them in.
    const b = await newBrowser();
    try {
        const login = await typeAddress(b.context, b.page, staff.email);
        expect(login).not.toBeNull();
        await keycloakSignIn(login!, staff);
        await expect(login!.getByText(/disabled/i).first()).toBeVisible({ timeout: 30_000 });
        await shot(login!, 'disabled');
    } finally {
        await b.context.close();
    }
});
