/**
 * An organization admin resets a member's lost two-factor authentication in the Account app
 * (web/scripts/member-2fa-reset.mjs, PUT /core/v4/members/{id}/2fa-reset):
 *   - the owner, with two-factor on, requires two-factor for everyone;
 *   - a member turns on an authenticator app;
 *   - the owner resets it from the users list, confirming with password and code;
 *   - the member's open session ends, the next sign-in asks for no code, and Drive sends the
 *     member to set up a new authenticator before anything else;
 *   - an admin who is not the owner gets no reset on the owner's row, and the server refuses
 *     them while they have no second factor of their own.
 *
 * ci-run.sh member-2fa-reset: alice owns the organization, bob and carol are members.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { createHmac } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { handleOnboarding, handleOrgSetup, signedIn } from './helpers';

const owner = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const member = process.env.E2E_SHARE_MEMBER || 'bob';
const other = process.env.E2E_SHARE_OTHER || 'carol';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const driveURL = process.env.E2E_DRIVE_URL || `http://drive.vaultdrive.localhost:${port}`;

if (process.env.E2E_ALLOW_REMOTE !== '1') {
    const host = new URL(accountURL).hostname;
    if (!['127.0.0.1', 'localhost', '[::1]', '::1'].includes(host) && !host.endsWith('.localhost')) {
        throw new Error(`${accountURL} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
    }
}

const here = dirname(fileURLToPath(import.meta.url));
const shotsDir = join(here, '..', 'results', 'member-2fa-reset');

// ---- TOTP (RFC 6238), as an authenticator app computes it ----

const base32Decode = (s: string) => {
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
    let bits = '';
    for (const ch of s.replace(/=+$/, '').toUpperCase().replace(/\s/g, '')) {
        bits += alphabet.indexOf(ch).toString(2).padStart(5, '0');
    }
    const out: number[] = [];
    for (let i = 0; i + 8 <= bits.length; i += 8) {
        out.push(parseInt(bits.slice(i, i + 8), 2));
    }
    return Buffer.from(out);
};

const totpAt = (secret: string, step: number) => {
    const counter = Buffer.alloc(8);
    counter.writeBigUInt64BE(BigInt(step));
    const mac = createHmac('sha1', base32Decode(secret)).update(counter).digest();
    const offset = mac[mac.length - 1] & 0xf;
    return ((mac.readUInt32BE(offset) & 0x7fffffff) % 1_000_000).toString().padStart(6, '0');
};

// Each step's code is taken once per account: keep the last step used for each secret.
const lastStep = new Map<string, number>();
const freshCode = async (secret: string) => {
    for (;;) {
        const now = Math.floor(Date.now() / 1000 / 30);
        const step = Math.max(now, (lastStep.get(secret) ?? 0) + 1);
        if (step <= now + 1 && (step === now || Date.now() / 1000 - now * 30 < 25)) {
            lastStep.set(secret, step);
            return totpAt(secret, step);
        }
        await new Promise((r) => setTimeout(r, 1000));
    }
};

// ---- Account app helpers ----

/** Answers the "confirm it's really you" prompt if it shows up (password, and a code with 2FA). */
const reauth = async (page: Page, pass: string, timeout = 6000, secret = '') => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: /^(Authenticate|Continue)$/ });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return false;
    }
    await prompt.getByPlaceholder('Password').fill(pass);
    await button.click();
    if (secret) {
        const code = page.getByRole('dialog').locator('#totp');
        await code.waitFor({ timeout: 15_000 });
        await code.fill(await freshCode(secret));
        await page
            .getByRole('dialog')
            .getByRole('button', { name: /^(Authenticate|Continue|Submit)$/ })
            .click({ timeout: 2000 })
            .catch(() => {});
    }
    await prompt.waitFor({ state: 'detached', timeout: 30_000 });
    return true;
};

const signInAccount = async (page: Page, user: string, pass: string, secret = '') => {
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(pass);
    await page.keyboard.press('Enter');
    if (secret) {
        await page.locator('#totp').fill(await freshCode(secret));
        await page.keyboard.press('Enter');
    }
    await signedIn(page);
};

/** Turns on an authenticator app on the signed-in account and returns its secret. */
const turnOnTwoFactor = async (page: Page, pass: string) => {
    await page.goto(`${accountURL}/u/0/drive/account-password`);
    await page.locator('label[for=twoFactorToggle]').first().click();
    await reauth(page, pass);
    const dialog = page.getByRole('dialog').filter({ hasText: 'Set up authenticator app' });
    await dialog.getByTestId('totp:manual-button').click();
    const secret = (await dialog.getByTestId('totp:secret-key').innerText()).replace(/\s/g, '');
    expect(secret).toMatch(/^[A-Z2-7]{16,}$/);
    await dialog.getByRole('button', { name: 'Next' }).click();
    await dialog.locator('#totp').fill(await freshCode(secret));
    await dialog.getByRole('button', { name: 'Submit' }).click();
    await expect(dialog.getByTestId('totp:recovery-code').first()).toBeVisible({ timeout: 30_000 });
    await dialog.getByRole('button', { name: 'Close', exact: true }).last().click();
    await expect(page.locator('#twoFactorToggle')).toBeChecked({ timeout: 30_000 });
    return secret;
};

const openUsers = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/users-addresses`);
    await expect(page.getByRole('button', { name: 'Add user', exact: true })).toBeVisible({ timeout: 30_000 });
};

const userRow = (page: Page, name: string) => page.getByRole('row').filter({ hasText: `${name}@` });

const openActions = async (page: Page, name: string) => {
    await userRow(page, name).getByRole('button', { name: /actions/i }).click();
};

const resetItem = (page: Page) => page.getByRole('button', { name: 'Reset two-factor authentication', exact: true });

const shot = (page: Page, name: string) => page.screenshot({ path: join(shotsDir, `${name}.png`) });

// ---- the steps ----

test.describe.configure({ mode: 'serial' });
test.skip(!owner || !password, 'set E2E_USERNAME and E2E_PASSWORD (the organization owner)');

let browser: Browser;
const contexts: BrowserContext[] = [];
let ownerPage: Page;
let memberPage: Page;
let ownerSecret = '';

const newPage = async () => {
    const ctx = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    contexts.push(ctx);
    const p = await ctx.newPage();
    await handleOnboarding(p);
    // The seeded organization has no key yet: its owner makes it on the first visit.
    await handleOrgSetup(p, password);
    return p;
};

test.beforeAll(async ({ browser: b }) => {
    browser = b;
    mkdirSync(shotsDir, { recursive: true });
});

test.afterAll(async () => {
    for (const ctx of contexts) {
        await ctx.close().catch(() => {});
    }
});

test('a. the owner turns on two-factor and requires it for everyone', async () => {
    test.setTimeout(240_000);
    ownerPage = await newPage();
    await signInAccount(ownerPage, owner, password);
    // The first visit makes the organization key, after which the app may land elsewhere.
    await openUsers(ownerPage).catch(() => openUsers(ownerPage));
    ownerSecret = await turnOnTwoFactor(ownerPage, password);

    await ownerPage.goto(`${accountURL}/u/0/drive/authentication-security`);
    const everyone = ownerPage.locator('label[for=two-fa-member]').first();
    await everyone.waitFor({ timeout: 30_000 });
    await everyone.click();
    await reauth(ownerPage, password, 6000, ownerSecret);
    await expect(ownerPage.locator('#two-fa-member')).toBeChecked({ timeout: 30_000 });
});

let memberSecret = '';

test('b. a member turns on an authenticator app', async () => {
    test.setTimeout(240_000);
    memberPage = await newPage();
    await signInAccount(memberPage, member, password);
    memberSecret = await turnOnTwoFactor(memberPage, password);
});

test('c. the owner resets the member two-factor, confirming with password and code', async () => {
    test.setTimeout(240_000);
    await openUsers(ownerPage);
    await openActions(ownerPage, member);
    await shot(ownerPage, 'actions-menu');
    await resetItem(ownerPage).click();
    const dialog = ownerPage.getByRole('dialog').filter({ hasText: 'Reset two-factor authentication?' });
    await expect(dialog).toBeVisible();
    await shot(ownerPage, 'confirm');
    const reset = ownerPage.waitForResponse(
        (r) => /\/api\/core\/v4\/members\/[^/]+\/2fa-reset$/.test(new URL(r.url()).pathname) && r.status() === 200,
        { timeout: 90_000 }
    );
    // The notice shows for a few seconds only: watch for it from the click on.
    const notice = expect(ownerPage.getByText(/^Two-factor authentication was reset\./).first()).toBeVisible({ timeout: 60_000 });
    await dialog.getByRole('button', { name: 'Reset', exact: true }).click();
    // Unless the owner confirmed their password in the last two minutes, the server asks for it
    // again (and the owner's code): the client prompts and retries.
    await reauth(ownerPage, password, 10_000, ownerSecret);
    const body = (await (await reset).json()) as { MustSetUp?: number };
    expect(body.MustSetUp).toBe(1);
    await notice;
    await shot(ownerPage, 'done');
});

test('d. the member is signed out, and has to set up a new authenticator', async () => {
    test.setTimeout(240_000);
    // The open session has ended.
    await memberPage.goto(`${accountURL}/u/0/drive/account-password`);
    await expect(memberPage.locator('#username')).toBeVisible({ timeout: 30_000 });

    // Signing in asks for the password only; the old code is gone.
    const fresh = await newPage();
    const twoFA = fresh.waitForResponse((r) => /\/2fa$/.test(new URL(r.url()).pathname), { timeout: 20_000 }).then(
        () => true,
        () => false
    );
    const limited = fresh.waitForResponse(
        async (r) => {
            if (!/\/api\//.test(r.url()) || r.status() < 400) {
                return false;
            }
            return /two-factor/i.test(await r.text().catch(() => ''));
        },
        { timeout: 60_000 }
    );
    await fresh.goto(`${accountURL}/login`);
    await fresh.locator('#username').fill(member);
    if (!(await fresh.locator('#password').isVisible())) {
        await fresh.keyboard.press('Enter');
    }
    await fresh.locator('#password').fill(password);
    await fresh.keyboard.press('Enter');
    await expect(fresh.locator('#totp')).toHaveCount(0, { timeout: 15_000 });
    // Anything but setting up two-factor is refused until a new authenticator is added.
    const refusal = await limited;
    expect(await refusal.text()).toMatch(/two-factor/i);
    expect(await twoFA).toBe(false);
    // Drive, where the sign-in goes, sends them to their two-factor settings
    // (web/scripts/twofactor-setup-redirect.mjs) instead of its error page.
    await fresh.waitForURL((u) => u.hostname.startsWith('account.') && u.pathname.endsWith('/drive/account-password'), {
        timeout: 60_000,
    });
    await fresh.locator('label[for=twoFactorToggle]').first().waitFor({ timeout: 60_000 });
    await shot(fresh, 'member-after-reset');

    // Setting up a new one lifts it: Drive opens as usual.
    memberSecret = await turnOnTwoFactor(fresh, password);
    await fresh.goto(`${driveURL}/`);
    await expect(fresh.getByText(/^(My files|All files)$/).first()).toBeVisible({ timeout: 60_000 });
    await openUsers(ownerPage);
    await expect(userRow(ownerPage, member)).toBeVisible();
});

test('e. an admin who is not the owner cannot reset the owner, nor anyone without a factor of their own', async () => {
    test.setTimeout(240_000);
    // The owner makes the other member an admin.
    await openUsers(ownerPage);
    await openActions(ownerPage, other);
    await ownerPage.getByRole('button', { name: /^Edit/ }).first().click();
    const edit = ownerPage.getByRole('dialog').filter({ hasText: 'Edit user' });
    await edit.locator('label[for=admin-toggle]').first().click();
    // "Change role": are you sure you want to give administrative privileges to this user?
    const makeAdmin = ownerPage.getByRole('dialog').getByRole('button', { name: 'Make admin', exact: true });
    if (await makeAdmin.waitFor({ timeout: 10_000 }).then(() => true, () => false)) {
        await makeAdmin.click();
    }
    await reauth(ownerPage, password, 6000, ownerSecret);
    await expect(edit.locator('#admin-toggle')).toBeChecked({ timeout: 30_000 });
    await edit.getByRole('button', { name: 'Save' }).click();
    await reauth(ownerPage, password, 3000, ownerSecret);
    await expect(edit).toBeHidden({ timeout: 30_000 });

    const adminPage = await newPage();
    await signInAccount(adminPage, other, password);
    await openUsers(adminPage);
    // A new admin first takes up the organization key the owner shared with them.
    const activate = adminPage.getByRole('dialog').filter({ hasText: 'Activate organization key' });
    if (await activate.waitFor({ timeout: 15_000 }).then(() => true, () => false)) {
        await activate.getByRole('button', { name: 'Activate', exact: true }).click();
        await reauth(adminPage, password);
        await expect(activate).toBeHidden({ timeout: 30_000 });
    }
    // No reset on the owner's row.
    await openActions(adminPage, owner);
    await expect(resetItem(adminPage)).toHaveCount(0);
    await shot(adminPage, 'admin-owner-row');
    await adminPage.keyboard.press('Escape');

    // On a member's row the item is there, but the server refuses an admin without two-factor.
    await openActions(adminPage, member);
    await resetItem(adminPage).click();
    const refused = adminPage.waitForResponse((r) => /\/2fa-reset$/.test(new URL(r.url()).pathname), { timeout: 30_000 });
    await adminPage
        .getByRole('dialog')
        .filter({ hasText: 'Reset two-factor authentication?' })
        .getByRole('button', { name: 'Reset', exact: true })
        .click();
    const response = await refused;
    expect(response.status()).toBe(422);
    expect(await response.text()).toContain('Set up two-factor authentication on your own account first');
    await expect(adminPage.getByText('Set up two-factor authentication on your own account first').first()).toBeVisible({
        timeout: 15_000,
    });
    await shot(adminPage, 'admin-refused');

    // The member's new authenticator still works.
    const check = await newPage();
    await signInAccount(check, member, password, memberSecret);
});
