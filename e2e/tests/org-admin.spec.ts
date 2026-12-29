/**
 * Organization administration and a user's own security settings, driven through Proton's
 * Account and Drive web apps against the server under test. It goes past multi-user.spec.ts
 * (set up, add, edit, remove, invite):
 *
 *   - the admin changes a member's storage and the member sees it in Drive;
 *   - the member fills their storage: the server refuses the upload with the error Drive
 *     shows as "Out of storage space", and nothing of it is kept;
 *   - the admin makes the member an admin, who then manages users themselves;
 *   - the admin revokes the member's sessions: their open apps are signed out;
 *   - the member's own settings: change the password and sign in with the new one, list and
 *     revoke sessions, two-factor authentication with an authenticator app (codes computed
 *     here), a recovery phrase, and signing out everywhere.
 *
 * Run it on its own, with an admin on the server's own domain (see multi-user.spec.ts):
 *
 *   API_TARGET=http://127.0.0.1:8084 PORT=4184 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/org-admin.spec.ts --reporter=list
 *
 * Each run adds and removes its own users (carol-<run>, dave-<run>). Errors the apps log in
 * the browser console and failing API calls are collected per step and reported at the end,
 * in results/org-admin.md; screenshots go to test-results/org-admin/.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { createHmac } from 'node:crypto';
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { handleOnboarding, row, signedIn } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const driveURL = process.env.E2E_DRIVE_URL || `http://drive.vaultdrive.localhost:${port}`;

if (process.env.E2E_ALLOW_REMOTE !== '1') {
    for (const url of [accountURL, driveURL]) {
        const host = new URL(url).hostname;
        if (!['127.0.0.1', 'localhost', '[::1]', '::1'].includes(host) && !host.endsWith('.localhost')) {
            throw new Error(`${url} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
        }
    }
}

const run = Date.now().toString(36);
const memberDomain = process.env.E2E_MEMBER_DOMAIN || 'example.com';
const carol = {
    name: `Carol ${run}`,
    email: `carol-${run}@${memberDomain}`,
    password: `carol-${run}-${Math.random().toString(36).slice(2)}`,
    newPassword: `carol-new-${run}-${Math.random().toString(36).slice(2)}`,
    adminPassword: `carol-admin-${run}-${Math.random().toString(36).slice(2)}`,
};
const dave = {
    name: `Dave ${run}`,
    email: `dave-${run}@${memberDomain}`,
    password: `dave-${run}-${Math.random().toString(36).slice(2)}`,
};

const here = dirname(fileURLToPath(import.meta.url));
const shotsDir = join(here, '..', 'test-results', 'org-admin');
const resultsFile = join(here, '..', 'results', 'org-admin.md');

// ---- TOTP (RFC 6238, SHA-1, 30 s, 6 digits), as an authenticator app computes it ----

const base32Decode = (s: string) => {
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
    let bits = '';
    for (const ch of s.replace(/=+$/, '').toUpperCase().replace(/\s/g, '')) {
        const v = alphabet.indexOf(ch);
        if (v < 0) {
            throw new Error(`not base32: ${ch}`);
        }
        bits += v.toString(2).padStart(5, '0');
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
    const value = (mac.readUInt32BE(offset) & 0x7fffffff) % 1_000_000;
    return value.toString().padStart(6, '0');
};

// The server takes each step's code once. Use the first step after the last one used, which
// it accepts up to one step ahead of now; wait when even that is used.
let lastStep = 0;
const freshCode = async (secret: string) => {
    for (;;) {
        const now = Math.floor(Date.now() / 1000 / 30);
        const step = Math.max(now, lastStep + 1);
        if (step <= now + 1 && (step === now || Date.now() / 1000 - now * 30 < 25)) {
            lastStep = step;
            return totpAt(secret, step);
        }
        await new Promise((r) => setTimeout(r, 1000));
    }
};

// ---- reporting: API calls, toasts and console errors per step ----

interface Call {
    method: string;
    path: string;
    status: number;
    body?: string;
}
interface Step {
    title: string;
    result: 'pass' | 'fail' | 'not run';
    reason?: string;
    calls: Call[];
    toasts: string[];
    console: string[];
}
const steps: Step[] = [];
let calls: Call[] = [];
let toasts: string[] = [];
let consoleErrors: string[] = [];

const normalize = (pathname: string) =>
    pathname
        .replace(/^\/api/, '')
        .split('/')
        .map((s) => (/^[A-Za-z0-9_\-=]{16,}$/.test(s) || /^\d+$/.test(s) ? '{id}' : s))
        .join('/');

const watch = (page: Page) => {
    page.on('response', async (response) => {
        const url = new URL(response.url());
        if (!url.pathname.startsWith('/api/') || /telemetry|metrics|stats\/multiple/.test(url.pathname)) {
            return;
        }
        const call: Call = { method: response.request().method(), path: normalize(url.pathname), status: response.status() };
        calls.push(call);
        if (call.status >= 400) {
            call.body = await response.text().then((t) => t.trim().slice(0, 300), () => '');
        }
    });
    page.on('console', (msg) => {
        if (msg.type() === 'error') {
            const text = msg.text().slice(0, 300);
            // Requests the browser itself reports as failed are already listed as calls,
            // and Proton's own hosts are unreachable from the rig.
            if (!/Failed to load resource|proton\.me|ERR_TUNNEL|ERR_CONNECTION/.test(text) && !consoleErrors.includes(text)) {
                consoleErrors.push(text);
            }
        }
    });
    page.on('pageerror', (err) => {
        const text = `pageerror: ${err.message}`.slice(0, 300);
        if (!consoleErrors.includes(text)) {
            consoleErrors.push(text);
        }
    });
};

const collectToasts = async (page: Page) => {
    const texts = await page
        .locator('.notification--error, .notification--warning')
        .allInnerTexts()
        .catch(() => []);
    for (const t of texts.map((x) => x.trim()).filter(Boolean)) {
        if (!toasts.includes(t)) {
            toasts.push(t);
        }
    }
};

// ---- Account app helpers ----

/** Answers the "confirm it's really you" prompt if it shows up (password, and a code with 2FA). */
const reauth = async (page: Page, pass: string, timeout = 6000, totpSecret = '') => {
    // Two variants: "Authenticate" in the older prompt, "Continue" in "Verify it's you".
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: /^(Authenticate|Continue)$/ });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return false;
    }
    await prompt.getByPlaceholder('Password').fill(pass);
    await button.click();
    if (totpSecret) {
        const code = page.getByRole('dialog').locator('#totp');
        await code.waitFor({ timeout: 15_000 });
        await code.fill(await freshCode(totpSecret));
        // Six digits submit the form by themselves; click only if it is still open.
        await page
            .getByRole('dialog')
            .getByRole('button', { name: /^(Authenticate|Continue|Submit)$/ })
            .click({ timeout: 2000 })
            .catch(() => {});
    }
    await prompt.waitFor({ state: 'detached', timeout: 30_000 });
    return true;
};

const fillSignIn = async (page: Page, user: string, pass: string) => {
    await page.locator('#username').fill(user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(pass);
    await page.keyboard.press('Enter');
};

const signInAccount = async (page: Page, user: string, pass: string, totpSecret = '') => {
    await page.goto(`${accountURL}/login`);
    await fillSignIn(page, user, pass);
    if (totpSecret) {
        await page.locator('#totp').fill(await freshCode(totpSecret));
        await page.keyboard.press('Enter');
    }
    await signedIn(page);
};

const signInDrive = async (page: Page, user: string, pass: string) => {
    await page.goto(`${driveURL}/login`);
    await fillSignIn(page, user, pass);
    // My files, the first page after sign-in.
    await expect(page.getByText(/^(My files|All files)$/).first()).toBeVisible({ timeout: 60_000 });
};

const openUsers = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/users-addresses`);
    await expect(page.getByRole('button', { name: 'Add user', exact: true })).toBeVisible({ timeout: 30_000 });
};

const userRow = (page: Page, email: string) => page.getByRole('row').filter({ hasText: email });

const userAction = async (page: Page, email: string, action: RegExp) => {
    await userRow(page, email).getByRole('button', { name: /actions/i }).click();
    await page.getByRole('button', { name: action }).first().click();
};

const addUser = async (page: Page, u: { name: string; email: string; password: string }, gb: string, pass: string) => {
    await page.getByRole('button', { name: 'Add user', exact: true }).click();
    const dialog = page.getByRole('dialog').filter({ hasText: 'Add new user' });
    await dialog.locator('#name').fill(u.name);
    await dialog.getByRole('button', { name: 'Create password instead' }).click();
    await dialog.locator('#address').fill(u.email);
    await dialog.locator('#password').fill(u.password);
    await dialog.locator('#password-repeat').fill(u.password);
    await dialog.locator('input[id^=id-]').first().fill(gb);
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(page, pass);
    await expect(userRow(page, u.email)).toBeVisible({ timeout: 60_000 });
};

const setStorage = async (page: Page, email: string, gb: string, pass: string) => {
    await userAction(page, email, /^Edit/);
    const dialog = page.getByRole('dialog').filter({ hasText: 'Edit user' });
    await dialog.locator('input[id^=id-]').first().fill(gb);
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(page, pass, 3000);
    await expect(dialog).toBeHidden({ timeout: 30_000 });
};

/** The members list as the admin's app loads it. */
const fetchMembers = async (page: Page) => {
    const response = page.waitForResponse((r) => /\/api\/core\/v4\/members(\?|$)/.test(r.url()) && r.status() === 200);
    await openUsers(page);
    const { Members } = (await (await response).json()) as {
        Members: { ID: string; Name: string; UsedSpace: number; MaxSpace: number; Role: number }[];
    };
    return Members;
};

/** True once the page has been sent back to a sign-in form. */
const isSignedOut = async (page: Page, url: string) => {
    await page.goto(url);
    return page
        .locator('#username')
        .waitFor({ timeout: 30_000 })
        .then(() => true, () => false);
};

// ---- the steps ----

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD (an admin on the server domain)');

let browser: Browser;
let admin: BrowserContext;
let page: Page;
const contexts: BrowserContext[] = [];
let carolDrive: Page;
let carolAccount: Page;
let totpSecret = '';
const bigFile = join(tmpdir(), `vaultdrive-quota-${run}.bin`);

const newPage = async (viewport = { width: 1400, height: 900 }) => {
    const ctx = await browser.newContext({ viewport });
    contexts.push(ctx);
    const p = await ctx.newPage();
    watch(p);
    await handleOnboarding(p);
    return p;
};

test.beforeAll(async ({ browser: b }) => {
    browser = b;
    mkdirSync(shotsDir, { recursive: true });
    admin = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    page = await admin.newPage();
    watch(page);
});

test.beforeEach(() => {
    calls = [];
    toasts = [];
    consoleErrors = [];
});

test.afterEach(async ({}, testInfo) => {
    for (const ctx of [admin, ...contexts]) {
        for (const p of ctx.pages()) {
            await collectToasts(p);
        }
    }
    const name = `${String(steps.length + 1).padStart(2, '0')}-${testInfo.title.replace(/\W+/g, '-').toLowerCase()}`;
    await page.screenshot({ path: join(shotsDir, `${name}.png`) }).catch(() => {});
    steps.push({
        title: testInfo.title,
        result: testInfo.status === 'passed' ? 'pass' : testInfo.status === 'skipped' ? 'not run' : 'fail',
        reason: testInfo.error?.message?.split('\n')[0],
        calls,
        toasts,
        console: consoleErrors,
    });
});

test.afterAll(async () => {
    test.setTimeout(120_000);
    // Leave the organization as it was: remove this run's users.
    try {
        await openUsers(page);
        for (const email of [dave.email, carol.email]) {
            if (await userRow(page, email).count()) {
                await userAction(page, email, /^Remove/);
                await page.getByRole('dialog').filter({ hasText: 'Remove user?' }).getByRole('button', { name: 'Remove' }).click();
                await reauth(page, password);
                await expect(userRow(page, email)).toHaveCount(0, { timeout: 30_000 });
            }
        }
    } catch (e) {
        console.warn(`cleanup failed: ${e}`);
    }
    rmSync(bigFile, { force: true });
    for (const ctx of contexts) {
        await ctx.close().catch(() => {});
    }
    await admin?.close();
    const lines = [
        '# Organization administration and security settings',
        '',
        `Run ${new Date().toISOString()} by \`e2e/tests/org-admin.spec.ts\`. Users: \`${carol.email}\`, \`${dave.email}\`.`,
        '',
        '| Step | Result | Notes |',
        '| --- | --- | --- |',
        ...steps.map((s) => `| ${s.title} | ${s.result} | ${[s.reason, ...s.toasts.map((t) => `toast: ${t}`)].filter(Boolean).join('; ').replace(/\|/g, '\\|')} |`),
        '',
    ];
    for (const s of steps) {
        const failing = s.calls.filter((c) => c.status >= 400);
        if (!failing.length && !s.console.length) {
            continue;
        }
        lines.push(`## ${s.title}`, '');
        for (const c of failing) {
            lines.push(`- \`${c.method} ${c.path}\` ${c.status}: \`${c.body}\``);
        }
        for (const e of s.console) {
            lines.push(`- console: \`${e.replace(/`/g, "'")}\``);
        }
        lines.push('');
    }
    mkdirSync(dirname(resultsFile), { recursive: true });
    writeFileSync(resultsFile, lines.join('\n'));
});

test('a. admin signs in; the organization is set up', async () => {
    await signInAccount(page, username, password);
    await page.goto(`${accountURL}/u/0/drive/multi-user-support`);
    const enable = page.getByRole('button', { name: /^(Set up organization|Enable multi-user support)$/ });
    const users = page.getByRole('link', { name: /^Users( and addresses)?$/ });
    await expect(enable.or(users).first()).toBeVisible({ timeout: 30_000 });
    if (await enable.isVisible()) {
        await enable.click();
        await reauth(page, password);
        await page.locator('#organization-name').fill(`Org Admin ${run}`);
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });
    }
    await openUsers(page);
});

test('b. admin adds a member with 1 GB; the member sees 1 GB in Drive', async () => {
    await addUser(page, carol, '1', password);
    await expect(userRow(page, carol.email)).toContainText(/\/ 1 GB/);
    carolDrive = await newPage();
    await signInDrive(carolDrive, carol.email, carol.password);
    await expect(carolDrive.getByText(/1\.00 GB/).first()).toBeVisible();
});

test('c. admin lowers the member storage; the member sees the new quota', async () => {
    await setStorage(page, carol.email, '0.1', password);
    const members = await fetchMembers(page);
    const m = members.find((x) => x.Name === carol.name);
    expect(m?.MaxSpace).toBe(Math.floor(0.1 * 1024 ** 3));
    await carolDrive.reload();
    await expect(carolDrive.getByText(/102\.\d+ MB|0\.10 GB|100\.00 MB/).first()).toBeVisible({ timeout: 30_000 });
    await carolDrive.screenshot({ path: join(shotsDir, 'member-new-quota.png') });
});

test('d. the member fills their storage: the upload is refused and nothing is kept', async () => {
    test.setTimeout(300_000);
    // A file larger than the 0.1 GB the member has.
    writeFileSync(bigFile, Buffer.alloc(110 * 1024 * 1024, 7));
    const refused = carolDrive.waitForResponse(
        (r) => r.status() === 422 && /\/api\/(drive|storage)/.test(new URL(r.url()).pathname),
        { timeout: 240_000 }
    );
    const [chooser] = await Promise.all([
        carolDrive.waitForEvent('filechooser'),
        carolDrive.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser.setFiles(bigFile);
    const response = await refused;
    const body = (await response.json()) as { Code: number; Error: string };
    expect(body.Code).toBe(200002);
    await expect(carolDrive.getByText('Out of storage space').first()).toBeVisible({ timeout: 60_000 });
    await carolDrive.screenshot({ path: join(shotsDir, 'member-quota-refused.png') });

    // Nothing of the refused file counts against the member, and it is not in the list.
    const members = await fetchMembers(page);
    const m = members.find((x) => x.Name === carol.name);
    expect(m?.UsedSpace ?? -1).toBeLessThan(1024 * 1024);
    await carolDrive.goto(`${driveURL}/`);
    await expect(carolDrive.getByText(/^(My files|All files)$/).first()).toBeVisible({ timeout: 60_000 });
    await carolDrive.waitForTimeout(2000);
    await expect(row(carolDrive, `vaultdrive-quota-${run}.bin`)).toHaveCount(0);

    // A file that fits still uploads.
    const [chooser2] = await Promise.all([
        carolDrive.waitForEvent('filechooser'),
        carolDrive.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser2.setFiles({ name: `fits-${run}.txt`, mimeType: 'text/plain', buffer: Buffer.from(`fits ${run}\n`) });
    await expect(row(carolDrive, `fits-${run}.txt`)).toBeVisible({ timeout: 60_000 });
});

test('e. admin makes the member an admin; they manage users themselves', async () => {
    await openUsers(page);
    await userAction(page, carol.email, /^Edit/);
    const dialog = page.getByRole('dialog').filter({ hasText: 'Edit user' });
    await dialog.locator('label[for=admin-toggle]').first().click();
    await reauth(page, password);
    await expect(dialog.locator('#admin-toggle')).toBeChecked({ timeout: 30_000 });
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(page, password, 3000);
    await expect(dialog).toBeHidden({ timeout: 30_000 });
    await expect(userRow(page, carol.email)).toContainText('Admin', { timeout: 30_000 });

    carolAccount = await newPage();
    await signInAccount(carolAccount, carol.email, carol.password);
    await openUsers(carolAccount);
    await expect(userRow(carolAccount, username)).toBeVisible();
    await addUser(carolAccount, dave, '1', carol.password);
    await expect(userRow(carolAccount, dave.email)).toContainText(/\/ 1 GB/);
    await setStorage(carolAccount, dave.email, '2', carol.password);
    await expect(userRow(carolAccount, dave.email)).toContainText(/\/ 2 GB/, { timeout: 30_000 });

    // The new user can sign in, and the first admin sees them too.
    const davePage = await newPage();
    await signInDrive(davePage, dave.email, dave.password);
    await expect(davePage.getByText(/2\.00 GB/).first()).toBeVisible();
    await openUsers(page);
    await expect(userRow(page, dave.email)).toBeVisible();

    // And removes them again.
    await userAction(carolAccount, dave.email, /^Remove/);
    await carolAccount.getByRole('dialog').filter({ hasText: 'Remove user?' }).getByRole('button', { name: 'Remove' }).click();
    await reauth(carolAccount, carol.password);
    await expect(userRow(carolAccount, dave.email)).toHaveCount(0, { timeout: 30_000 });
    expect(await isSignedOut(davePage, `${driveURL}/`)).toBe(true);
});

test('f. admin revokes the member sessions; their apps are signed out', async () => {
    await openUsers(page);
    await userAction(page, carol.email, /^Revoke sessions/);
    await expect(page.getByText(/^(Sessions revoked|Signed out of all other sessions)$/).first()).toBeVisible({ timeout: 30_000 });
    expect(await isSignedOut(carolDrive, `${driveURL}/`)).toBe(true);
    expect(await isSignedOut(carolAccount, `${accountURL}/u/0/drive/account-password`)).toBe(true);
    // The admin's own session is untouched.
    await openUsers(page);
});

test('f2. admin sets a new password for the member', async () => {
    await openUsers(page);
    await userAction(page, carol.email, /^Change password/);
    await reauth(page, password);
    const dialog = page.getByRole('dialog').filter({ hasText: 'Enter new password for user' });
    await dialog.locator('#password').fill(carol.adminPassword);
    await dialog.locator('#password-repeat').fill(carol.adminPassword);
    await dialog.getByRole('button', { name: 'Change password', exact: true }).click();
    await expect(page.getByText('Password updated').first()).toBeVisible({ timeout: 60_000 });
    // The member signs in with it, and their files are still readable.
    const fresh = await newPage();
    await signInDrive(fresh, carol.email, carol.adminPassword);
    await expect(row(fresh, `fits-${run}.txt`)).toBeVisible({ timeout: 60_000 });
    carol.password = carol.adminPassword;
});

test('g. the member changes their password and signs in with the new one', async () => {
    await signInAccount(carolAccount, carol.email, carol.password);
    await carolAccount.goto(`${accountURL}/u/0/drive/account-password`);
    await carolAccount.getByTestId('change-password-button').click();
    await reauth(carolAccount, carol.password);
    const dialog = carolAccount.getByRole('dialog').filter({ hasText: 'Change password' });
    await dialog.locator('#password').fill(carol.newPassword);
    await dialog.locator('#password-repeat').fill(carol.newPassword);
    await dialog.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(carolAccount.getByText('Password updated').first()).toBeVisible({ timeout: 60_000 });

    // The old password no longer works; the new one does, and the keys unlock with it.
    const fresh = await newPage();
    await fresh.goto(`${driveURL}/login`);
    const refused = fresh.waitForResponse((r) => /\/api\/(core|auth)\/v4\/auth$/.test(new URL(r.url()).pathname));
    await fillSignIn(fresh, carol.email, carol.password);
    expect((await refused).status()).toBeGreaterThanOrEqual(400);
    await expect(fresh.getByText(/^(My files|All files)$/)).toHaveCount(0);
    await signInDrive(fresh, carol.email, carol.newPassword);
    await expect(row(fresh, `fits-${run}.txt`)).toBeVisible({ timeout: 60_000 });
    carolDrive = fresh;
});

test('h. the member lists their sessions and revokes another one', async () => {
    await carolAccount.goto(`${accountURL}/u/0/drive/security/sessions`);
    const revoke = carolAccount.getByRole('row').getByRole('button', { name: /^(Revoke|Sign out)( session)?( of .+)?$/ });
    await expect(carolAccount.getByText(/^(Current session|This device)$/).filter({ visible: true }).first()).toBeVisible({ timeout: 30_000 });
    // This session and the Drive one.
    await expect(revoke.first()).toBeVisible();
    const before = await revoke.count();
    // A row with its own Sign out button (`has` looks inside the row, so not `revoke`, which
    // starts from the rows).
    const revocable = (client: RegExp) =>
        carolAccount
            .getByRole('row')
            .filter({ hasText: client })
            .filter({ has: carolAccount.getByRole('button', { name: /^(Revoke|Sign out)( session)?( of .+)?$/ }) });
    // Drive built the way Proton deploys it (dist-sso) signs in through the Account app: its
    // session is forked from an Account session in the same browser, and Drive forks a new one
    // from that if only its own is revoked. So revoke carolDrive's Account session, which ends
    // its Drive fork too; a standalone Drive build has only its own session to revoke.
    const sso = (await revocable(/Account for /).count()) > 0;
    // The list is newest first, so the first one is carolDrive's.
    await revocable(sso ? /Account for / : /Drive for /).first().getByRole('button', { name: /^(Revoke|Sign out)( session)?( of .+)?$/ }).click();
    await expect(carolAccount.getByText('Session revoked').first()).toBeVisible({ timeout: 30_000 });
    // The page drops only the row it revoked; read the list again to see the fork gone too.
    await carolAccount.reload();
    await expect(carolAccount.getByText(/^(Current session|This device)$/).filter({ visible: true }).first()).toBeVisible({ timeout: 30_000 });
    await expect(revocable(/Drive for /)).toHaveCount(0);
    await expect(revoke).toHaveCount(before - (sso ? 2 : 1));
    expect(await isSignedOut(carolDrive, `${driveURL}/`)).toBe(true);
});

test('i. the member turns on two-factor authentication and signs in with a code', async () => {
    test.setTimeout(240_000);
    await carolAccount.goto(`${accountURL}/u/0/drive/account-password`);
    await carolAccount.locator('label[for=twoFactorToggle]').first().click();
    await reauth(carolAccount, carol.newPassword);
    const dialog = carolAccount.getByRole('dialog').filter({ hasText: 'Set up authenticator app' });
    await dialog.getByTestId('totp:manual-button').click();
    totpSecret = (await dialog.getByTestId('totp:secret-key').innerText()).replace(/\s/g, '');
    expect(totpSecret).toMatch(/^[A-Z2-7]{16,}$/);
    await dialog.getByRole('button', { name: 'Next' }).click();
    await dialog.locator('#totp').fill(await freshCode(totpSecret));
    await dialog.getByRole('button', { name: 'Submit' }).click();
    await expect(dialog.getByTestId('totp:recovery-code').first()).toBeVisible({ timeout: 30_000 });
    await dialog.getByRole('button', { name: 'Close', exact: true }).last().click();
    await expect(carolAccount.locator('#twoFactorToggle')).toBeChecked({ timeout: 30_000 });

    // A new sign-in asks for the code; a wrong one is refused, the right one works.
    const fresh = await newPage();
    await fresh.goto(`${accountURL}/login`);
    await fillSignIn(fresh, carol.email, carol.newPassword);
    await fresh.locator('#totp').fill('000000');
    const wrong = fresh.waitForResponse((r) => /\/api\/(core|auth)\/v4\/(auth\/)?2fa$/.test(new URL(r.url()).pathname));
    await fresh.keyboard.press('Enter');
    expect((await wrong).status()).toBeGreaterThanOrEqual(400);
    await fresh.locator('#totp').fill(await freshCode(totpSecret));
    await fresh.keyboard.press('Enter');
    await signedIn(fresh);
});

test('j. the member turns two-factor authentication off again', async () => {
    test.setTimeout(240_000);
    await carolAccount.goto(`${accountURL}/u/0/drive/account-password`);
    await carolAccount.locator('label[for=twoFactorToggle]').first().click();
    await carolAccount.getByRole('dialog').getByRole('button', { name: 'Disable', exact: true }).click();
    await reauth(carolAccount, carol.newPassword, 6000, totpSecret);
    await expect(carolAccount.locator('#twoFactorToggle')).not.toBeChecked({ timeout: 30_000 });
    // Signing in no longer asks for a code.
    const fresh = await newPage();
    await signInDrive(fresh, carol.email, carol.newPassword);
});

test('j2. the member turns on the security log and sees what happened', async () => {
    await carolAccount.goto(`${accountURL}/u/0/drive/security/logs`);
    await carolAccount.locator('label[for=logs-toggle]').first().click();
    await expect(carolAccount.locator('#logs-toggle')).toBeChecked({ timeout: 30_000 });
    await carolAccount.locator('label[for=advanced-logs-toggle]').first().click();
    await expect(carolAccount.locator('#advanced-logs-toggle')).toBeChecked({ timeout: 30_000 });
    await carolAccount.getByRole('button', { name: 'Reload' }).click();
    // The newest ten, from the steps before: two-factor on, a wrong code, and off again.
    for (const text of [
        'Sign in success (awaiting second factor)',
        'Sign in failure (second factor failed)',
        'Second factor enabled (authenticator app)',
        'Second factor disabled (authenticator app)',
    ]) {
        await expect(carolAccount.getByText(text, { exact: true }).first()).toBeVisible({ timeout: 30_000 });
    }
    await expect(carolAccount.getByText('127.0.0.1').first()).toBeVisible();
    await expect(carolAccount.getByText('Unknown endpoint')).toHaveCount(0);
    await carolAccount.screenshot({ path: join(shotsDir, 'security-log.png'), fullPage: true });
});

test('k. the admin creates a recovery phrase', async () => {
    // Members the organization can recover (not private) get no recovery phrase of their
    // own in the app; the admin's own account does.
    await page.goto(`${accountURL}/u/0/drive/recovery/phrase`);
    await page.getByRole('button', { name: /^(Create recovery phrase|Generate new recovery phrase)$/ }).click();
    // A second run replaces the phrase of the first: confirm.
    await page
        .getByRole('dialog')
        .filter({ hasText: 'Deactivate current phrase?' })
        .getByRole('button', { name: 'Continue', exact: true })
        .click({ timeout: 3000 })
        .catch(() => {});
    // "Show" saves the new phrase on the server (after the password) and shows it.
    const dialog = page.getByRole('dialog').filter({ hasText: 'Download your recovery phrase' });
    // Where the browser can save the PDF kit, the dialog offers it first, and the phrase as
    // text behind "Or copy recovery phrase as text".
    const toText = dialog.getByTestId('switch-to-copy');
    await expect(dialog.getByTestId('copy-recovery-phrase').or(toText).first()).toBeVisible({ timeout: 30_000 });
    if (await toText.isVisible()) {
        await toText.click();
    }
    await dialog.getByTestId('copy-recovery-phrase').click();
    await reauth(page, password);
    const shown = dialog.getByTestId('account:recovery:generatedRecoveryPhrase');
    await expect(shown).toBeVisible({ timeout: 30_000 });
    const phrase = (await shown.innerText()).trim();
    expect(phrase.split(/\s+/)).toHaveLength(12);
    await page.screenshot({ path: join(shotsDir, 'recovery-phrase.png') });
    await dialog.getByRole('button', { name: 'Done', exact: true }).click();
    await expect(dialog).toBeHidden();

    // The app checks a phrase against the keys the server keeps for it.
    await page.getByRole('button', { name: 'Verify recovery phrase', exact: true }).click();
    const verify = page.getByRole('dialog').filter({ hasText: 'Verify your phrase' });
    await verify.locator('textarea, input').first().fill(phrase);
    await verify.getByRole('button', { name: 'Verify', exact: true }).click();
    await expect(page.getByText('Recovery phrase verified').first()).toBeVisible({ timeout: 30_000 });
});

test('l. the member signs out everywhere', async () => {
    // Two more sessions, then revoke all the others and sign out of this one.
    const drive = await newPage();
    await signInDrive(drive, carol.email, carol.newPassword);
    await carolAccount.goto(`${accountURL}/u/0/drive/security/sessions`);
    await carolAccount.getByRole('button', { name: /^(Revoke|Sign out of) all other sessions$/ }).first().click();
    await carolAccount.getByRole('dialog').getByRole('button', { name: /^(Revoke|Sign out of) all other sessions$/ }).click();
    await expect(carolAccount.getByText(/^(Sessions revoked|Signed out of all other sessions)$/).first()).toBeVisible({ timeout: 30_000 });
    await expect(carolAccount.getByRole('row').getByRole('button', { name: /^(Revoke|Sign out)( session)?( of .+)?$/ })).toHaveCount(0);
    expect(await isSignedOut(drive, `${driveURL}/`)).toBe(true);
    // Sign out of the last one from the account menu.
    await carolAccount.goto(`${accountURL}/u/0/drive/security`);
    await carolAccount.getByTestId('heading:userdropdown').click();
    await carolAccount.getByTestId('userdropdown:button:logout').click();
    await expect(carolAccount.locator('#username')).toBeVisible({ timeout: 30_000 });
    expect(await isSignedOut(carolAccount, `${accountURL}/u/0/drive/security`)).toBe(true);
});
