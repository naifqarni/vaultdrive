/**
 * Owner succession (internal/server/share_succession.go, docs/share-succession.md), through the
 * real Drive web client:
 *
 *  - E2E_SHARE_MEMBER (default bob), made an administrator here, makes a shared drive on the
 *    Shared drives page and adds E2E_SHARE_OTHER (default carol) as an editor, who accepts;
 *  - bob's account is suspended, so nobody can manage the drive any more;
 *  - the organization's administrator (E2E_USERNAME) finds it under "Needs a new manager" on the
 *    Shared drives page, picks carol, confirms, and gives their password at Drive's own prompt;
 *  - carol now manages the drive: she can list and change its members. No key moved; she
 *    already had hers.
 *
 * Accounts as for shared-drives.spec.ts (scripts/sharing-users.sh). Needs the server's SQLite
 * database (E2E_DATA, default /tmp/e2edata) to make bob an administrator and to suspend him,
 * as the operator would. Skipped unless E2E_SHARE_MEMBER is set. bob is unsuspended at the end.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';

import { handleOnboarding, row } from './helpers';

const admin = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const holderName = process.env.E2E_SHARE_MEMBER || '';
const heirName = process.env.E2E_SHARE_OTHER || 'carol';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const db = `${process.env.E2E_DATA || '/tmp/e2edata'}/drive.db`;
const run = Date.now().toString(36);
const shots = 'test-results/share-succession';
const driveName = `Succession ${run}`;

test.skip(!admin || !password || !holderName, 'set E2E_USERNAME, E2E_PASSWORD and E2E_SHARE_MEMBER');
test.describe.configure({ mode: 'serial' });

interface Person {
    name: string;
    email: string;
    context: BrowserContext;
    page: Page;
    failures: string[];
    uid: string;
}

let alice: Person;
let bob: Person;
let carol: Person;
let shareID = '';

const sql = (statement: string, ...args: string[]) =>
    execFileSync('python3', [
        '-c',
        'import sqlite3,sys; d=sqlite3.connect(sys.argv[1]); d.execute(sys.argv[2], sys.argv[3:]); d.commit()',
        db,
        statement,
        ...args,
    ]);

const signIn = async (browser: Browser, name: string): Promise<Person> => {
    const context = await browser.newContext();
    const page = await context.newPage();
    const person: Person = { name, email: `${name}@${emailDomain}`, context, page, failures: [], uid: '' };
    page.on('request', (request) => {
        const uid = request.headers()['x-pm-uid'];
        if (uid) {
            person.uid = uid;
        }
    });
    page.on('response', (response) => {
        const url = new URL(response.url());
        if (response.status() >= 500 && /^\/api\//.test(url.pathname)) {
            person.failures.push(`${response.request().method()} ${url.pathname} ${response.status()}`);
        }
    });
    await handleOnboarding(page);
    await page.goto('/login');
    await page.locator('#username').fill(name);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    return person;
};

const api = async (p: Person, method: string, path: string, data?: unknown) => {
    const response = await p.context.request.fetch(`/api/${path}`, {
        method,
        data,
        headers: { 'x-pm-uid': p.uid, 'x-pm-appversion': 'web-drive@5.0.0' },
    });
    return { status: response.status(), body: await response.json().catch(() => ({})) };
};

const shot = (p: Person, name: string) => p.page.screenshot({ path: `${shots}/${p.name}-${name}.png` }).catch(() => {});

const sharedDrives = async (page: Page) => {
    await page.goto('/');
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Shared drives' }).click();
    await expect(page).toHaveURL(/\/shared-drives/);
    await expect(page.getByTestId('shared-drives').locator('li').first().or(page.getByTestId('shared-drives-empty'))).toBeVisible({
        timeout: 30_000,
    });
};

const driveRow = (page: Page) => page.getByTestId('shared-drives').locator('li').filter({ hasText: driveName });

test.beforeAll(async ({ browser }) => {
    // bob administers the organization too, so that he can hold a drive.
    sql(`UPDATE org_members SET role=2 WHERE user_id=(SELECT id FROM users WHERE name=?)`, holderName);
    alice = await signIn(browser, admin);
    bob = await signIn(browser, holderName);
    carol = await signIn(browser, heirName);
});

test.afterAll(async () => {
    sql(`UPDATE users SET suspended=0 WHERE name=?`, holderName);
    sql(`UPDATE org_members SET role=1 WHERE user_id=(SELECT id FROM users WHERE name=?)`, holderName);
    for (const p of [alice, bob, carol]) {
        expect(p?.failures ?? []).toEqual([]);
        await p?.context.close();
    }
});

test('a holder makes a drive and adds an editor, who accepts', async () => {
    const page = bob.page;
    await sharedDrives(page);
    await page.getByTestId('shared-drive-new').click();
    await page.getByTestId('shared-drive-name').fill(driveName);
    await page.getByTestId('shared-drive-size').fill('1');
    await page.getByTestId('shared-drive-create').click();
    await expect(page.getByText('Shared drive created').first()).toBeVisible({ timeout: 30_000 });

    await driveRow(page).getByTestId('shared-drive-share').click();
    const dialog = page.getByRole('dialog');
    const input = dialog.getByPlaceholder(/Add people/).first();
    await expect(input).toBeVisible({ timeout: 30_000 });
    await input.fill(carol.email);
    await input.press('Enter');
    const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
    if (!(await roleButton.textContent())?.includes('edit')) {
        await roleButton.click();
        await page.getByRole('button', { name: /^Editor/ }).click();
    }
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    await expect(dialog.getByTestId('share-members').filter({ hasText: carol.email })).toContainText(/can edit/i, { timeout: 60_000 });

    const { body } = await api(bob, 'GET', 'drive/organization/volumes');
    shareID = body.Volumes.find((d: { Name: string }) => d.Name === driveName).ShareID;
    expect(shareID).toBeTruthy();

    await carol.page.goto('/shared-with-me');
    const item = row(carol.page, driveName);
    await expect(item).toBeVisible({ timeout: 30_000 });
    const accept = item.getByTestId('share-accept-button');
    if (await accept.isVisible().catch(() => false)) {
        await accept.click();
        await expect(accept).toBeHidden({ timeout: 30_000 });
    }
    // An editor cannot manage the drive while its holder can.
    expect((await api(carol, 'GET', `drive/v2/shares/${shareID}/members`)).status).toBe(422);
});

test('the administrator hands the drive of a suspended holder to the editor', async () => {
    const page = alice.page;
    await sharedDrives(page);
    await expect(page.getByTestId('orphaned-shares')).toHaveCount(0);

    sql(`UPDATE users SET suspended=1 WHERE name=?`, holderName);
    await sharedDrives(page);
    const item = page.getByTestId('orphaned-share').filter({ hasText: driveName });
    await expect(item).toBeVisible({ timeout: 30_000 });
    await expect(item).toContainText(`${bob.email}, suspended`);
    await expect(item.getByTestId('orphaned-share-heir')).toHaveValue(/.+/);
    await expect(item.getByTestId('orphaned-share-heir').locator('option')).toHaveText([carol.email]);
    await shot(alice, '01-needs-a-new-manager');

    await item.getByTestId('orphaned-share-hand-over').click();
    const confirm = page.getByRole('dialog').filter({ hasText: `Make ${carol.email} the manager?` });
    await expect(confirm).toBeVisible();
    await shot(alice, '02-confirm');
    await confirm.getByTestId('orphaned-share-confirm').click();

    // Drive's own password prompt, since an administrator's grant needs the password.
    const prompt = page.getByRole('dialog').filter({ has: page.locator('input[type="password"]') });
    await expect(prompt).toBeVisible({ timeout: 30_000 });
    await shot(alice, '03-password');
    await prompt.locator('input[type="password"]').fill(password);
    await prompt.getByRole('button', { name: /Submit|Authenticate|Continue/ }).click();

    await expect(page.getByText('The new manager can now share it and change who has access.').first()).toBeVisible({ timeout: 30_000 });
    await expect(page.getByTestId('orphaned-share').filter({ hasText: driveName })).toHaveCount(0);
    await shot(alice, '04-done');
});

test('the editor now manages the drive', async () => {
    const members = await api(carol, 'GET', `drive/v2/shares/${shareID}/members`);
    expect(members.status).toBe(200);
    const mine = members.body.Members.find((m: { Email: string }) => m.Email === carol.email);
    expect(mine.Permissions).toBe(22);
    await sharedDrives(carol.page);
    await expect(driveRow(carol.page)).toBeVisible();
    await shot(carol, '05-manager');

    // Nobody can take it over a second time.
    const again = await api(alice, 'POST', `drive/v2/shares/${shareID}/members/${mine.MemberID}/succession`);
    expect(again.status).toBe(422);
});
