/**
 * The operator console (the admin port, internal/server/admin, docs/admin.md) in a browser:
 *
 *   a. the first operator account is set up with the shared admin token, a password and an
 *      authenticator code, and signs in;
 *   b. Users: an operator sets a user's quota, suspends them (Drive then refuses their sign-in)
 *      and lifts the suspension (they sign in again);
 *   c. Organizations: Create organization with a web address (drive.<name>.<our domain>) and,
 *      when the server has our single sign-on (VAULTDRIVE_KEYCLOAK_*), an email domain: the
 *      organization comes with its realm in Keycloak, and the form shows the realm
 *      administrator's temporary password once. From its row the operator syncs the realm,
 *      sets the organization's watermark, and deletes the realm and the organization;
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
        const opened = p.getByTestId('toolbar-new-folder');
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

const tab = (name: string) => page.locator('nav').getByRole('button', { name, exact: true });
const userRow = () => page.locator('#users tr.item', { hasText: username }).first();
const orgRow = () => page.locator('#orgs tr.item', { hasText: orgName }).first();
const detail = () => page.locator('section:not([hidden]) tr.detail');
/** Opens a row's details; a row stays open across the list's reloads, and a click closes it. */
const open = async (row: () => ReturnType<Page['locator']>) => {
    await expect(row()).toBeVisible();
    if (!(await detail().isVisible())) {
        await row().click();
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
    await expect(page.locator('#summary')).not.toBeEmpty();
});

test('b. Users: quota, suspend and unsuspend', async () => {
    await tab('Users').click();
    await page.locator('#user-search').fill(username);
    await open(userRow);
    await detail().getByLabel('Quota in GB').fill('7');
    await detail().getByRole('button', { name: 'Set quota' }).click();
    await expect(userRow()).toContainText('of 7 GB');

    await open(userRow);
    await detail().getByRole('button', { name: 'Suspend', exact: true }).click();
    await expect(userRow()).toContainText('Suspended');
    await page.screenshot({ path: 'results/operator-console-suspended.png' });
    expect(await driveSignIn(), 'a suspended user signed in to Drive').not.toBe('');

    await open(userRow);
    await detail().getByRole('button', { name: 'Unsuspend' }).click();
    await expect(userRow()).not.toContainText('Suspended');
    expect(await driveSignIn(), 'the user cannot sign in after the suspension was lifted').toBe('');
});

test('c. Organizations: create with a web address and our sign-in, watermark, delete', async () => {
    await tab('Organizations').click();
    await page.locator('#org-new').click();
    const form = page.locator('#org-create form');
    await form.getByLabel('Organization name').fill(orgName);
    await form.getByLabel("First administrator's email").fill(`dana@${orgDomain}`);
    await form.getByLabel("Administrator's name (optional)").fill('Dana');
    await form.getByLabel('Users (seats)').fill('5');
    // The web address follows the name until the operator edits it.
    const web = form.getByLabel(/^Web address: drive\.<name>\./);
    await expect(web).toHaveValue(orgSlug);
    if (keycloakURL) {
        await form.getByLabel('Email domain for our sign-in (optional)').fill(orgDomain);
    } else {
        await expect(form.getByLabel('Email domain for our sign-in (optional)')).toHaveCount(0);
    }
    await page.locator('#org-invite').uncheck();
    await form.getByRole('button', { name: 'Create', exact: true }).click();

    const card = page.locator('#org-create .card').first();
    await expect(card).toContainText(`${orgName} is created.`);
    await expect(card.locator('code.secret').first()).not.toBeEmpty();
    // The web address was set: verified, or waiting for its DNS records.
    await expect(card).toContainText(new RegExp(`drive\\.${orgSlug}\\.`));
    if (keycloakURL) {
        await expect(card).toContainText(`Sign-in realm ${orgSlug} is ready.`);
        expect(await keycloakRealmExists(orgSlug), 'the realm is not in Keycloak').toBe(true);
    }
    await page.screenshot({ path: 'results/operator-console-created.png' });
    await card.getByRole('button', { name: 'Done' }).click();

    // The new organization's row is open.
    await page.locator('#org-search').fill(orgName);
    await expect(orgRow()).toContainText('of 5');
    await open(orgRow);
    const d = detail();
    if (keycloakURL) {
        await expect(d).toContainText(`Realm ${orgSlug}`);
        await d.getByRole('button', { name: 'Sync now' }).click();
        await expect(d).toContainText('Synced: 0 deactivated');
    }

    // The row's parts load one after the other, and the search above reloads the list (and
    // the open row) after a pause: let it settle before typing into the row.
    await expect(d).toContainText('Watermark Off.');
    await page.waitForLoadState('networkidle');
    await page.waitForTimeout(1000);
    await expect(d.getByLabel('Watermark text')).toHaveValue(/\{email\}/);
    await d.getByLabel('Watermark text').fill('Confidential {email}');
    const wmForm = d.locator('form', { has: page.getByLabel('Watermark text') });
    await wmForm.getByRole('checkbox', { name: 'On', exact: true }).check();
    await wmForm.getByRole('button', { name: 'Save' }).click();
    await expect(d).toContainText('On: Confidential {email}');
    await page.screenshot({ path: 'results/operator-console-org.png' });

    if (keycloakURL) {
        await d.getByLabel("Type the realm's name to confirm").fill(orgSlug);
        await d.getByRole('button', { name: 'Delete the realm and its sign-in' }).click();
        await expect.poll(() => keycloakRealmExists(orgSlug), { message: 'the realm is still in Keycloak' }).toBe(false);
        await open(orgRow);
    }
    await detail().getByRole('button', { name: 'Delete…' }).click();
    await detail().getByLabel("Type the organization's name to confirm").fill(orgName);
    await detail().getByRole('button', { name: /^Delete with all/ }).click();
    await expect(page.locator('#orgs')).not.toContainText(orgName);
});

test('d. the operator log lists the actions, and the operator signs out', async () => {
    await tab('Operator log').click();
    const log = page.locator('#oplog');
    await expect(log).toContainText(operatorName);
    for (const action of ['suspend', 'unsuspend', 'quota', 'org']) {
        await expect(log, `no ${action} entry in the operator log`).toContainText(action);
    }
    await page.locator('#signout').click();
    await expect(page.locator('#signin-form')).toBeVisible();
});
