/**
 * The operator console (the admin port, internal/server/admin, docs/admin.md) in a browser:
 *
 *   a. the first operator account is set up with the shared admin token, a password and an
 *      authenticator code, and signs in;
 *   b. Users: an operator sets a user's quota, suspends them (Drive then refuses their sign-in)
 *      and lifts the suspension (they sign in again);
 *   c. Organizations: Create organization with a web address (drive.<name>.<our domain>) and,
 *      when the server has our single sign-on (VAULTDRIVE_KEYCLOAK_*), an email domain: the
 *      organization comes with its realm in Keycloak, and the dialog shows the realm
 *      administrator's temporary password once. On its page the operator syncs the realm,
 *      sets the organization's watermark, and deletes the realm and the organization;
 *   c2. Operators: a new API token is shown once and works;
 *   d. the operator log lists what was done, and the operator signs out.
 *
 * The server needs the admin port, the shared token for the first operator and a public URL
 * with three labels (its parent domain is the customers' one):
 *
 *   VAULTDRIVE_ADMIN_TOKEN=<24+ characters> vaultdrive serve -admin-addr 127.0.0.1:8098 \
 *       -public-url http://drive.vaultdrive.localhost:4173 ...
 *   E2E_ADMIN_URL=http://127.0.0.1:8098 E2E_SHARED_ADMIN_TOKEN=<the same token> \
 *   E2E_USERNAME=alice E2E_PASSWORD=... npx playwright test tests/operator-console.spec.ts
 *
 * With E2E_KEYCLOAK_URL (and the server's VAULTDRIVE_KEYCLOAK_* pointing at that Keycloak) the
 * realm part runs too, and checks the realm in Keycloak with E2E_KEYCLOAK_ADMIN /
 * E2E_KEYCLOAK_ADMIN_PASSWORD (default admin / admin).
 * Screenshots: results/operator-console-*.png.
 */
import { type Page, expect, test } from '@playwright/test';
import { createHmac } from 'node:crypto';

const adminURL = process.env.E2E_ADMIN_URL || '';
const sharedToken = process.env.E2E_SHARED_ADMIN_TOKEN || '';
const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const keycloakURL = process.env.E2E_KEYCLOAK_URL || '';

const run = Date.now().toString(36);
const operatorName = `op-${run}`;
const operatorPassword = `operator-pass-${run}`;
const orgName = `Globex ${run}`;
const orgSlug = `globex-${run}`;
const orgDomain = `globex-${run}.test`;

test.describe.configure({ mode: 'serial' });
test.skip(!adminURL || !sharedToken || !username || !password, 'set E2E_ADMIN_URL, E2E_SHARED_ADMIN_TOKEN, E2E_USERNAME and E2E_PASSWORD');

let page: Page;
let totpSecret = '';
const failures: string[] = [];

/** RFC 6238 code for a base32 secret, at the given 30-second step. */
const totp = (secret: string, step = Math.floor(Date.now() / 30_000)): string => {
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
    let bits = '';
    for (const ch of secret.replace(/[\s=]/g, '').toUpperCase()) {
        bits += alphabet.indexOf(ch).toString(2).padStart(5, '0');
    }
    const key = Buffer.from(Array.from({ length: Math.floor(bits.length / 8) }, (_, i) => parseInt(bits.slice(i * 8, i * 8 + 8), 2)));
    const counter = Buffer.alloc(8);
    counter.writeBigUInt64BE(BigInt(step));
    const h = createHmac('sha1', key).update(counter).digest();
    const o = h[h.length - 1] & 15;
    return String((h.readUInt32BE(o) & 0x7fffffff) % 1_000_000).padStart(6, '0');
};

/** A code from a step the server has not seen yet: it refuses a code used once. */
let lastStep = 0;
const freshCode = async (): Promise<string> => {
    let step = Math.floor(Date.now() / 30_000);
    while (step <= lastStep) {
        await new Promise((r) => setTimeout(r, 1000));
        step = Math.floor(Date.now() / 30_000);
    }
    lastStep = step;
    return totp(totpSecret, step);
};

/** Tries a Drive sign-in in a fresh browser; returns the error shown, or '' when Drive opened. */
const driveSignIn = async (): Promise<string> => {
    const ctx = await page.context().browser()!.newContext();
    const p = await ctx.newPage();
    try {
        await p.goto('/login');
        await p.locator('#username').fill(username);
        await p.locator('#password').fill(password);
        await p.getByRole('button', { name: 'Sign in' }).click();
        const opened = p.getByRole('navigation', { name: 'Main' });
        const refused = p.getByText(/suspended/i).first();
        await expect(opened.or(refused)).toBeVisible({ timeout: 60_000 });
        return (await refused.isVisible()) ? (await refused.textContent()) || 'suspended' : '';
    } finally {
        await ctx.close();
    }
};

const keycloakRealmExists = async (realm: string): Promise<boolean> => {
    const form = new URLSearchParams({
        grant_type: 'password',
        client_id: 'admin-cli',
        username: process.env.E2E_KEYCLOAK_ADMIN || 'admin',
        password: process.env.E2E_KEYCLOAK_ADMIN_PASSWORD || 'admin',
    });
    const tok = await (await fetch(`${keycloakURL}/realms/master/protocol/openid-connect/token`, { method: 'POST', body: form })).json();
    const res = await fetch(`${keycloakURL}/admin/realms/${realm}`, { headers: { Authorization: `Bearer ${tok.access_token}` } });
    return res.status === 200;
};

const tab = (name: string) => page.locator('#nav').getByRole('link', { name, exact: true });
const userRow = () => page.locator('#page tr.link', { hasText: username }).first();
const detail = () => page.locator('#page tr.detail');
/** A card of the organization's page, by its heading. */
const card = (title: string) => page.locator('#page section.card', { has: page.getByRole('heading', { name: title, exact: true }) });
/** Opens a user's details; a row stays open across the list's reloads, and a click closes it. */
const openUser = async () => {
    await expect(userRow()).toBeVisible();
    if (!(await detail().isVisible())) {
        await userRow().click();
    }
    await expect(detail()).toBeVisible();
};

test.beforeAll(async ({ browser }) => {
    page = await (await browser.newContext({ viewport: { width: 1400, height: 900 } })).newPage();
    page.on('response', (r) => {
        if (r.status() >= 500 && r.url().startsWith(adminURL)) {
            failures.push(`${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`);
        }
    });
});

test.afterAll(async () => {
    await page?.context().close();
});

test.afterEach(() => {
    expect(failures, 'server errors from the console API').toEqual([]);
});

test('a. the first operator sets up their account and signs in', async () => {
    await page.goto(adminURL);
    await page.locator('#to-bootstrap').click();
    await page.locator('#bs-token').fill(sharedToken);
    await page.locator('#bs-name').fill(operatorName);
    await page.locator('#bootstrap-form button[type=submit]').click();

    await expect(page.locator('#su-code')).not.toHaveValue('');
    await page.locator('#su-password').fill(operatorPassword);
    await page.locator('#su-password2').fill(operatorPassword);
    await page.locator('#setup-form button[type=submit]').click();

    await expect(page.locator('#totp-secret')).not.toBeEmpty();
    totpSecret = (await page.locator('#totp-secret').textContent())!.replace(/\s/g, '');
    await expect(page.locator('#totp-name')).toHaveText(operatorName);
    await page.locator('#totp-code').fill(await freshCode());
    await page.locator('#totp-form button[type=submit]').click();
    await expect(page.locator('#signin-error')).toHaveText(/Your account is ready/);

    // The shared token no longer offers a first operator.
    await expect(page.locator('#to-bootstrap')).toBeHidden();
    await expect(page.locator('#op-name')).toHaveValue(operatorName);
    await page.locator('#op-password').fill(operatorPassword);
    await page.locator('#op-code').fill(await freshCode());
    await page.locator('#signin-form button[type=submit]').click();
    await expect(page.locator('#app')).toBeVisible();
    await expect(page.locator('#whoami')).toContainText(operatorName);
    // The overview's tiles.
    await expect(page.locator('#page .tiles')).toContainText('Users in total');
});

test('b. Users: quota, suspend and unsuspend', async () => {
    await tab('Users').click();
    await page.getByRole('searchbox', { name: 'Search by name or email' }).fill(username);
    await openUser();
    await detail().getByLabel('Quota in GB').fill('7');
    await detail().getByRole('button', { name: 'Set quota' }).click();
    await expect(userRow()).toContainText('of 7 GB');

    await openUser();
    await detail().getByRole('button', { name: 'Suspend', exact: true }).click();
    await expect(userRow()).toContainText('Suspended');
    await page.screenshot({ path: 'results/operator-console-suspended.png' });
    expect(await driveSignIn(), 'a suspended user signed in to Drive').not.toBe('');

    await openUser();
    await detail().getByRole('button', { name: 'Unsuspend' }).click();
    await expect(userRow()).not.toContainText('Suspended');
    expect(await driveSignIn(), 'the user cannot sign in after the suspension was lifted').toBe('');
});

test('c. Organizations: create with a web address and our sign-in, watermark, delete', async () => {
    await tab('Organizations').click();
    await page.locator('#top-actions').getByRole('button', { name: /Create organization/ }).click();
    const form = page.locator('#dialog form');
    await form.getByLabel('Organization name').fill(orgName);
    await form.getByLabel("First administrator's email").fill(`dana@${orgDomain}`);
    await form.getByLabel("Administrator's name (optional)").fill('Dana');
    await form.getByLabel('Users (seats)').fill('5');
    // The web address follows the name until the operator edits it.
    await expect(form.getByLabel('Web address')).toHaveValue(orgSlug);
    const ssoDomain = form.getByLabel(/^Email domain for our sign-in/);
    if (keycloakURL) {
        // It follows the administrator's address.
        await expect(ssoDomain).toHaveValue(orgDomain);
    } else {
        await expect(ssoDomain).toHaveCount(0);
    }
    await form.getByLabel(/^Email the administrator a link/).uncheck();
    await form.getByRole('button', { name: 'Create', exact: true }).click();

    const result = page.locator('#dialog');
    await expect(result).toContainText(`${orgName} is created.`);
    await expect(result.locator('code.secret').first()).not.toBeEmpty();
    // The web address was set: verified, or waiting for its DNS records.
    await expect(result).toContainText(new RegExp(`drive\\.${orgSlug}\\.`));
    if (keycloakURL) {
        await expect(result).toContainText(`Sign-in realm ${orgSlug} is ready.`);
        expect(await keycloakRealmExists(orgSlug), 'the realm is not in Keycloak').toBe(true);
    }
    await page.screenshot({ path: 'results/operator-console-created.png' });
    await result.getByRole('button', { name: 'Open the organization' }).click();

    await expect(page.locator('#title')).toHaveText(orgName);
    await expect(page.locator('#page .tiles')).toContainText('of 5');
    if (keycloakURL) {
        const signin = card('Sign-in');
        await expect(signin).toContainText(`Realm ${orgSlug}`);
        await signin.getByRole('button', { name: 'Sync now' }).click();
        await expect(signin).toContainText('Synced: 0 deactivated');
    }

    const wm = card('Watermark');
    await expect(wm.locator('.chip')).toHaveText('Off');
    await expect(wm.getByLabel('Text', { exact: true })).toHaveValue(/\{email\}/);
    await wm.getByLabel('Text', { exact: true }).fill('Confidential {email}');
    await wm.getByLabel('Watermark on').check();
    await wm.getByRole('button', { name: 'Save' }).click();
    await expect(wm.locator('.chip')).toHaveText('On');
    await expect(wm.getByLabel('Text', { exact: true })).toHaveValue('Confidential {email}');
    await page.screenshot({ path: 'results/operator-console-org.png', fullPage: true });

    if (keycloakURL) {
        const signin = card('Sign-in');
        await signin.locator('details summary', { hasText: 'Delete the realm' }).click();
        await signin.getByLabel(`Type ${orgSlug} to confirm`).fill(orgSlug);
        await signin.getByRole('button', { name: 'Delete the realm' }).click();
        await expect(signin.locator('.chip').first()).toHaveText('Not set up');
        await expect.poll(() => keycloakRealmExists(orgSlug), { message: 'the realm is still in Keycloak' }).toBe(false);
    }
    // Deleting is scheduled: the organization is suspended for a grace period first. The
    // operator can then delete it at once.
    await page.getByLabel(`Type ${orgName} to confirm`).fill(orgName);
    await page.getByRole('button', { name: /^Suspend and delete with all/ }).click();
    await expect(page.getByRole('button', { name: 'Cancel deletion' })).toBeVisible();
    await page.getByLabel(`Type ${orgName} to confirm`).fill(orgName);
    await page.getByRole('button', { name: 'Delete now' }).click();
    await expect(page).toHaveURL(/#\/orgs$/);
    await page.getByRole('searchbox', { name: 'Search by name or ID' }).fill(orgName);
    await expect(page.locator('#page')).toContainText('No organizations yet');
});

test('c2. Operators: a new API token is shown once, and works', async () => {
    await tab('Operators').click();
    await page.getByRole('textbox', { name: 'Label' }).fill(`ci-${run}`);
    await page.getByRole('spinbutton', { name: 'Days' }).fill('1');
    await page.getByRole('button', { name: 'Make token' }).click();
    // The page is drawn again with the new token in its list; the secret stays on screen.
    const secret = page.locator('#page code.secret');
    await expect(secret).toHaveText(/^vdop_/, { timeout: 15_000 });
    await expect(page.locator('#page')).toContainText(`ci-${run}`);
    const token = (await secret.textContent()) || '';
    const res = await page.request.get(`${adminURL}/api/organizations`, { headers: { Authorization: `Bearer ${token}` } });
    expect(res.status()).toBe(200);
    await page.getByRole('button', { name: 'Done' }).click();
    await expect(secret).toBeHidden();
});

test('d. the operator log lists the actions, and the operator signs out', async () => {
    await tab('Operator log').click();
    const log = page.locator('#page table');
    await expect(log).toContainText(operatorName);
    await expect(page.locator('#page')).toContainText('Chain intact');
    for (const action of ['suspend', 'unsuspend', 'quota', 'org']) {
        await expect(log, `no ${action} entry in the operator log`).toContainText(action);
    }
    await page.locator('#signout').click();
    await expect(page.locator('#signin-form')).toBeVisible();
});
