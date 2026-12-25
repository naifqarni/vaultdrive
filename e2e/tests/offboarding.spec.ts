/**
 * An employee leaves a customer's organization, walked through the real web apps the way a
 * Google Workspace or Microsoft 365 administrator offboards someone: suspend first, hand over
 * what the organization owns, then remove; nothing the organization owns is lost, and the audit
 * log says who did what.
 *
 * People (scripts/sharing-users.sh, organization "Acme"): alice, its owner and administrator;
 * bob, the leaver, made an administrator here so that he can hold a shared drive; carol, a
 * colleague. Each works in their own browser; bob in two (Drive, and Calendar through the
 * Account app).
 *
 *  a. bob makes a shared drive with carol as an editor, shares a folder of his own drive with
 *     carol, and makes a public link on a file of his own drive;
 *  b. in his second browser bob invites carol to a calendar event;
 *  c. alice disables bob in the Account app (Users, "Disable user"): both of bob's browsers
 *     are signed out at their next request, his next sign-in is refused, and his public link
 *     does not open while he is disabled;
 *  d. carol keeps working in the shared drive; alice hands it to carol on the Shared drives
 *     page ("Needs a new manager"), and carol now manages who has access, from the page's
 *     Share button: she adds alice;
 *  e. alice removes bob: his seat is freed, the shared drive passes to alice with all its
 *     files, his folder shared with carol is listed for a new manager and alice hands it to
 *     carol, his public link stops (nobody could turn it off any more), and carol keeps the
 *     calendar invitation;
 *  f. the Activity monitor names each step and who took it;
 *  g. bob's address added again is a new account that sees nothing of the old one's.
 *
 * What happens to each kind of thing is docs/share-succession.md and "When a member leaves" in
 * docs/admin/organization-admin-guide.md. Needs the Account and Calendar apps (SSO builds), the
 * server on -domain example.test (Calendar treats other addresses as external) and its SQLite
 * database (E2E_DATA) to make bob an administrator, as the other succession spec does. Run it
 * with scripts/ci-run.sh offboarding.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { mkdirSync } from 'node:fs';

import { handleOnboarding, handleOrgSetup, openFolder, row, selectItem } from './helpers';

const admin = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const leaverName = process.env.E2E_SHARE_MEMBER || '';
const colleagueName = process.env.E2E_SHARE_OTHER || 'carol';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const db = `${process.env.E2E_DATA || '/tmp/e2edata'}/drive.db`;
const port = process.env.PORT || '4173';
const appURL = (app: string, path = '/') => `http://${app}.vaultdrive.localhost:${port}${path}`;
const run = Date.now().toString(36);
const shots = 'test-results/offboarding';

const driveName = `Leaver drive ${run}`;
const driveFile = `drive-plan-${run}.txt`;
const colleagueFile = `colleague-${run}.txt`;
const handover = `handover-${run}`;
const handoverFile = `handover-notes-${run}.txt`;
const ownFile = `own-public-${run}.txt`;
const eventTitle = `Handover meeting ${run}`;
const newPassword = `fresh-${run}-${Math.random().toString(36).slice(2)}`;

test.skip(!admin || !password || !leaverName, 'set E2E_USERNAME, E2E_PASSWORD and E2E_SHARE_MEMBER');
test.describe.configure({ mode: 'serial' });

interface Person {
    name: string;
    email: string;
    context: BrowserContext;
    page: Page;
    uid: string;
    failures: string[]; // 5xx answers: a crash, never expected
    errors: string[]; // uncaught page errors
}

let alice: Person; // Drive
let aliceAccount: Page; // the Account app, in alice's own browser context
let bob: Person; // Drive, first browser
let bobCalendar: Person; // Calendar through the Account app, second browser
let carol: Person;
let carolCalendar: Page;
let driveShareID = '';
let ownLink = ''; // bob's public link on a file of his own drive
let membersBefore = 0;

const sql = (statement: string, ...args: string[]) =>
    execFileSync('python3', [
        '-c',
        'import sqlite3,sys; d=sqlite3.connect(sys.argv[1]); d.execute(sys.argv[2], sys.argv[3:]); d.commit()',
        db,
        statement,
        ...args,
    ]);

const watch = async (browser: Browser, name: string): Promise<Person> => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 }, timezoneId: 'UTC' });
    const page = await context.newPage();
    const person: Person = { name, email: `${name}@${emailDomain}`, context, page, uid: '', failures: [], errors: [] };
    context.on('request', (request) => {
        const uid = request.headers()['x-pm-uid'];
        // The Drive session (the rig's own origin), which api() calls with.
        if (uid && new URL(request.url()).host === `127.0.0.1:${port}`) {
            person.uid = uid;
        }
    });
    context.on('response', (response) => {
        const url = new URL(response.url());
        if (response.status() >= 500 && /^\/api\//.test(url.pathname)) {
            person.failures.push(`${response.request().method()} ${url.pathname} ${response.status()}`);
        }
    });
    page.on('pageerror', (e) => person.errors.push(e.message));
    await handleOnboarding(page);
    return person;
};

const signInDrive = async (p: Person, pass = password) => {
    await p.page.goto('/login');
    await p.page.locator('#username').fill(p.name);
    await p.page.locator('#password').fill(pass);
    await p.page.getByRole('button', { name: 'Sign in' }).click();
    await expect(p.page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
};

/** Signs in on the Account app's page for an app on its own host (Calendar, the Account app). */
const signInAccount = async (page: Page, user: string, pass = password) => {
    await page.locator('#username').fill(user);
    if (!(await page.locator('#password').isVisible())) {
        await page.getByRole('button', { name: 'Continue', exact: true }).click();
    }
    await page.locator('#password').fill(pass);
    await page.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
};

const api = async (p: Person, method: string, path: string, data?: unknown) => {
    const response = await p.context.request.fetch(`/api/${path}`, {
        method,
        data,
        headers: { 'x-pm-uid': p.uid, 'x-pm-appversion': 'web-drive@5.0.0' },
    });
    return { status: response.status(), body: await response.json().catch(() => ({})) };
};

const shot = (page: Page, name: string) => page.screenshot({ path: `${shots}/${name}.png` }).catch(() => {});

const upload = async (page: Page, name: string, body: string) => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name, mimeType: 'text/plain', buffer: Buffer.from(body) });
    await expect(row(page, name)).toBeVisible({ timeout: 60_000 });
};

const sharedDrives = async (page: Page) => {
    await page.goto('/');
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Shared drives' }).click();
    await expect(page).toHaveURL(/\/shared-drives/);
    await expect(page.getByTestId('shared-drives').locator('li').first().or(page.getByTestId('shared-drives-empty'))).toBeVisible({
        timeout: 30_000,
    });
};

const driveRow = (page: Page) => page.getByTestId('shared-drives').locator('li').filter({ hasText: driveName });

const openDrive = async (page: Page) => {
    await sharedDrives(page);
    await driveRow(page).getByRole('button', { name: driveName }).click();
    await expect(page).toHaveURL(/\/folder\//, { timeout: 30_000 });
};

/** Adds people in an open share dialog, as editors. */
const invite = async (page: Page, email: string) => {
    const dialog = page.getByRole('dialog');
    const input = dialog.getByPlaceholder(/Add people/).first();
    await expect(input).toBeVisible({ timeout: 30_000 });
    await input.fill(email);
    await input.press('Enter');
    const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
    if (!(await roleButton.textContent())?.toLowerCase().includes('edit')) {
        await roleButton.click();
        await page.getByRole('button', { name: /^Editor/ }).click();
    }
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    await expect(dialog.getByTestId('share-members').filter({ hasText: email })).toContainText(/can edit/i, { timeout: 60_000 });
};

const closeDialogs = async (page: Page) => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

/** Turns on the public link of the selected item and returns it. */
const publicLink = async (page: Page, name: string) => {
    await selectItem(page, name);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    const url = new URL(await link.inputValue());
    await closeDialogs(page);
    return `${url.pathname}${url.hash}`;
};

/** Opens a public link in a fresh browser with no session: whether it shows the file. */
const linkServes = async (browser: Browser, link: string, name: string) => {
    const context = await browser.newContext();
    try {
        const page = await context.newPage();
        await page.goto(link);
        const file = page.getByText(name).first();
        // Drive's public page for a link the server does not know (PublicPageError, in the Ledger
        // look: "This link is no longer available", web/scripts/ledger-drive.mjs).
        const gone = page.getByTestId('vd-public-error');
        await expect(file.or(gone)).toBeVisible({ timeout: 60_000 });
        return file.isVisible();
    } finally {
        await context.close();
    }
};

const accept = async (page: Page, name: string) => {
    await page.goto('/shared-with-me');
    const item = row(page, name);
    await expect(item).toBeVisible({ timeout: 30_000 });
    const button = item.getByTestId('share-accept-button');
    if (await button.isVisible().catch(() => false)) {
        await button.click();
        await expect(button).toBeHidden({ timeout: 30_000 });
    }
};

/** Answers the Account app's "confirm it's really you" prompt, if it shows. */
const reauth = async (page: Page, timeout = 6000) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: /^(Authenticate|Continue)$/ });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(password);
    await button.click();
    await prompt.waitFor({ state: 'detached', timeout: 30_000 });
};

/** Drive's own password prompt, for an administrator's grant. */
const drivePassword = async (page: Page) => {
    const prompt = page.getByRole('dialog').filter({ has: page.locator('input[type="password"]') });
    await expect(prompt).toBeVisible({ timeout: 30_000 });
    await prompt.locator('input[type="password"]').fill(password);
    await prompt.getByRole('button', { name: /Submit|Authenticate|Continue/ }).click();
};

const openUsers = async (page: Page) => {
    // Setting up the organization's key (handleOrgSetup) ends on the dashboard: go again.
    await expect(async () => {
        await page.goto(appURL('account', '/u/0/drive/users-addresses'));
        await expect(page.getByRole('button', { name: 'Add user', exact: true })).toBeVisible({ timeout: 30_000 });
    }).toPass({ timeout: 120_000 });
};

const userRow = (page: Page, email: string) => page.getByRole('row').filter({ hasText: email });

const userAction = async (page: Page, email: string, action: RegExp) => {
    await userRow(page, email).getByRole('button', { name: /actions/i }).click();
    await page.getByRole('button', { name: action }).first().click();
};

const calendarEvent = (page: Page) => page.getByText(eventTitle, { exact: true }).first();

/** Opens Calendar, signing in through the Account app if asked. */
const openCalendar = async (page: Page, user: string) => {
    await page.goto(appURL('calendar'));
    const newEvent = page.getByTestId('calendar-view:new-event-button');
    await expect(newEvent.or(page.locator('#username'))).toBeVisible({ timeout: 60_000 });
    if (await page.locator('#username').isVisible()) {
        await signInAccount(page, user);
    }
    await expect(newEvent).toBeVisible({ timeout: 90_000 });
    for (let i = 0; i < 8; i++) {
        const close = page.getByRole('dialog').getByRole('button', {
            name: /^(Close|Got it|Skip|Cancel|Continue|Get started|Next|Done|Keep current time zone|No|Not now)$/,
        });
        if (!(await close.first().isVisible({ timeout: i === 0 ? 8_000 : 2_000 }).catch(() => false))) {
            break;
        }
        await close.first().click();
    }
    await expect(newEvent).toBeEnabled();
};

test.beforeAll(async ({ browser }) => {
    test.setTimeout(240_000);
    mkdirSync(shots, { recursive: true });
    alice = await watch(browser, admin);
    // The organization was set up long before anyone leaves: alice makes its key in the
    // Account app (web/org-setup) while she is its only administrator.
    aliceAccount = await alice.context.newPage();
    await handleOrgSetup(aliceAccount, password);
    await aliceAccount.goto(appURL('account', '/login'));
    await signInAccount(aliceAccount, admin);
    await aliceAccount.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
    await openUsers(aliceAccount);
    // bob administers the organization too, so that he can hold a shared drive.
    sql(`UPDATE org_members SET role=2 WHERE user_id=(SELECT id FROM users WHERE name=?)`, leaverName);
    bob = await watch(browser, leaverName);
    bobCalendar = await watch(browser, leaverName);
    carol = await watch(browser, colleagueName);
    await signInDrive(alice);
    await signInDrive(bob);
    await signInDrive(carol);
    carolCalendar = await carol.context.newPage();
});

test.afterAll(async () => {
    for (const p of [alice, bob, bobCalendar, carol]) {
        if (p?.errors.length) {
            console.log(`${p.name} page errors:\n  ${p.errors.join('\n  ')}`);
        }
        await p?.context.close();
    }
});

test.afterEach(async ({}, testInfo) => {
    await shot(alice.page, `${testInfo.title.slice(0, 2)}alice`);
    for (const p of [alice, bob, bobCalendar, carol]) {
        expect(p?.failures.splice(0) ?? [], `${p?.name}: server errors`).toEqual([]);
    }
});

test('a. the leaver shares a drive and a folder of his own with a colleague, and a file by link', async ({ browser }) => {
    test.setTimeout(300_000);
    const page = bob.page;
    // A shared drive, with carol as an editor.
    await sharedDrives(page);
    await page.getByTestId('shared-drive-new').click();
    await page.getByTestId('shared-drive-name').fill(driveName);
    await page.getByTestId('shared-drive-size').fill('1');
    await page.getByTestId('shared-drive-create').click();
    await expect(page.getByText('Shared drive created').first()).toBeVisible({ timeout: 30_000 });
    await driveRow(page).getByTestId('shared-drive-share').click();
    await invite(page, carol.email);
    await closeDialogs(page);
    const { body } = await api(bob, 'GET', 'drive/organization/volumes');
    driveShareID = body.Volumes.find((d: { Name: string }) => d.Name === driveName).ShareID;
    expect(driveShareID).toBeTruthy();
    // A file in it. (Drive offers no public links on a shared drive's items.)
    await openDrive(page);
    await upload(page, driveFile, `plan ${run}\n`);

    // A folder of his own drive, shared with carol as an editor, and a public link on a file.
    await page.goto('/');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(handover);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, handover)).toBeVisible();
    await openFolder(page, handover);
    await upload(page, handoverFile, `notes ${run}\n`);
    await page.goto('/');
    await selectItem(page, handover);
    await page.getByTestId('toolbar-share-link').click();
    await invite(page, carol.email);
    await closeDialogs(page);
    // Nothing selected, so that the toolbar offers the upload again.
    await page.goto('/');
    await expect(page.getByTestId('toolbar-upload-file')).toBeVisible({ timeout: 60_000 });
    await upload(page, ownFile, `own ${run}\n`);
    ownLink = await publicLink(page, ownFile);
    await shot(page, 'a-bob-my-files');

    // carol accepts both, and anyone with the links can open them.
    await accept(carol.page, driveName);
    await accept(carol.page, handover);
    expect(await linkServes(browser, ownLink, ownFile)).toBe(true);
});

test('b. from a second browser the leaver invites the colleague to a calendar event', async () => {
    test.setTimeout(300_000);
    // carol has used Calendar before: an invitation reaches only an existing calendar.
    await openCalendar(carolCalendar, colleagueName);
    const page = bobCalendar.page;
    await openCalendar(page, leaverName);
    await expect(async () => {
        await page.getByTestId('calendar-view:new-event-button').click();
        await expect(page.getByPlaceholder('Add title')).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
    await page.getByPlaceholder('Add title').fill(eventTitle);
    const participants = page.getByTestId('participants-input');
    await participants.fill(carol.email);
    await participants.press('Enter');
    await expect(page.getByTitle(new RegExp(carol.email)).first()).toBeVisible();
    const stored = page.waitForResponse(
        (r) => r.request().method() === 'PUT' && /\/calendar\/v1\/[^/]+\/events\/sync$/.test(new URL(r.url()).pathname),
        { timeout: 60_000 }
    );
    await page.getByTestId('create-event-modal:save').click();
    const send = page.getByRole('dialog').getByRole('button', { name: /^(Send|Send invitation|Save)$/ });
    if (await send.first().isVisible({ timeout: 5_000 }).catch(() => false)) {
        await send.first().click();
    }
    expect((await stored).status()).toBe(200);
    await expect(calendarEvent(page)).toBeVisible();

    // carol has the invitation in her calendar.
    await carolCalendar.reload();
    await expect(carolCalendar.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 60_000 });
    await expect(calendarEvent(carolCalendar)).toBeVisible({ timeout: 30_000 });
});

test('c. the admin disables the leaver: both browsers are signed out and sign-in is refused', async ({ browser }) => {
    test.setTimeout(240_000);
    const page = aliceAccount;
    await openUsers(page);
    const members = await api(alice, 'GET', 'core/v4/organizations');
    membersBefore = members.body.Organization?.UsedMembers ?? 0;
    expect(membersBefore).toBeGreaterThanOrEqual(3);
    await userAction(page, bob.email, /^Disable user$/);
    await expect(page.getByText('User disabled').first()).toBeVisible({ timeout: 30_000 });
    // The member's actions now offer to enable him again.
    await userRow(page, bob.email).getByRole('button', { name: /actions/i }).click();
    await expect(page.getByRole('button', { name: /^Enable user$/ })).toBeVisible({ timeout: 30_000 });
    await shot(page, 'c-alice-users-disabled');
    await page.keyboard.press('Escape');

    // Drive, left open: its next request (it polls for changes) fails, and the app shows its
    // sign-in page, not an error.
    await expect(bob.page.locator('#username')).toBeVisible({ timeout: 90_000 });
    expect(bob.page.url()).toContain('reason=session-expired');
    await shot(bob.page, 'c-bob-drive-signed-out');
    // Calendar, in the other browser: the same.
    await bobCalendar.page.reload();
    await expect(bobCalendar.page.locator('#username')).toBeVisible({ timeout: 60_000 });
    await shot(bobCalendar.page, 'c-bob-calendar-signed-out');

    // Signing in again is refused, with the reason.
    await bob.page.goto('/login');
    await bob.page.locator('#username').fill(leaverName);
    await bob.page.locator('#password').fill(password);
    await bob.page.getByRole('button', { name: 'Sign in' }).click();
    await expect(bob.page.getByText("Your organization's administrator has disabled your account").first()).toBeVisible({
        timeout: 30_000,
    });
    await expect(bob.page.getByTestId('toolbar-new-folder')).toHaveCount(0);
    await shot(bob.page, 'c-bob-sign-in-refused');
    // While he is disabled, his public link does not open either.
    expect(await linkServes(browser, ownLink, ownFile)).toBe(false);
});

test('d. the colleague keeps working; the admin hands the drive to her and she manages its access', async () => {
    test.setTimeout(240_000);
    // carol works on in the drive while its holder is disabled.
    await openDrive(carol.page);
    await expect(row(carol.page, driveFile)).toBeVisible({ timeout: 30_000 });
    await upload(carol.page, colleagueFile, `carol ${run}\n`);

    // The admin finds the drive under "Needs a new manager" and picks carol.
    const page = alice.page;
    await sharedDrives(page);
    const item = page.getByTestId('orphaned-share').filter({ hasText: driveName });
    await expect(item).toBeVisible({ timeout: 30_000 });
    await expect(item).toContainText(`${bob.email}, disabled`);
    // A disabled holder's own folders are his: nothing of his drive is offered.
    await expect(page.getByTestId('orphaned-share').filter({ hasText: bob.email })).toHaveCount(1);
    await expect(item.getByTestId('orphaned-share-heir').locator('option')).toHaveText([carol.email]);
    await item.getByTestId('orphaned-share-hand-over').click();
    await page.getByRole('dialog').filter({ hasText: `Make ${carol.email} the manager?` }).getByTestId('orphaned-share-confirm').click();
    await drivePassword(page);
    await expect(page.getByText('The new manager can now share it and change who has access.').first()).toBeVisible({ timeout: 30_000 });
    await shot(page, 'd-alice-handed-over');

    // carol manages the drive's access from the Shared drives page: she adds alice.
    await sharedDrives(carol.page);
    await driveRow(carol.page).getByTestId('shared-drive-share').click();
    await invite(carol.page, alice.email);
    await shot(carol.page, 'd-carol-manages-access');
    await closeDialogs(carol.page);
    await accept(alice.page, driveName);
});

test('e. the admin removes the leaver: what the organization owns stays and is handed over', async ({ browser }) => {
    test.setTimeout(300_000);
    const page = aliceAccount;
    await openUsers(page);
    await userAction(page, bob.email, /^(Remove|Delete)$/);
    const confirm = page.getByRole('dialog').filter({ hasText: /Remove user\?|Delete user\?/ });
    await confirm.getByRole('button', { name: /^(Remove|Delete)$/ }).click();
    await reauth(page);
    await expect(userRow(page, bob.email)).toHaveCount(0, { timeout: 30_000 });
    await shot(page, 'e-alice-users-removed');
    // His seat is free.
    const org = await api(alice, 'GET', 'core/v4/organizations');
    expect(org.body.Organization.UsedMembers).toBe(membersBefore - 1);

    // The shared drive passed to alice, an administrator in it, with all its files; carol
    // still manages it.
    await openDrive(alice.page);
    await expect(row(alice.page, driveFile)).toBeVisible({ timeout: 30_000 });
    await expect(row(alice.page, colleagueFile)).toBeVisible();
    await sharedDrives(alice.page);
    await expect(driveRow(alice.page).getByTestId('shared-drive-rename')).toBeVisible();
    await expect(alice.page.getByTestId('orphaned-share').filter({ hasText: driveName })).toHaveCount(0);
    const members = await api(carol, 'GET', `drive/v2/shares/${driveShareID}/members`);
    expect(members.status).toBe(200);

    // The folder of his own drive he shared with carol is listed for a new manager, and alice
    // hands it to carol, who still opens it.
    await sharedDrives(alice.page);
    const folder = alice.page.getByTestId('orphaned-share').filter({ hasText: bob.email });
    await expect(folder).toBeVisible({ timeout: 30_000 });
    await expect(folder).toContainText('removed');
    await expect(folder.getByTestId('orphaned-share-heir').locator('option')).toHaveText([carol.email]);
    await shot(alice.page, 'e-alice-folder-needs-manager');
    await folder.getByTestId('orphaned-share-hand-over').click();
    await alice.page.getByRole('dialog').filter({ hasText: `Make ${carol.email} the manager?` }).getByTestId('orphaned-share-confirm').click();
    await drivePassword(alice.page);
    await expect(alice.page.getByText('The new manager can now share it and change who has access.').first()).toBeVisible({
        timeout: 30_000,
    });
    await expect(alice.page.getByTestId('orphaned-share')).toHaveCount(0);
    await carol.page.goto('/shared-with-me');
    await openFolder(carol.page, handover);
    await expect(row(carol.page, handoverFile)).toBeVisible({ timeout: 30_000 });

    // The public link on his own file stops: nobody is left who could turn it off.
    expect(await linkServes(browser, ownLink, ownFile)).toBe(false);

    // bob's calendars go with his account (organization admin guide, "Calendars"), and so does
    // the event he organized: carol's calendar opens without it, as when Google Workspace
    // deletes a user whose events were not transferred.
    await openCalendar(carolCalendar, colleagueName);
    await carolCalendar.waitForTimeout(3_000); // the week's events load after the toolbar
    await expect(calendarEvent(carolCalendar)).toHaveCount(0, { timeout: 30_000 });
    await shot(carolCalendar, 'e-carol-calendar-after');
});

test('f. the activity monitor shows who did what', async () => {
    const page = aliceAccount;
    await page.goto(appURL('account', '/u/0/drive/activity-monitor'));
    await page.getByRole('tab', { name: 'Organization' }).click();
    for (const text of ['User disabled', 'User removed', 'Shared item handed to a new manager']) {
        await expect(page.getByText(text, { exact: true }).first()).toBeVisible({ timeout: 30_000 });
    }
    await expect(page.getByText(alice.email).first()).toBeVisible();
    await shot(page, 'f-alice-activity-monitor');
    // The same, as the API answers it: each by alice.
    const events = await api(alice, 'GET', 'account/organization/events/organization');
    const items = (events.body.Items || []) as { EventType: string; User: string }[];
    for (const type of ['member.disable', 'member.delete', 'drive.share_succession']) {
        expect(items.find((e) => e.EventType === type)?.User, type).toBe(alice.email);
    }
});

test('g. the same address added again is a new account that sees none of the old data', async () => {
    test.setTimeout(240_000);
    const page = aliceAccount;
    await openUsers(page);
    await page.getByRole('button', { name: 'Add user', exact: true }).click();
    const dialog = page.getByRole('dialog').filter({ hasText: 'Add new user' });
    await dialog.locator('#name').fill(`Bob again ${run}`);
    const createPassword = dialog.getByRole('button', { name: 'Create password instead' });
    if (await createPassword.isVisible().catch(() => false)) {
        await createPassword.click();
    }
    await dialog.locator('#address').fill(bob.email);
    await dialog.locator('#password').fill(newPassword);
    await dialog.locator('#password-repeat').fill(newPassword);
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(page);
    await expect(userRow(page, bob.email)).toBeVisible({ timeout: 60_000 });
    await shot(page, 'g-alice-added-again');

    const again = await watch(alice.context.browser() as Browser, bob.email);
    await signInDrive(again, newPassword);
    await expect(row(again.page, handover)).toHaveCount(0);
    await expect(row(again.page, ownFile)).toHaveCount(0);
    await again.page.goto('/shared-with-me');
    await expect(again.page.getByText('Shared with me').first()).toBeVisible();
    await again.page.waitForTimeout(2000);
    await expect(row(again.page, handover)).toHaveCount(0);
    await expect(row(again.page, driveName)).toHaveCount(0);
    await sharedDrives(again.page);
    await expect(driveRow(again.page)).toHaveCount(0);
    expect((await api(again, 'GET', `drive/v2/shares/${driveShareID}/members`)).status).toBe(422);
    await shot(again.page, 'g-new-account-empty');
    await again.context.close();
});
