/**
 * Calendar collaboration in Proton Calendar (applications/calendar) and the Account app's
 * calendar settings, with two users of one organization, each in their own browser:
 *
 *  1. the calendar settings load with no error (calendars, the members and invitations of a
 *     calendar, the holidays directory);
 *  2. A shares their calendar with B ("Share with Proton users"); B accepts the invitation in
 *     "Shared with me", the calendar shows in B's sidebar and B sees A's event in it;
 *  3. A creates an event with B as participant; the invitation shows in B's calendar with no
 *     email; B answers "Yes"; A's event shows B as attending;
 *  4. A invites C, a colleague who never opened Calendar (so has no calendar yet): the
 *     invitation waits on the server, A sees C as pending, and the first time C opens Calendar
 *     the invitation is in C's calendar; C answers "Yes" and A sees it;
 *  5. A deletes the events and they leave B's and C's calendars.
 *
 * Every API answer that is not 2xx fails the step it happened in, except the ones listed in
 * `expectedFailures`. Run, with the Account and Calendar apps built
 * (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client), on a fresh data directory (the
 * colleague accepts the calendar invitation once). The users' addresses must be on the server's
 * domain: Proton's apps treat other addresses as external ones, and Calendar does not let an
 * external address answer an invitation.
 *
 *   VAULTDRIVE_DOMAIN=example.test E2E_DATA=/tmp/e2edata scripts/start-server.sh
 *   E2E_DATA=/tmp/e2edata scripts/sharing-users.sh       # bob and carol, in alice's organization
 *   API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
 *   E2E_SHARE_MEMBER=bob E2E_SHARE_OTHER=carol npx playwright test tests/calendar-collab.spec.ts --reporter=list
 */
import { type BrowserContext, type Locator, type Page, expect, test } from '@playwright/test';
import http from 'node:http';

import { ApiRecorder, handleOrgSetup } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const member = process.env.E2E_SHARE_MEMBER || '';
const memberPassword = process.env.E2E_SHARE_PASSWORD || password;
const memberEmail = process.env.E2E_SHARE_MEMBER_EMAIL || `${member}@example.test`;
// A colleague who has not opened Calendar before the test invites them.
const other = process.env.E2E_SHARE_OTHER || '';
const otherEmail = `${other}@example.test`;

const domain = 'vaultdrive.localhost';
const port = process.env.E2E_BASE_URL ? new URL(process.env.E2E_BASE_URL).port || '80' : process.env.PORT || '4173';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;
const calendarSettings = hostUrl('account', '/u/0/calendar/calendars');

const run = Date.now().toString(36);
const sharedTitle = `e2e shared ${run}`;
const inviteTitle = `e2e invite ${run}`;
const waitingTitle = `e2e waiting ${run}`;

// GET a path from the proxy for a given host name (asks 127.0.0.1 with that Host header).
const fetchFromHost = (app: string, path: string) =>
    new Promise<string>((resolve) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            let body = '';
            res.on('data', (chunk) => (body += chunk));
            res.on('end', () => resolve(res.statusCode === 200 ? body : ''));
        }).on('error', () => resolve(''));
    });

// API answers that are not errors of the server: the sign-in's checks for an existing session,
// and the app looking for things a new account has not got yet.
const expectedFailures: { method: string; path: RegExp; status: number }[] = [
    // No session yet: the apps ask before signing in.
    { method: 'GET', path: /\/core\/v4\/(users|auth\/sessions\/local\/key)$/, status: 401 },
    { method: 'GET', path: /\/auth\/v4\/sessions\/local\/key$/, status: 401 },
    { method: 'POST', path: /\/auth\/v4\/refresh$/, status: 422 },
    { method: 'POST', path: /\/core\/v4\/auth\/refresh$/, status: 422 },
];

test.describe.configure({ mode: 'serial' });

interface User {
    name: string;
    password: string;
    context: BrowserContext;
    page: Page;
    recorder: ApiRecorder;
    failures: string[];
}

let alice: User;
let bob: User;
let carol: User | undefined;

const watch = async (browser: import('@playwright/test').Browser, name: string, pass: string): Promise<User> => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 }, timezoneId: 'UTC' });
    const page = await context.newPage();
    // Calendar's settings are in the Account app, where the admin of the test organization
    // is asked to set it up first.
    await handleOrgSetup(page, pass);
    const recorder = new ApiRecorder();
    recorder.watch(page);
    const failures: string[] = [];
    page.on('response', async (res) => {
        const url = new URL(res.url());
        if (process.env.E2E_DEBUG_CALLS && (/^\/(internal-)?api\//.test(url.pathname) || res.status() >= 400)) {
            console.log(`[call] ${name} ${res.status()} ${res.request().method()} ${url.pathname}${url.search}`);
        }
        if (!/^\/(internal-)?api\//.test(url.pathname) || res.status() < 300 || res.status() === 304) {
            return;
        }
        const path = url.pathname.replace(/^\/(internal-)?api/, '');
        const method = res.request().method();
        if (expectedFailures.some((e) => e.method === method && e.path.test(path) && e.status === res.status())) {
            return;
        }
        const body = await res.text().catch(() => '');
        const line = `${name}: ${res.status()} ${method} ${path} ${body.slice(0, 300)}`;
        console.log(`[api] ${line}`);
        failures.push(line);
    });
    page.on('console', (msg) => {
        if (msg.type() === 'error') {
            console.log(`[${name} console] ${msg.text().slice(0, 300)}`);
        }
    });
    return { name, password: pass, context, page, recorder, failures };
};

test.beforeAll(async ({ browser }) => {
    test.skip(!username || !password || !member, 'Set E2E_USERNAME, E2E_PASSWORD and E2E_SHARE_MEMBER (scripts/sharing-users.sh).');
    const served =
        (await fetchFromHost('calendar', '/')).includes('<html') && (await fetchFromHost('account', '/drive/signup')).includes('Sign-up');
    test.skip(!served, 'Needs the Account and Calendar apps (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client).');
    alice = await watch(browser, username, password);
    bob = await watch(browser, member, memberPassword);
    if (other) {
        carol = await watch(browser, other, memberPassword);
    }
});

test.afterAll(async () => {
    await alice?.context.close();
    await bob?.context.close();
    await carol?.context.close();
});

const users = () => [alice, bob, carol].filter((u): u is User => !!u);

test.beforeEach(() => {
    for (const u of users()) {
        u.recorder.reset();
        u.failures.length = 0;
    }
});

test.afterEach(async ({}, testInfo) => {
    for (const u of users()) {
        await u.recorder.attach(testInfo);
    }
    expect(users().flatMap((u) => u.failures), 'failed API calls').toEqual([]);
});

// Calendar's first-run dialogs (the welcome tour, the time zone question).
const dismissDialogs = async (page: Page) => {
    for (let i = 0; i < 8; i++) {
        const dialog = page.getByRole('dialog');
        if (!(await dialog.first().isVisible({ timeout: i === 0 ? 8_000 : 2_000 }).catch(() => false))) {
            return;
        }
        const close = dialog.getByRole('button', {
            name: /^(Close|Got it|Skip|Cancel|Continue|Get started|Next|Done|Keep current time zone|No|Not now)$/,
        });
        if (!(await close.first().isVisible().catch(() => false))) {
            return;
        }
        await close.first().click();
    }
};

const noErrorToast = async (page: Page) => {
    await page.waitForTimeout(1_000);
    const toasts = await page.locator('.notification--error, .notification--warning').allInnerTexts();
    expect(toasts, 'error notifications').toEqual([]);
};

// Opens Calendar and signs in through the Account app.
const openCalendar = async (user: User) => {
    const { page } = user;
    await page.goto(hostUrl('calendar'));
    await page.waitForURL((url) => url.host === `account.${domain}:${port}`, { timeout: 60_000 });
    await page.locator('#username').fill(user.name);
    if (!(await page.locator('#password').isVisible())) {
        await page.getByRole('button', { name: 'Continue', exact: true }).click();
    }
    await page.locator('#password').fill(user.password);
    await page.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
    await page.waitForURL((url) => url.host === `calendar.${domain}:${port}`, { timeout: 60_000 });
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 90_000 });
    await dismissDialogs(page);
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeEnabled();
};

const reloadCalendar = async (page: Page) => {
    await page.goto(hostUrl('calendar'));
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 60_000 });
    await dismissDialogs(page);
};

const openNewEvent = async (page: Page) => {
    await expect(async () => {
        await page.getByTestId('calendar-view:new-event-button').click();
        await expect(page.getByPlaceholder('Add title')).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
};

const eventIn = (page: Page, title: string): Locator => page.getByText(title, { exact: true }).first();

/**
 * The events/sync call that stores a new event. Calendar shows the event and closes the modal at
 * once and saves in the background, so a step that navigates right after Save must wait for it.
 */
const eventSynced = (page: Page) =>
    page.waitForResponse((r) => r.request().method() === 'PUT' && /\/calendar\/v1\/[^/]+\/events\/sync$/.test(new URL(r.url()).pathname), {
        timeout: 60_000,
    });

/** A creates an event with a participant and sends the invitation. */
const createInvitation = async (page: Page, title: string, email: string) => {
    await reloadCalendar(page);
    await openNewEvent(page);
    await page.getByPlaceholder('Add title').fill(title);
    const participants = page.getByTestId('participants-input');
    await participants.fill(email);
    await participants.press('Enter');
    await expect(page.getByTitle(new RegExp(email)).first()).toBeVisible();
    const stored = eventSynced(page);
    await page.getByTestId('create-event-modal:save').click();
    // Proton asks before sending the invitations.
    // Not the editor's own Save, which is a dialog's button too: while the editor waits for this
    // question its Save stays disabled, and a click on it waited for good.
    const save = page.getByTestId('create-event-modal:save');
    const send = page
        .getByRole('dialog')
        .getByRole('button', { name: /^(Send|Send invitation|Save)$/ })
        .and(page.locator(':not([data-testid="create-event-modal:save"])'));
    // The question may come a moment after the click (isVisible() does not wait for it): answer
    // it whenever it shows, until the editor has closed.
    await expect(async () => {
        if (await send.first().isVisible()) {
            await send.first().click({ timeout: 2_000 });
        }
        await expect(save).toBeHidden({ timeout: 2_000 });
    }).toPass({ timeout: 30_000 });
    await expect(eventIn(page, title)).toBeVisible();
    expect((await stored).status(), 'events/sync').toBe(200);
    await noErrorToast(page);
};

/** The organizer's popover sums up the answers ("1 yes", "1 pending"). */
const expectReplies = async (page: Page, title: string, summary: string) => {
    await reloadCalendar(page);
    await eventIn(page, title).click();
    await expect(page.locator('.eventpopover').getByText(summary, { exact: true })).toBeVisible({ timeout: 30_000 });
    await page.keyboard.press('Escape');
};

/** The invitee answers "Yes" from the event's popover. */
const answerYes = async (user: User, title: string) => {
    const page = user.page;
    await eventIn(page, title).click();
    await expect(page.getByText('Attending?')).toBeVisible();
    // The popover settles once the event is read (decrypted) in full.
    await page.waitForTimeout(2_000);
    const answered = page.waitForResponse((r) => r.request().method() === 'PUT' && /\/events\/[^/]+\/attendees\//.test(r.url()));
    await page.getByRole('button', { name: 'Yes', exact: true }).click();
    expect((await answered).ok(), 'answer saved').toBe(true);
    await noErrorToast(page);
    expect(user.recorder.find('PUT', '/attendees/{id}').length, 'answer').toBe(1);
    await page.keyboard.press('Escape');
};

test('calendar settings load', async () => {
    await openCalendar(alice);
    const { page } = alice;
    await page.goto(calendarSettings);
    await expect(page.getByRole('heading', { name: 'My calendars' })).toBeVisible({ timeout: 60_000 });
    await expect(page.locator('main table').getByText('My calendar', { exact: true }).first()).toBeVisible();
    await noErrorToast(page);
    // The holidays directory.
    await page.getByRole('button', { name: 'Add public holidays' }).click();
    await expect(page.getByRole('dialog')).toBeVisible();
    await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
    await expect(page.getByRole('dialog')).toBeHidden();
    await noErrorToast(page);
    // The calendar's own page: its members and invitations, and sharing.
    await page.getByRole('link', { name: 'Open settings' }).first().click();
    await expect(page.getByRole('heading', { name: 'Share with FSS users' })).toBeVisible({ timeout: 30_000 });
    await noErrorToast(page);
    // The app loaded the members, the invitations and the holidays directory.
    expect(alice.recorder.find('GET', '/calendar/v1/{id}/members').length, 'members').toBeGreaterThan(0);
    expect(alice.recorder.find('GET', '/calendar/v1/{id}/invitations').length, 'invitations').toBeGreaterThan(0);
    expect(alice.recorder.find('GET', '/calendar/v1/directory').length, 'holidays directory').toBeGreaterThan(0);
});

test('share a calendar, the colleague accepts and sees its events', async () => {
    const a = alice.page;
    // An event in A's calendar, for B to see once they joined.
    await reloadCalendar(a);
    await openNewEvent(a);
    await a.getByPlaceholder('Add title').fill(sharedTitle);
    const stored = eventSynced(a);
    await a.getByTestId('create-event-modal:save').click();
    await expect(a.getByTestId('create-event-modal:save')).toBeHidden({ timeout: 30_000 });
    await expect(eventIn(a, sharedTitle)).toBeVisible();
    expect((await stored).status(), 'events/sync').toBe(200);

    // Settings > Calendars > My calendar > Share with Proton users.
    await a.goto(calendarSettings);
    await a.getByRole('link', { name: 'Open settings' }).first().click();
    await expect(a.getByRole('heading', { name: 'Share with FSS users' })).toBeVisible({ timeout: 30_000 });
    await a.getByRole('button', { name: 'Share with FSS users' }).click();
    const modal = a.getByTestId('share-calendar-privately');
    await expect(modal).toBeVisible();
    const input = modal.locator('input').first();
    await input.fill(memberEmail);
    await input.press('Enter');
    await expect(modal.getByText(member, { exact: true }).first()).toBeVisible();
    await modal.getByRole('button', { name: 'Share', exact: true }).click();
    await expect(modal).toBeHidden({ timeout: 30_000 });
    // The invitation is listed, pending.
    await expect(a.getByText(memberEmail).first()).toBeVisible();
    await noErrorToast(a);
    expect(alice.recorder.find('POST', '/calendar/v1/{id}/members').length, 'invite').toBe(1);

    // B: Settings > Calendars > Shared with me > Accept.
    await openCalendar(bob);
    const b = bob.page;
    await b.goto(calendarSettings);
    const shared = b.getByTestId('shared-calendars-section');
    await expect(shared).toBeVisible({ timeout: 60_000 });
    await expect(shared.getByText(new RegExp(username))).toBeVisible();
    await shared.getByRole('button', { name: 'Accept' }).click();
    await expect(shared.getByRole('button', { name: 'Accept' })).toBeHidden({ timeout: 30_000 });
    await noErrorToast(b);
    expect(bob.recorder.find('PUT', '/invitations/{id}/accept').length, 'accept').toBe(1);

    // The calendar is in B's sidebar and its event in B's week.
    await reloadCalendar(b);
    await expect(eventIn(b, sharedTitle)).toBeVisible({ timeout: 30_000 });
    await noErrorToast(b);

    // A sees B as a member now.
    await a.reload();
    await expect(a.getByText(memberEmail).first()).toBeVisible({ timeout: 30_000 });
    await noErrorToast(a);
});

test('invite a colleague to an event, who answers yes', async () => {
    const a = alice.page;
    await createInvitation(a, inviteTitle, memberEmail);

    // B: the invitation is in their calendar, with no email.
    const b = bob.page;
    await reloadCalendar(b);
    // B sees the event twice: in A's calendar, shared with them, and the invitation in their own
    // calendar, which asks for an answer. Hide A's calendar (the second in B's sidebar) to answer
    // from B's own copy.
    // An event that crosses midnight (made late in the day: the new event starts at the next
    // half hour) is drawn as two blocks in the week, so count blocks per copy.
    const copies = b.getByText(inviteTitle, { exact: true });
    await expect.poll(() => copies.count(), { timeout: 30_000 }).toBeGreaterThanOrEqual(2);
    const both = await copies.count();
    const sharedCheckbox = b.locator('[data-testid^="calendar-checkbox-"]').nth(1);
    await sharedCheckbox.click();
    await expect(sharedCheckbox).not.toBeChecked();
    await expect.poll(() => copies.count(), { timeout: 30_000 }).toBeLessThan(both);
    const one = await copies.count();
    expect(one).toBeGreaterThanOrEqual(1);
    expect(both, 'two copies of the event').toBe(2 * one);
    await answerYes(bob, inviteTitle);
    await sharedCheckbox.click();
    await expect(sharedCheckbox).toBeChecked();
    await expect(copies).toHaveCount(both, { timeout: 30_000 });

    // A: B is attending.
    await reloadCalendar(a);
    await eventIn(a, inviteTitle).click();
    const popover = a.locator('.eventpopover');
    await expect(popover.getByText('1 yes', { exact: true })).toBeVisible({ timeout: 30_000 });
    // The participant list, folded under "1 participant", names B.
    await popover.getByRole('button', { name: 'Expand participants list' }).click();
    await expect(popover.getByText(memberEmail).first()).toBeVisible();
    await noErrorToast(a);
    await a.keyboard.press('Escape');
});

test('invite a colleague who never opened Calendar, the invitation waits for them', async () => {
    test.skip(!carol, 'Set E2E_SHARE_OTHER to a colleague who has not opened Calendar (scripts/sharing-users.sh).');
    const c = carol as User;
    const a = alice.page;
    // C has no calendar yet: the server holds the invitation, and A sees C as pending.
    await createInvitation(a, waitingTitle, otherEmail);
    await expectReplies(a, waitingTitle, '1 pending');

    // C opens Calendar for the first time: the app sets up C's calendar, and the invitation is in
    // it, with no email.
    await openCalendar(c);
    expect(c.recorder.find('POST', '/calendar/v1/{id}/keys').length, 'first calendar set up').toBeGreaterThan(0);
    await expect(eventIn(c.page, waitingTitle)).toBeVisible({ timeout: 30_000 });
    await answerYes(c, waitingTitle);

    // A: C is attending.
    await expectReplies(a, waitingTitle, '1 yes');
    await noErrorToast(a);
});

test('the organizer deletes the event and it leaves the invitee calendar', async () => {
    const a = alice.page;
    await reloadCalendar(a);
    await eventIn(a, inviteTitle).click();
    await a.getByRole('button', { name: 'Delete' }).first().click();
    await a.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
    await expect(eventIn(a, inviteTitle)).toBeHidden({ timeout: 30_000 });

    const b = bob.page;
    await reloadCalendar(b);
    await expect(eventIn(b, sharedTitle)).toBeVisible({ timeout: 30_000 });
    await expect(eventIn(b, inviteTitle)).toBeHidden({ timeout: 30_000 });

    // The invitation C answered goes the same way.
    if (carol) {
        await eventIn(a, waitingTitle).click();
        await a.getByRole('button', { name: 'Delete' }).first().click();
        await a.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
        await expect(eventIn(a, waitingTitle)).toBeHidden({ timeout: 30_000 });
        await reloadCalendar(carol.page);
        await expect(eventIn(carol.page, waitingTitle)).toBeHidden({ timeout: 30_000 });
    }

    // Clean up the shared calendar's event too.
    await eventIn(a, sharedTitle).click();
    await a.getByRole('button', { name: 'Delete' }).first().click();
    await a.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
    await expect(eventIn(a, sharedTitle)).toBeHidden({ timeout: 30_000 });
    await noErrorToast(a);
    await noErrorToast(b);
});
