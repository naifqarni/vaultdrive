/**
 * Multi-user support (Proton organizations), driven through Proton's Account web app against
 * the server under test: the admin sets up the organization, adds a sub-user, edits it, the
 * sub-user signs in to Drive, and the admin removes it again.
 *
 * Run it on its own (the Account app is served on account.vaultdrive.localhost):
 *
 *   PORT=4183 E2E_BASE_URL=http://127.0.0.1:4183 API_TARGET=http://127.0.0.1:8096 \
 *   E2E_USERNAME=muadmin E2E_PASSWORD=... \
 *   npx playwright test tests/multi-user.spec.ts --reporter=list
 *
 * The admin account must be on the server's own domain and must not be in an organization
 * yet, or already be its admin (then setup is skipped). Each run adds and removes its own
 * user, bob-<run>. Results go to results/multi-user.md (one line per step, with the API
 * calls the client made and the body of every failing one), screenshots to
 * test-results/multi-user/.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { handleOnboarding, row } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const driveURL = process.env.E2E_DRIVE_URL || `http://drive.vaultdrive.localhost:${port}`;

// The flows create and delete users. Refuse anything but this machine, as the config does
// for API_TARGET and E2E_BASE_URL.
if (process.env.E2E_ALLOW_REMOTE !== '1') {
    for (const url of [accountURL, driveURL]) {
        const host = new URL(url).hostname;
        if (!['127.0.0.1', 'localhost', '[::1]', '::1'].includes(host) && !host.endsWith('.localhost')) {
            throw new Error(`${url} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
        }
    }
}

const run = Date.now().toString(36);
const member = {
    name: `Bob ${run}`,
    renamed: `Bob Edited ${run}`,
    local: `bob-${run}`,
    password: process.env.E2E_MEMBER_PASSWORD || `member-${run}-${Math.random().toString(36).slice(2)}`,
};
let domain = '';
const memberEmail = () => `${member.local}@${domain}`;

const here = dirname(fileURLToPath(import.meta.url));
const shotsDir = join(here, '..', 'test-results', 'multi-user');
const resultsFile = join(here, '..', 'results', 'multi-user.md');

interface Call {
    method: string;
    path: string;
    status: number;
    body?: string;
    request?: string;
}
interface Step {
    title: string;
    result: 'pass' | 'fail' | 'not run';
    reason?: string;
    calls: Call[];
    toasts: string[];
}
const steps: Step[] = [];
let calls: Call[] = [];
let toasts: string[] = [];

const normalize = (pathname: string) =>
    pathname
        .replace(/^\/api/, '')
        .split('/')
        .map((s) => (/^[A-Za-z0-9_\-=]{16,}$/.test(s) || /^\d+$/.test(s) ? '{id}' : s))
        .join('/');

// Proof fields and key material are not worth keeping in a report.
const redact = (body: string | null) =>
    (body || '')
        .replace(/"(ClientProof|ClientEphemeral|SRPSession|Verifier|Salt|PrivateKey|Token|TokenKeyPacket|Signature|OrgSignature)":"[^"]*"/g, '"$1":"…"')
        .slice(0, 600);

const watch = (page: Page) => {
    page.on('response', async (response) => {
        const url = new URL(response.url());
        if (!url.pathname.startsWith('/api/') || /telemetry|metrics|stats\/multiple/.test(url.pathname)) {
            return;
        }
        const call: Call = { method: response.request().method(), path: normalize(url.pathname), status: response.status() };
        calls.push(call);
        if (call.status >= 400) {
            call.body = await response.text().then((t) => t.trim().slice(0, 400), () => '');
            call.request = redact(response.request().postData());
        }
    });
};

const shot = (page: Page, name: string) =>
    page.screenshot({ path: join(shotsDir, `${String(steps.length + 1).padStart(2, '0')}-${name}.png`) }).catch(() => {});

/** Error toasts the app shows ("Unknown endpoint", "Not found", ...). */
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

/** Answers the "Verify it's you" password prompt if it shows up. */
const reauth = async (page: Page, timeout = 6000) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: 'Authenticate' });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return false;
    }
    await prompt.getByPlaceholder('Password').fill(password);
    await button.click();
    await button.waitFor({ state: 'detached', timeout: 30_000 });
    return true;
};

const signInAccount = async (page: Page, user: string, pass: string) => {
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(pass);
    await page.keyboard.press('Enter');
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
};

let orgSetUpThisRun = false;
const adminStorageChecked = () => orgSetUpThisRun;

const openUsers = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/users-addresses`);
    await expect(page.getByRole('button', { name: 'Add user', exact: true })).toBeVisible({ timeout: 30_000 });
};

const memberRow = (page: Page) => page.getByRole('row').filter({ hasText: memberEmail() });

const memberAction = async (page: Page, action: RegExp) => {
    await memberRow(page).getByRole('button', { name: /actions/i }).click();
    await page.getByRole('button', { name: action }).first().click();
};

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD (an admin on the server domain)');

let browser: Browser;
let context: BrowserContext;
let page: Page;

test.beforeAll(async ({ browser: b }) => {
    browser = b;
    mkdirSync(shotsDir, { recursive: true });
    context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    page = await context.newPage();
    watch(page);
});

test.beforeEach(() => {
    calls = [];
    toasts = [];
});

test.afterEach(async ({}, testInfo) => {
    await collectToasts(page);
    await shot(page, testInfo.title.replace(/\W+/g, '-').toLowerCase());
    steps.push({
        title: testInfo.title,
        result: testInfo.status === 'passed' ? 'pass' : testInfo.status === 'skipped' ? 'not run' : 'fail',
        reason: testInfo.error?.message?.split('\n')[0],
        calls,
        toasts,
    });
});

test.afterAll(async () => {
    await context?.close();
    const lines = [
        '# Multi-user support with the Account web app',
        '',
        `Run ${new Date().toISOString()} by \`e2e/tests/multi-user.spec.ts\`. Sub-user: \`${member.local}@${domain || '…'}\`.`,
        '',
        '| Step | Result | Notes |',
        '| --- | --- | --- |',
        ...steps.map((s) => `| ${s.title} | ${s.result} | ${[s.reason, ...s.toasts.map((t) => `toast: ${t}`)].filter(Boolean).join('; ').replace(/\|/g, '\\|')} |`),
        '',
    ];
    for (const s of steps) {
        const unique = new Map<string, { call: Call; count: number }>();
        for (const call of s.calls) {
            const key = `${call.method} ${call.path} ${call.status}`;
            const entry = unique.get(key);
            if (entry) {
                entry.count++;
            } else {
                unique.set(key, { call, count: 1 });
            }
        }
        lines.push(`## ${s.title}: ${s.result}`, '', '| Call | Status | Count |', '| --- | --- | --- |');
        for (const { call, count } of unique.values()) {
            lines.push(`| \`${call.method} ${call.path}\` | ${call.status} | ${count} |`);
        }
        const failing = s.calls.filter((c) => c.status >= 400);
        if (failing.length) {
            lines.push('', 'Failing responses:', '');
            for (const c of failing) {
                lines.push(`- \`${c.method} ${c.path}\` ${c.status}: \`${c.body}\`${c.request ? ` (request \`${c.request}\`)` : ''}`);
            }
        }
        lines.push('');
    }
    mkdirSync(dirname(resultsFile), { recursive: true });
    writeFileSync(resultsFile, lines.join('\n'));
});

test('a. admin signs in', async () => {
    await signInAccount(page, username, password);
    // The server's domain, which new users' addresses go on.
    // (Asked from the page: Node does not resolve *.localhost names.)
    domain = await page.evaluate(async () => {
        const res = await fetch('/api/core/v4/domains/available?Type=login', { headers: { 'x-pm-appversion': 'web-account@5.0.999.999' } });
        return (await res.json()).Domains[0];
    });
    expect(domain).toBeTruthy();
});

test('b. set up the organization', async () => {
    await page.goto(`${accountURL}/u/0/drive/multi-user-support`);
    const enable = page.getByRole('button', { name: 'Enable multi-user support' });
    const users = page.getByRole('link', { name: 'Users and addresses' });
    await expect(enable.or(users).first()).toBeVisible({ timeout: 30_000 });
    if (await enable.isVisible()) {
        orgSetUpThisRun = true;
        await enable.click();
        await reauth(page);
        await page.locator('#organization-name').fill(`Vault Org ${run}`);
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        // Storage for the admin: 7 GB of the organization's pool. The app saves it with
        // PUT core/v4/members/{id}/quota before it says the organization is active, so wait
        // for that before leaving the page.
        const storage = page.getByRole('dialog').filter({ hasText: 'Allocate storage' });
        await expect(storage).toBeVisible();
        await storage.locator('input[id^=id-]').first().fill('7');
        await storage.getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated')).toBeVisible({ timeout: 30_000 });
        await expect(storage).toBeHidden({ timeout: 30_000 });
    }
    await openUsers(page);
    const self = page.getByRole('row').filter({ hasText: username });
    await expect(self).toBeVisible();
    if (adminStorageChecked()) {
        await expect(self).toContainText('7.00 GB');
    }
});

test('c. add a user', async () => {
    await page.getByRole('button', { name: 'Add user', exact: true }).click();
    const dialog = page.getByRole('dialog').filter({ hasText: 'Add new user' });
    await dialog.locator('#name').fill(member.name);
    await dialog.locator('#address').fill(member.local);
    await dialog.getByRole('button', { name: 'Create password instead' }).click();
    await dialog.locator('#password').fill(member.password);
    await dialog.locator('#password-repeat').fill(member.password);
    await dialog.locator('input[id^=id-]').first().fill('2');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(page);
    await expect(memberRow(page)).toBeVisible({ timeout: 60_000 });
    await expect(memberRow(page)).toContainText('2.00 GB');
});

test('d. edit the user (name, storage, admin and back)', async () => {
    await memberAction(page, /^Edit/);
    let dialog = page.getByRole('dialog').filter({ hasText: 'Edit user' });
    await dialog.locator('#name').fill(member.renamed);
    await dialog.locator('input[id^=id-]').first().fill('3');
    // The role changes as soon as the toggle flips (after the password prompt), the rest
    // on Save.
    await dialog.locator('label[for=admin-toggle]').first().click();
    await reauth(page);
    await expect(dialog.locator('#admin-toggle')).toBeChecked({ timeout: 30_000 });
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(page, 3000);
    await expect(dialog).toBeHidden({ timeout: 30_000 });
    await expect(memberRow(page)).toContainText('Admin', { timeout: 30_000 });
    await expect(memberRow(page)).toContainText(member.renamed);
    await expect(memberRow(page)).toContainText('3.00 GB');
    // The address is on the organization's domain, not "orphan".
    await memberAction(page, /^Edit/);
    dialog = page.getByRole('dialog').filter({ hasText: 'Edit user' });
    await expect(dialog.getByText(memberEmail())).toBeVisible();
    await expect(dialog.getByText('Orphan', { exact: false })).toHaveCount(0);

    // Back to a plain member: the app asks to confirm, then for the password.
    await dialog.locator('label[for=admin-toggle]').first().click();
    await page.getByRole('dialog').filter({ hasText: 'Change role' }).getByRole('button', { name: 'Remove' }).click();
    await reauth(page);
    await expect(dialog.locator('#admin-toggle')).not.toBeChecked({ timeout: 30_000 });
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog).toBeHidden({ timeout: 30_000 });
    await expect(memberRow(page)).toContainText('Member', { timeout: 30_000 });
});

test('e. the user signs in to Drive', async () => {
    const bob = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const bobPage = await bob.newPage();
    watch(bobPage);
    // The welcome dialog new accounts get covers the file list.
    await handleOnboarding(bobPage);
    try {
        await bobPage.goto(`${driveURL}/login`);
        await bobPage.locator('#username').fill(memberEmail());
        if (!(await bobPage.locator('#password').isVisible())) {
            await bobPage.keyboard.press('Enter');
        }
        await bobPage.locator('#password').fill(member.password);
        await bobPage.keyboard.press('Enter');
        await expect(bobPage.getByText('My files').first()).toBeVisible({ timeout: 60_000 });
        await expect(bobPage.getByText(member.renamed).first()).toBeVisible();
        await expect(bobPage.getByText(/3\.00 GB/).first()).toBeVisible();
        // Keys unlocked: no warning, and a folder can be made (it needs the address key).
        await expect(bobPage.getByText(/could not be decrypted|keys? (are|is) (inactive|locked)/i)).toHaveCount(0);
        await bobPage.getByTestId('toolbar-new-folder').click();
        await bobPage.getByTestId('input-new-folder-name').fill(`member-${run}`);
        await bobPage.getByRole('button', { name: 'Create', exact: true }).click();
        await expect(row(bobPage, `member-${run}`)).toBeVisible();
        await collectToasts(bobPage);
        await bobPage.screenshot({ path: join(shotsDir, '05-member-drive.png') });
    } finally {
        await bob.close();
    }
});

test('f. remove the user; they can no longer sign in', async () => {
    await openUsers(page);
    await memberAction(page, /^Remove/);
    await page.getByRole('dialog').filter({ hasText: 'Remove user?' }).getByRole('button', { name: 'Remove' }).click();
    await reauth(page);
    await expect(memberRow(page)).toHaveCount(0, { timeout: 30_000 });

    const bob = await browser.newContext();
    const bobPage = await bob.newPage();
    watch(bobPage);
    try {
        await bobPage.goto(`${driveURL}/login`);
        await bobPage.locator('#username').fill(memberEmail());
        if (!(await bobPage.locator('#password').isVisible())) {
            await bobPage.keyboard.press('Enter');
        }
        await bobPage.locator('#password').fill(member.password);
        const auth = bobPage.waitForResponse((r) => /\/api\/(core|auth)\/v4\/(auth\/)?info$|\/api\/(core|auth)\/v4\/auth$/.test(new URL(r.url()).pathname) && r.status() >= 400);
        await bobPage.keyboard.press('Enter');
        await auth;
        await bobPage.waitForTimeout(2000);
        await expect(bobPage.getByText('My files')).toHaveCount(0);
        await bobPage.screenshot({ path: join(shotsDir, '06-removed-member-login.png') });
    } finally {
        await bob.close();
    }
});
