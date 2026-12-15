// "Require single sign-on" and user provisioning (SCIM), through Proton's real Account app and a
// real Keycloak, in a headless browser.
//
//   1. The operator gives the organization its provider and requires single sign-on. The owner
//      still signs in with a password, and turns on provisioning on the Single sign-on page.
//   2. A person Keycloak knows but the directory does not is refused: no account is made.
//   3. Provisioned over SCIM, the same person signs in, joins and opens Drive.
//   4. Deactivated over SCIM, their open session ends and they cannot sign in; reactivated, they
//      can again, on a new browser, with their backup password.
//   5. A member who had a password is sent to Keycloak, enters the old password once, and opens
//      Drive: the password is now their backup password. No browser offers them a password
//      sign-in again.
//
// Before running it (docs/admin.md, "Setting up Keycloak"):
//   - the server under test with its admin port, and an organization made by
//     tests/org-onboarding.spec.ts run with E2E_MEMBER_DOMAIN, E2E_MEMBER_EMAIL,
//     E2E_MEMBER_PASSWORD and E2E_PASSWORD set to the values below;
//   - serve-client.mjs serving the Account app and Drive built with E2E_APP_MODE=sso;
//   - a Keycloak realm with a client that accepts <account URL>/api/auth/sso/callback, and users
//     for E2E_SSO_EMAIL and E2E_MEMBER_EMAIL with verified addresses.
//
//   E2E_ACCOUNT_URL    default http://account.vaultdrive.localhost:4173
//   E2E_ADMIN_URL, E2E_ADMIN_TOKEN   the operator's admin API (default http://127.0.0.1:8097) and an
//                      operator's API token (vdop_..., made in the panel under Operators)
//   E2E_PASSWORD       the organization owner's password
//   E2E_OIDC_ISSUER, E2E_OIDC_CLIENT, E2E_OIDC_SECRET   the Keycloak client
//   E2E_SSO_EMAIL      the person to provision (default bob@acme.test)
//   E2E_SSO_USER, E2E_SSO_PASSWORD   their Keycloak sign-in (default bob / bob-password)
//   E2E_SSO_BACKUP     the backup password they choose
//   E2E_MEMBER_EMAIL   the member who has a password (default carol@acme.test)
//   E2E_MEMBER_PASSWORD   that password
//   E2E_MEMBER_USER, E2E_MEMBER_SSO_PASSWORD   their Keycloak sign-in (default carol / carol-password)
//   E2E_CHROMIUM_PATH  another Chromium binary than the one this Playwright installed
//   E2E_SHOTS          folder for screenshots (default: none)
import http from 'node:http';
import https from 'node:https';

import { chromium } from 'playwright';

const env = (name, fallback) => process.env[name] || fallback;
const accountURL = env('E2E_ACCOUNT_URL', 'http://account.vaultdrive.localhost:4173');
const adminURL = env('E2E_ADMIN_URL', 'http://127.0.0.1:8097');
const adminToken = process.env.E2E_ADMIN_TOKEN;
const ownerPassword = process.env.E2E_PASSWORD;
const issuer = env('E2E_OIDC_ISSUER', 'http://localhost:8089/realms/acme');
const oidcClient = env('E2E_OIDC_CLIENT', 'vaultdrive');
const oidcSecret = process.env.E2E_OIDC_SECRET;
const bob = {
    email: env('E2E_SSO_EMAIL', 'bob@acme.test'),
    user: env('E2E_SSO_USER', 'bob'),
    password: env('E2E_SSO_PASSWORD', 'bob-password'),
    backup: env('E2E_SSO_BACKUP', 'bob backup password 1'),
};
const carol = {
    email: env('E2E_MEMBER_EMAIL', 'carol@acme.test'),
    user: env('E2E_MEMBER_USER', 'carol'),
    password: env('E2E_MEMBER_SSO_PASSWORD', 'carol-password'),
    backup: process.env.E2E_MEMBER_PASSWORD, // her old password
};
const shots = process.env.E2E_SHOTS;
for (const [name, value] of Object.entries({ E2E_ADMIN_TOKEN: adminToken, E2E_PASSWORD: ownerPassword, E2E_OIDC_SECRET: oidcSecret, E2E_MEMBER_PASSWORD: carol.backup })) {
    if (!value) {
        throw new Error(`${name} is not set`);
    }
}
const host = new URL(accountURL).hostname;
if (process.env.E2E_ALLOW_REMOTE !== '1' && !['127.0.0.1', 'localhost'].includes(host) && !host.endsWith('.localhost')) {
    throw new Error(`${accountURL} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
}
const domain = bob.email.split('@')[1];

const check = (ok, what) => {
    if (!ok) {
        throw new Error(`failed: ${what}`);
    }
    console.log(`ok: ${what}`);
};

const operator = async (method, path, body) => {
    const res = await fetch(`${adminURL}${path}`, {
        method,
        headers: { 'X-Vaultdrive-Admin': '1', Authorization: `Bearer ${adminToken}`, 'Content-Type': 'application/json' },
        body: body && JSON.stringify(body),
    });
    if (!res.ok) {
        throw new Error(`operator ${method} ${path}: ${res.status} ${await res.text()}`);
    }
    return res.json();
};

const browser = await chromium.launch({ executablePath: process.env.E2E_CHROMIUM_PATH || undefined });
// Calls that fail on a page where nothing should: collected per browser, checked where it matters.
const open = async () => {
    const context = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    const failed = [];
    context.on('response', (r) => {
        const url = new URL(r.url());
        if (url.pathname.startsWith('/api/') && r.status() >= 400 && !/shares\/(my-files|photos)$/.test(url.pathname)) {
            failed.push(`${r.status()} ${r.request().method()} ${url.pathname}`);
        }
    });
    return { context, page: await context.newPage(), failed };
};
const shot = async (p, name) => shots && p.screenshot({ path: `${shots}/${name}.png`, fullPage: true });
const inDrive = (page) =>
    page.waitForURL((url) => url.hostname.startsWith('drive.') && /^\/u\/\d+\/.+/.test(url.pathname), { timeout: 90000 });
// refused waits for the page the server shows when a sign-in through the provider is turned down.
const refused = async (popup) => {
    await popup.getByText('Sign-in failed').waitFor({ timeout: 30000 });
    return popup.locator('body').innerText();
};

// typeAddress types an address on the sign-in page and reports where that leads: to Keycloak
// (the page it opened) or to the password box.
const typeAddress = async ({ context, page }, email) => {
    await page.goto(`${accountURL}/drive`);
    await page.fill('#username', email);
    const popup = context.waitForEvent('page', { timeout: 15000 }).catch(() => null);
    await page.keyboard.press('Enter');
    const passwordBox = page
        .locator('#password')
        .waitFor({ timeout: 15000 })
        .then(() => 'password')
        .catch(() => null);
    const first = await Promise.race([popup.then((p) => p && 'keycloak'), passwordBox]);
    return first === 'keycloak' ? { keycloak: await popup } : { password: true };
};
const keycloakSignIn = async (login, who) => {
    await login.waitForSelector('#password');
    if (await login.locator('#username').count()) {
        await login.fill('#username', who.user);
    }
    await login.fill('#password', who.password);
    await login.click('#kc-login');
};
// scim calls the organization's SCIM endpoint the way a provider's agent does.
let scimToken = '';
let scimBase = '';
const scim = (method, path, body) =>
    new Promise((resolve, reject) => {
        const url = new URL(`${scimBase}${path}`);
        const data = body && JSON.stringify(body);
        const req = (url.protocol === 'https:' ? https : http).request(
            url,
            {
                method,
                headers: { Authorization: `Bearer ${scimToken}`, 'Content-Type': 'application/scim+json', ...(data && { 'Content-Length': Buffer.byteLength(data) }) },
                // Node does not resolve names under .localhost the way browsers do.
                ...(url.hostname.endsWith('.localhost') && { lookup: (_, options, cb) => (options.all ? cb(null, [{ address: '127.0.0.1', family: 4 }]) : cb(null, '127.0.0.1', 4)) }),
            },
            (res) => {
                let text = '';
                res.on('data', (chunk) => (text += chunk));
                res.on('end', () => resolve({ status: res.statusCode, body: text ? JSON.parse(text) : null }));
            }
        );
        req.on('error', reject);
        req.end(data);
    });
const setActive = async (id, active) => {
    const res = await scim('PATCH', `/Users/${id}`, {
        schemas: ['urn:ietf:params:scim:api:messages:2.0:PatchOp'],
        Operations: [{ op: 'replace', path: 'active', value: active }],
    });
    check(res.status === 200 && res.body.active === active, `SCIM sets ${id} active=${active}`);
};

try {
    // 1. The operator's side, then the owner's.
    const { Organizations } = await operator('GET', '/api/organizations');
    const org = Organizations.find((o) => o.Owner.endsWith(`@${domain}`));
    check(!!org, `an organization whose owner is on ${domain}`);
    const set = await operator('PUT', `/api/organizations/${org.ID}/sso`, {
        Domain: domain, Issuer: issuer, ClientID: oidcClient, ClientSecret: oidcSecret, Enabled: true, Required: true,
    });
    check(set.SSO.Required === true && set.Ready === true, 'the operator set the provider and required single sign-on');

    const owner = await open();
    const ownerWay = await typeAddress(owner, org.Owner);
    check(ownerWay.password === true, 'the owner is still asked for a password');
    await owner.page.fill('#password', ownerPassword);
    await owner.page.keyboard.press('Enter');
    await inDrive(owner.page);
    await owner.page.goto(`${accountURL}/u/0/drive/single-sign-on`);
    await owner.page.locator('[data-testid=org-scim-status]').waitFor({ timeout: 60000 });
    check(await owner.page.locator('#org-sso-required').isChecked(), 'the Single sign-on page shows the policy on');
    await owner.page.click('[data-testid=org-scim-generate]');
    scimToken = await owner.page.locator('[data-testid=org-scim-token]').innerText();
    scimBase = await owner.page.locator('[data-testid=org-scim-url]').innerText();
    check(scimToken.length >= 24 && scimBase.endsWith('/api/scim/v2'), `provisioning is on at ${scimBase}`);
    await shot(owner.page, 'provisioning-on');
    check(owner.failed.length === 0, `no failed calls for the owner (${owner.failed.join(', ')})`);

    // 2. Keycloak knows this person; the directory does not.
    const stranger = await open();
    const strangerWay = await typeAddress(stranger, bob.email);
    check(!!strangerWay.keycloak, `${bob.email} is sent to Keycloak`);
    await keycloakSignIn(strangerWay.keycloak, bob);
    check((await refused(strangerWay.keycloak)).includes('has not given this address access'), 'someone who was not provisioned is refused');
    await shot(strangerWay.keycloak, 'not-provisioned');
    const members = async () => (await operator('GET', '/api/organizations')).Organizations.find((o) => o.ID === org.ID).Members;
    check((await members()) === org.Members, 'no account was made for them');
    await stranger.context.close();

    // 3. Provisioned, they sign in, join and open Drive.
    const filter = (email) => scim('GET', `/Users?filter=${encodeURIComponent(`userName eq "${email}"`)}`);
    check((await filter(bob.email)).body.totalResults === 0, 'the directory does not list them yet');
    const made = await scim('POST', '/Users', {
        schemas: ['urn:ietf:params:scim:schemas:core:2.0:User'],
        userName: bob.email,
        name: { givenName: 'Bob', familyName: 'Builder' },
        active: true,
    });
    check(made.status === 201 && made.body.userName === bob.email, `SCIM provisions ${bob.email}`);
    const first = await open();
    const firstWay = await typeAddress(first, bob.email);
    await keycloakSignIn(firstWay.keycloak, bob);
    await first.page.getByText('Repeat backup password').waitFor({ timeout: 30000 });
    const fields = first.page.locator('input[type=password]');
    await fields.nth(0).fill(bob.backup);
    await fields.nth(1).fill(bob.backup);
    await first.page.getByRole('button', { name: 'Continue' }).click();
    await inDrive(first.page);
    await shot(first.page, 'provisioned-in-drive');
    check((await members()) === org.Members + 1, 'a provisioned person joined and opened Drive');
    check(first.failed.length === 0, `no failed calls on the way (${first.failed.join(', ')})`);

    // 4. Deactivated: the open session ends and a new sign-in is refused. Reactivated: back in.
    await setActive(made.body.id, false);
    const ended = first.page.waitForResponse((r) => new URL(r.url()).pathname.startsWith('/api/') && r.status() === 401, { timeout: 60000 });
    await first.page.reload();
    await ended;
    check(true, 'their open session ended');
    await first.context.close();
    const off = await open();
    const offWay = await typeAddress(off, bob.email);
    // Keycloak still vouches for them; it is the session that the server refuses.
    const noSession = off.page.waitForResponse((r) => new URL(r.url()).pathname === '/api/core/v4/auth' && r.request().method() === 'POST', { timeout: 30000 });
    await keycloakSignIn(offWay.keycloak, bob);
    check((await noSession).status() === 422, 'a deactivated person cannot sign in');
    await shot(off.page, 'deactivated');
    await off.context.close();

    await setActive(made.body.id, true);
    const back = await open();
    const backWay = await typeAddress(back, bob.email);
    await keycloakSignIn(backWay.keycloak, bob);
    await back.page.getByRole('button', { name: 'Use backup password instead' }).click({ timeout: 30000 });
    await back.page.locator('input[type=password]').first().fill(bob.backup);
    await back.page.keyboard.press('Enter');
    await inDrive(back.page);
    check(true, 'reactivated, they sign in on a new browser with the backup password');
    await back.context.close();

    // 5. The member who had a password is moved to the provider.
    const listed = await filter(carol.email);
    check(listed.body.totalResults === 1 && listed.body.Resources[0].active === true, 'the directory lists the member who was here before');
    const moved = await open();
    const movedWay = await typeAddress(moved, carol.email);
    check(!!movedWay.keycloak, `${carol.email} is sent to Keycloak, not asked for a password`);
    await keycloakSignIn(movedWay.keycloak, carol);
    // The app welcomes them to single sign-on, then asks for the password they had.
    const oldPassword = moved.page.locator('input[type=password]').first();
    const next = moved.page.getByRole('button', { name: 'Continue' });
    await next.or(oldPassword).first().waitFor({ timeout: 30000 });
    if (!(await oldPassword.isVisible())) {
        await next.click();
        await oldPassword.waitFor({ timeout: 30000 });
    }
    await shot(moved.page, 'moved-old-password');
    await oldPassword.fill(carol.backup);
    await moved.page.keyboard.press('Enter');
    await inDrive(moved.page);
    await shot(moved.page, 'moved-in-drive');
    check(moved.failed.length === 0, `the member entered the old password once and opened Drive (${moved.failed.join(', ')})`);
    await moved.context.close();

    const later = await open();
    const laterWay = await typeAddress(later, carol.email);
    check(!!laterWay.keycloak, 'on another browser they are sent to Keycloak again');
    await keycloakSignIn(laterWay.keycloak, carol);
    await later.page.getByRole('button', { name: 'Use backup password instead' }).click({ timeout: 30000 });
    await later.page.locator('input[type=password]').first().fill(carol.backup);
    await later.page.keyboard.press('Enter');
    await inDrive(later.page);
    check(true, 'and the old password lets them in as the backup password');
    console.log('require single sign-on and provisioning work end to end');
} finally {
    await browser.close();
}
