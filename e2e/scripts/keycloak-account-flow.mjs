// Single sign-on through Proton's real Account app and a real Keycloak, in a headless browser.
//
// A person types their address on the Account app's sign-in page, is sent to Keycloak, signs in
// there and comes back. The first time, the app has them join the organization and choose a
// backup password, then opens Drive. On a later run (a browser the account has not used) the
// app asks to approve the new device, and the backup password lets them in.
//
// Before running it (docs/admin.md, "Setting up Keycloak"):
//   - the server under test with an organization whose key and identity are set up
//     (tests/multi-user.spec.ts, steps a and b, do that) and a provider for the address's domain;
//   - serve-client.mjs serving the Account app and Drive built with E2E_APP_MODE=sso;
//   - a Keycloak realm with a client that accepts <account URL>/api/auth/sso/callback.
//
//   E2E_ACCOUNT_URL    default http://account.vaultdrive.localhost:4173
//   E2E_SSO_EMAIL      default bob@acme.test
//   E2E_SSO_USER, E2E_SSO_PASSWORD   the Keycloak sign-in (default bob / bob-password)
//   E2E_SSO_BACKUP     the backup password to set or use
//   E2E_CHROMIUM_PATH  another Chromium binary than the one this Playwright installed
//   E2E_SHOTS          folder for screenshots (default: none)
import { chromium } from 'playwright';

const accountURL = process.env.E2E_ACCOUNT_URL || 'http://account.vaultdrive.localhost:4173';
const email = process.env.E2E_SSO_EMAIL || 'bob@acme.test';
const user = process.env.E2E_SSO_USER || 'bob';
const password = process.env.E2E_SSO_PASSWORD || 'bob-password';
const backup = process.env.E2E_SSO_BACKUP || 'bob backup password 1';
const shots = process.env.E2E_SHOTS;

const host = new URL(accountURL).hostname;
if (process.env.E2E_ALLOW_REMOTE !== '1' && !['127.0.0.1', 'localhost'].includes(host) && !host.endsWith('.localhost')) {
    throw new Error(`${accountURL} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
}

const browser = await chromium.launch({ executablePath: process.env.E2E_CHROMIUM_PATH || undefined });
const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
const page = await context.newPage();
const failed = [];
context.on('response', (r) => {
    const url = new URL(r.url());
    if (url.pathname.startsWith('/api/') && r.status() >= 400 && !/shares\/(my-files|photos)$/.test(url.pathname)) {
        failed.push(`${r.status()} ${r.request().method()} ${url.pathname}`);
    }
});
const shot = async (p, name) => shots && p.screenshot({ path: `${shots}/${name}.png` });

try {
    await page.goto(`${accountURL}/drive`);
    await page.fill('#username', email);
    const keycloak = context.waitForEvent('page');
    await page.keyboard.press('Enter');
    const login = await keycloak;
    await login.waitForSelector('#password');
    if (await login.locator('#username').count()) {
        await login.fill('#username', user);
    }
    await login.fill('#password', password);
    await shot(login, 'keycloak');
    await login.click('#kc-login');

    const join = page.getByText('Repeat backup password');
    const device = page.getByRole('button', { name: 'Use backup password instead' });
    await join.or(device).first().waitFor({ timeout: 30000 });
    const first = await join.isVisible();
    await shot(page, first ? 'join' : 'new-device');
    if (first) {
        const fields = page.locator('input[type=password]');
        await fields.nth(0).fill(backup);
        await fields.nth(1).fill(backup);
        await page.getByRole('button', { name: 'Continue' }).click();
    } else {
        await device.click();
        await page.locator('input[type=password]').first().fill(backup);
        await page.keyboard.press('Enter');
    }
    await page.waitForResponse((r) => new URL(r.url()).pathname === '/api/drive/v2/shares/my-files' && r.status() === 200, { timeout: 60000 });
    await page.getByText('My files').first().waitFor({ timeout: 30000 });
    await shot(page, 'drive');
    console.log(`${first ? 'joined the organization' : 'signed in on a new device'} and opened Drive as ${email}`);
    if (failed.length) {
        console.log(`calls that failed:\n${failed.join('\n')}`);
        process.exitCode = 1;
    }
} finally {
    await browser.close();
}
