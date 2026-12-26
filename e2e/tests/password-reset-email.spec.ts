/**
 * Password reset by email (internal/server/account_reset_email.go), through Proton's Account app:
 * "Forgot password?" on the sign-in page, the code mailed to the recovery email, the page that
 * says the old files stay locked, a new password, and signing in with it.
 *
 * The account's verified recovery email and its opt-in are written straight into the database
 * (E2E_RESET_SQL_DB, a SQLite data directory's drive.db, local servers only): verifying an
 * address needs its mailbox, and turning the option on needs the password, which other specs
 * cover. The server must send mail to the sink on E2E_SMTP_PORT and offer the reset:
 *
 *   VAULTDRIVE_EMAIL_PASSWORD_RESET=true VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2527 \
 *   VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@example.test scripts/start-server.sh
 *   E2E_SMTP_PORT=2527 E2E_RESET_SQL_DB=/path/to/data/drive.db E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/password-reset-email.spec.ts --reporter=list
 *
 * Needs the Account app (E2E_BUILD_ACCOUNT=1). It changes the account's password: run it on a
 * throwaway server (scripts/ci-run.sh password-reset-email). Screenshots go to
 * results/password-reset-email-*.png.
 */
import { type Page, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { ApiRecorder, signedIn, startMailSink } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const smtpPort = Number(process.env.E2E_SMTP_PORT || 0);
const db = process.env.E2E_RESET_SQL_DB || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const recoveryEmail = `${username}-recovery@outside.test`;
const newPassword = `${password} reset ${Date.now().toString(36)}`;
const results = join(dirname(fileURLToPath(import.meta.url)), '..', 'results');

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password || !smtpPort || !db, 'set E2E_USERNAME, E2E_PASSWORD, E2E_SMTP_PORT and E2E_RESET_SQL_DB (see the top of this file)');

let page: Page;
let mail: Awaited<ReturnType<typeof startMailSink>>;
const recorder = new ApiRecorder();
const failures: string[] = [];

test.beforeAll(async ({ browser }) => {
    mail = await startMailSink(smtpPort);
    page = await (await browser.newContext({ viewport: { width: 1280, height: 860 } })).newPage();
    recorder.watch(page);
    page.on('response', (r) => {
        if (r.status() >= 500 && new URL(r.url()).pathname.startsWith('/api/')) {
            failures.push(`${r.request().method()} ${new URL(r.url()).pathname} ${r.status()}`);
        }
    });
    // A verified recovery email with "Allow recovery by email" on (account_settings.go).
    const script = `
import json, sqlite3, sys
db = sqlite3.connect(sys.argv[1])
uid = db.execute("SELECT id FROM users WHERE name=?", (sys.argv[2],)).fetchone()[0]
row = db.execute("SELECT data FROM user_settings WHERE user_id=?", (uid,)).fetchone()
data = json.loads(row[0]) if row else {}
data["Email"] = {"Value": sys.argv[3], "Status": 1, "Notify": 1, "Reset": 1}
data["_emailResetOptIn"] = True
db.execute("INSERT INTO user_settings(user_id,data) VALUES(?,?) ON CONFLICT(user_id) DO UPDATE SET data=excluded.data", (uid, json.dumps(data)))
db.commit()
`;
    execFileSync('python3', ['-c', script, db, username, recoveryEmail]);
});

test.afterAll(async () => {
    await page?.context().close();
    mail?.close();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    recorder.reset();
    expect(failures, 'no 5xx from the server').toEqual([]);
});

test('forgot password: a code by email, a warning about the old files, a new password', async () => {
    test.setTimeout(240_000);
    // "Trouble signing in?" on the sign-in page leads here.
    await page.goto(`${accountURL}/reset-password`);
    await page.getByLabel('Email or username').fill(username);
    await page.getByRole('button', { name: 'Next' }).click();

    // The code page names no address (the server shows none, so it tells nobody who has an account).
    await expect(page.getByText(/a code is on its way to its recovery email/)).toBeVisible({ timeout: 60_000 });
    const code = (await mail.waitFor(recoveryEmail)).match(/code is:\s+(\d{8})/)?.[1] ?? '';
    expect(code, 'reset code in the mail').toMatch(/^\d{8}$/);
    await page.screenshot({ path: join(results, 'password-reset-email-code.png') });
    await page.getByLabel('Enter code').fill(code);
    await page.getByRole('button', { name: 'Verify' }).click();

    // The page offers the recovery phrase first (it keeps the files), then, as the account is
    // signed in elsewhere, whether that session can be used. This journey has neither.
    await page.getByRole('button', { name: "I don't have my phrase" }).click({ timeout: 60_000 });
    const sessionPrompt = page.getByText('Can you access your session in the browser?');
    const warning = page.getByText(/can't be opened for now/);
    await expect(sessionPrompt.or(warning)).toBeVisible({ timeout: 60_000 });
    if (await sessionPrompt.isVisible()) {
        await page.getByRole('button', { name: 'No', exact: true }).click();
    }

    // Before anything changes, the page says the old files stay locked.
    await expect(page.getByText(/can't be opened for now/)).toBeVisible({ timeout: 60_000 });
    await page.screenshot({ path: join(results, 'password-reset-email-warning.png') });
    await page.getByRole('button', { name: 'Continue' }).click();

    const fields = page.locator('input[type="password"]');
    await expect(fields.first()).toBeVisible({ timeout: 60_000 });
    await fields.nth(0).fill(newPassword);
    await fields.nth(1).fill(newPassword);
    await page.locator('form button[type="submit"]').last().click();

    // The client signs in with the new password (no second factor on this account).
    await page.waitForURL(/\/u\/\d|\/apps|\/login/, { timeout: 120_000 });
    if (new URL(page.url()).pathname.startsWith('/login')) {
        await page.locator('#username').fill(username);
        if (!(await page.locator('#password').isVisible())) {
            await page.keyboard.press('Enter');
        }
        await page.locator('#password').fill(newPassword);
        await page.keyboard.press('Enter');
    }
    // Either way the shipped build goes on to Drive (helpers.ts, signedIn).
    await signedIn(page);
    await page.screenshot({ path: join(results, 'password-reset-email-done.png') });

    // The recovery email is told.
    await expect.poll(() => mail.messages.some((m) => m.includes('password was reset')), { timeout: 30_000 }).toBe(true);
});

test('the old password no longer signs in', async ({ browser }) => {
    const other = await (await browser.newContext()).newPage();
    await other.goto(`${accountURL}/login`);
    await other.locator('#username').fill(username);
    if (!(await other.locator('#password').isVisible())) {
        await other.keyboard.press('Enter');
    }
    await other.locator('#password').fill(password);
    await other.keyboard.press('Enter');
    await expect(other.getByText(/Incorrect login credentials|wrong|incorrect/i).first()).toBeVisible({ timeout: 60_000 });
    await other.context().close();
});
