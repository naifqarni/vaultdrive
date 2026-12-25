/**
 * The Account app's "Outside sharing" page (web/outside-sharing), driven against the server:
 * two organizations' administrators link their organizations with a link code, one of them
 * changes the sharing policy, and a guest of the organization is listed and removed.
 *
 *   API_TARGET=http://127.0.0.1:8099 PORT=4199 \
 *   E2E_USERNAME=alice E2E_PASSWORD=... E2E_PEER_USERNAME=mallory E2E_PEER_PASSWORD=... \
 *   E2E_GUEST_SQL_DB=/path/to/data/drive.db \
 *   npx playwright test tests/outside-sharing.spec.ts --reporter=list
 *
 * Both accounts must be administrators of an organization or able to set one up (multi-user
 * support), on different organizations. With E2E_GUEST_SQL_DB (a SQLite data directory's
 * database, local servers only) the test adds a guest row for the first organization, since a
 * real guest needs an invitation email. Screenshots go to test-results/outside-sharing/.
 */
import { type Page, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const admin = { user: process.env.E2E_USERNAME || '', pass: process.env.E2E_PASSWORD || '' };
const peer = { user: process.env.E2E_PEER_USERNAME || '', pass: process.env.E2E_PEER_PASSWORD || '' };
const guestDB = process.env.E2E_GUEST_SQL_DB || '';
const run = Date.now().toString(36);
const shots = join(dirname(fileURLToPath(import.meta.url)), '..', 'test-results', 'outside-sharing');

test.describe.configure({ mode: 'serial' });
test.skip(!admin.user || !peer.user, 'set E2E_USERNAME/E2E_PASSWORD and E2E_PEER_USERNAME/E2E_PEER_PASSWORD');

const reauth = async (page: Page, pass: string) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: 'Authenticate' });
    if (!(await button.waitFor({ timeout: 6000 }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(pass);
    await button.click();
    await button.waitFor({ state: 'detached', timeout: 30_000 });
};

const signIn = async (page: Page, who: { user: string; pass: string }) => {
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(who.user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(who.pass);
    await page.keyboard.press('Enter');
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
};

const setUpOrganization = async (page: Page, who: { user: string; pass: string }, name: string) => {
    await page.goto(`${accountURL}/u/0/drive/multi-user-support`);
    const enable = page.getByRole('button', { name: /^(Set up organization|Enable multi-user support)$/ });
    const users = page.getByRole('link', { name: /^Users( and addresses)?$/ });
    await expect(enable.or(users).first()).toBeVisible({ timeout: 30_000 });
    if (await enable.isVisible()) {
        await enable.click();
        await reauth(page, who.pass);
        await page.locator('#organization-name').fill(name);
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated')).toBeVisible({ timeout: 30_000 });
    }
};

const openPage = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/outside-sharing`);
    await expect(page.getByTestId('outside-sharing-policy')).toBeVisible({ timeout: 30_000 });
};

test('admins link their organizations, set the policy and remove a guest', async ({ browser }) => {
    test.setTimeout(240_000);
    mkdirSync(shots, { recursive: true });
    const a = await (await browser.newContext({ viewport: { width: 1400, height: 900 } })).newPage();
    const b = await (await browser.newContext({ viewport: { width: 1400, height: 900 } })).newPage();
    const errors: string[] = [];
    for (const p of [a, b]) {
        p.on('response', (r) => {
            if (r.url().includes('/organizations/') && r.status() >= 400) {
                errors.push(`${r.status()} ${r.request().method()} ${r.url()}`);
            }
        });
    }

    await signIn(a, admin);
    await setUpOrganization(a, admin, `Acme ${run}`);
    await signIn(b, peer);
    await setUpOrganization(b, peer, `Rival ${run}`);

    // The sidebar has the page; the default policy lets guests and linked organizations in.
    await openPage(a);
    await expect(a.getByRole('link', { name: 'Outside sharing' })).toBeVisible();
    await expect(a.getByLabel('Guests and linked organizations')).toBeChecked();

    // A link code from Acme, entered by Rival's administrator.
    await a.getByTestId('outside-sharing-new-code').click();
    const code = (await a.getByTestId('outside-sharing-code').textContent())?.trim() || '';
    expect(code).toMatch(/^vdlink-/);
    await expect(a.getByTestId('outside-sharing-links')).toContainText('Waiting for the other administrator');
    await openPage(b);
    await b.getByTestId('outside-sharing-accept-code').fill(code);
    await b.getByRole('button', { name: 'Link', exact: true }).click();
    await expect(b.getByText('Organizations linked')).toBeVisible({ timeout: 15_000 });
    await expect(b.getByTestId('outside-sharing-links')).toContainText(/Acme /);
    await openPage(a);
    await expect(a.getByTestId('outside-sharing-links')).toContainText(/Rival /);
    await expect(a.getByTestId('outside-sharing-links')).toContainText('Linked');

    // Linked organizations only.
    await a.getByText('Linked organizations only', { exact: true }).click();
    await expect(a.getByText('Sharing policy saved')).toBeVisible({ timeout: 15_000 });
    await openPage(a);
    await expect(a.getByLabel('Linked organizations only')).toBeChecked();

    // A guest of Acme (added straight to the database: a real one needs an invitation email).
    if (guestDB) {
        const script = `
import sqlite3, sys, time
db = sqlite3.connect(sys.argv[1])
org = db.execute("SELECT tenant_id FROM users WHERE name=?", (sys.argv[2],)).fetchone()[0]
gid = "guest-" + sys.argv[3]
email = "gina-" + sys.argv[3] + "@outside.test"
now = int(time.time())
db.execute("INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created,tenant_id,guest_of) VALUES(?,?,?,?,?,'',0,?,?,?)",
    (gid, "guest:" + org + ":" + email, "gina", b"0" * 10, b"0" * 256, now, org, org))
db.execute("INSERT INTO addresses(id,user_id,email,ord) VALUES(?,?,?,1)", ("addr-" + gid, gid, "guest:" + org + ":" + email))
db.commit()
`;
        execFileSync('python3', ['-c', script, guestDB, admin.user, run]);
        await openPage(a);
        const guests = a.getByTestId('outside-sharing-guests');
        await expect(guests).toContainText(`gina-${run}@outside.test`);
        await a.screenshot({ path: join(shots, 'outside-sharing.png'), fullPage: true });
        await guests.getByRole('button', { name: 'Remove' }).click();
        await a.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
        await expect(a.getByText('No guests yet.')).toBeVisible({ timeout: 15_000 });
    } else {
        await a.screenshot({ path: join(shots, 'outside-sharing.png'), fullPage: true });
    }

    // Unlink from Rival's side; Acme sees it gone. Policy back to the default.
    await openPage(b);
    await b.getByTestId('outside-sharing-links').getByRole('button', { name: 'Unlink' }).click();
    await b.getByRole('dialog').getByRole('button', { name: 'Unlink' }).click();
    await expect(b.getByTestId('outside-sharing-no-links')).toBeVisible({ timeout: 15_000 });
    await expect(b.getByTestId('outside-sharing-links')).toHaveCount(0, { timeout: 15_000 });
    await openPage(a);
    await expect(a.getByTestId('outside-sharing-links')).toHaveCount(0);
    await a.getByText('Guests and linked organizations', { exact: true }).click();
    await expect(a.getByText('Sharing policy saved')).toBeVisible({ timeout: 15_000 });

    expect(errors).toEqual([]);
});
