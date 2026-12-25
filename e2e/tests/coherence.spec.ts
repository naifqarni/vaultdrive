/**
 * The public pages hold together (web/scripts/minimal.mjs section 7): every sign-up is Drive's,
 * nothing offers "vaultdrive Mail" or a QR code sign-in, the footers carry no placeholder version
 * or links to pages the server doesn't have, the language menu offers English and Arabic, and the
 * email code at sign-up goes to the address typed on the form, which the verification step shows
 * read-only.
 *
 * Server: started with mail to this test's sink and sign-up open, then
 *
 *   VAULTDRIVE_ALLOW_SIGNUP=1 VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2590 \
 *   VAULTDRIVE_SMTP_SECURITY=none VAULTDRIVE_SMTP_FROM=drive@vaultdrive.localhost \
 *   E2E_DATA=/tmp/e2e-coherence E2E_PORT=18090 scripts/start-server.sh
 *   API_TARGET=http://127.0.0.1:18090 E2E_SMTP_PORT=2590 npx playwright test tests/coherence.spec.ts
 *
 * Needs the branded Account app (BRAND_DOMAIN=vaultdrive.localhost E2E_BUILD_ACCOUNT=1).
 * Without E2E_SMTP_PORT the sign-up test is skipped.
 */
import http from 'node:http';
import { type Server as NetServer, createServer } from 'node:net';

import { type Page, expect, test } from '@playwright/test';

const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const smtpPort = Number(process.env.E2E_SMTP_PORT || 0);
const run = Date.now().toString(36);
const shots = 'test-results/coherence';

test.describe.configure({ mode: 'serial' });

const inbox: string[] = [];
let smtp: NetServer | undefined;

test.beforeAll(async () => {
    // Asks 127.0.0.1 with the Host header: Node may not resolve *.localhost the way the browser does.
    const url = new URL(`${accountURL}/drive/signup`);
    const served = await new Promise<string>((resolve) => {
        http.get({ host: '127.0.0.1', port: url.port, path: url.pathname, headers: { host: url.host } }, (res) => {
            let body = '';
            res.on('data', (chunk) => (body += chunk));
            res.on('end', () => resolve(res.statusCode === 200 ? body : ''));
        }).on('error', () => resolve(''));
    });
    test.skip(!served.includes('<html'), 'Account app not served (build it with E2E_BUILD_ACCOUNT=1).');
    if (!smtpPort) {
        return;
    }
    await new Promise<void>((resolve, reject) => {
        smtp = createServer((sock) => {
            let data = false;
            let buf = '';
            sock.write('220 e2e ESMTP\r\n');
            sock.on('data', (chunk) => {
                buf += chunk.toString('utf8');
                for (;;) {
                    if (data) {
                        const end = buf.indexOf('\r\n.\r\n');
                        if (end < 0) {
                            return;
                        }
                        inbox.push(buf.slice(0, end));
                        buf = buf.slice(end + 5);
                        data = false;
                        sock.write('250 OK\r\n');
                        continue;
                    }
                    const nl = buf.indexOf('\r\n');
                    if (nl < 0) {
                        return;
                    }
                    const cmd = buf.slice(0, 4).toUpperCase();
                    buf = buf.slice(nl + 2);
                    if (cmd === 'EHLO' || cmd === 'HELO') {
                        sock.write('250 e2e\r\n');
                    } else if (cmd === 'DATA') {
                        data = true;
                        sock.write('354 go ahead\r\n');
                    } else if (cmd === 'QUIT') {
                        sock.end('221 bye\r\n');
                    } else {
                        sock.write('250 OK\r\n');
                    }
                }
            });
        });
        smtp.once('error', reject);
        smtp.listen(smtpPort, '127.0.0.1', () => resolve());
    });
});

test.afterAll(() => {
    smtp?.close();
});

const codeFor = async (to: string, after: number) => {
    for (let i = 0; i < 120; i++) {
        for (const mail of inbox.slice(after)) {
            if (mail.toLowerCase().includes(to.toLowerCase())) {
                const m = mail.match(/Subject:[^\r\n]*?\b(\d{6})\b/);
                if (m) {
                    return m[1];
                }
            }
        }
        await new Promise((r) => setTimeout(r, 500));
    }
    throw new Error(`no code mailed to ${to}`);
};

const settle = async (page: Page) => {
    await expect(page.locator('#password')).toBeVisible({ timeout: 60_000 });
};

test('every sign-up is Drive\'s, with no Mail in it', async ({ page }) => {
    for (const path of ['/signup', '/mail/signup', '/calendar/signup', '/docs/signup']) {
        await page.goto(`${accountURL}${path}`);
        await page.waitForURL(/\/drive\/signup/, { timeout: 60_000 });
        await settle(page);
        await expect(page.getByText(/Mail/)).toHaveCount(0);
        await expect(page.getByText('Get a new encrypted email address')).toHaveCount(0);
    }
    await expect(page.getByText('Sign up with a username instead')).toBeVisible();
    await expect(page.getByText('By continuing, you agree')).toHaveCount(0);
    await page.screenshot({ path: `${shots}/signup.png` });
});

test('sign-in: no version, no dead links, no QR code, two languages', async ({ page }) => {
    await page.goto(`${accountURL}/login`);
    await expect(page.locator('#username')).toBeVisible({ timeout: 60_000 });
    await expect(page.getByText(/Version \d/)).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Terms' })).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Privacy policy' })).toHaveCount(0);
    // The logo is a picture, not a link to the brand's product pages.
    await expect(page.locator('header a[href*="vaultdrive.localhost/"]')).toHaveCount(0);
    await page.getByRole('button', { name: 'Trouble signing in?' }).click();
    await expect(page.getByText('Forgot password?')).toBeVisible();
    await expect(page.getByText('Sign in with QR code')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await page.getByTestId('language-dropdown').click();
    const menu = page.locator('.dropdown-content');
    await expect(menu.getByRole('button', { name: 'English' })).toBeVisible();
    await expect(menu.getByRole('button', { name: 'عربي' })).toBeVisible();
    for (const other of ['Français', 'Deutsch', 'Español (España)', '日本語']) {
        await expect(menu.getByRole('button', { name: other })).toHaveCount(0);
    }
    await page.screenshot({ path: `${shots}/signin-languages.png` });
    await page.goto(`${accountURL}/sign-in-with-another-device`);
    await page.waitForURL(/\/login/, { timeout: 30_000 });
});

test('the email code goes to the address on the form', async ({ page }) => {
    test.skip(!smtpPort, 'set E2E_SMTP_PORT and start the server with mail to it');
    const email = `e2e-coh-${run}@example.test`;
    const password = `coherence ${run}`;
    await page.goto(`${accountURL}/drive/signup`);
    await settle(page);
    const emailField = page.frameLocator('iframe[src*="Name=email"]').locator('#email');
    await emailField.fill(email);
    await page.locator('#password').fill(password);
    const confirm = page.locator('#password-confirm');
    if (await confirm.isVisible().catch(() => false)) {
        await confirm.fill(password);
    }
    const before = inbox.length;
    await page.getByRole('button', { name: /^(Start using|Create account$)/ }).click();
    const verify = page.getByRole('dialog', { name: 'Human verification' });
    await expect(verify).toBeVisible({ timeout: 60_000 });
    const box = verify.getByRole('textbox', { name: 'Email address' });
    await expect(box).toHaveValue(email);
    await expect(box).toHaveAttribute('readonly', '');
    await page.screenshot({ path: `${shots}/verify-email-locked.png` });
    await verify.getByRole('button', { name: 'Get verification code' }).click();
    const code = await codeFor(email, before);
    await verify.getByRole('textbox', { name: 'Verification code' }).fill(code);
    await verify.getByRole('button', { name: 'Verify' }).click();
    // The next step (no recovery phrase at sign-up: web/scripts/pqc-default.mjs).
    await expect(page.getByRole('textbox', { name: 'Display name' })).toBeVisible({ timeout: 60_000 });
});

test('phone: the language button is the globe alone', async ({ browser }) => {
    const page = await (await browser.newContext({ viewport: { width: 375, height: 812 } })).newPage();
    await page.goto(`${accountURL}/login`);
    await expect(page.locator('#username')).toBeVisible({ timeout: 60_000 });
    const button = page.getByTestId('language-dropdown');
    await expect(button.locator('svg').first()).toBeVisible();
    await expect(button.locator('span[lang]')).toBeHidden();
    await page.screenshot({ path: `${shots}/phone-signin.png` });
    await page.context().close();
});
