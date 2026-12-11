/**
 * Calendars to and from outside the server, in Proton Calendar and the Account app's calendar
 * settings, with one user:
 *
 *  1. a public link ("Share with anyone"): A creates an event, makes a full-view link and a
 *     limited-view link in the calendar's settings, and each link's ICS feed answers with the
 *     event (its title in the full one, "Busy" in the limited one);
 *  2. a calendar from a URL ("Add calendar"): A subscribes to the full link, and the event shows
 *     in the subscribed calendar too;
 *  3. deleting the link closes its feed;
 *  4. public holidays ("Add public holidays"): A adds the United States holidays calendar, the
 *     server fills it, Christmas Day shows in the month view, and A deletes the calendar again.
 *
 * Every API answer that is not 2xx fails the step it happened in, except the ones listed in
 * `expectedFailures`. Run with the Account and Calendar apps built
 * (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 E2E_APP_MODE=sso npm run build:client):
 *
 *   VAULTDRIVE_DOMAIN=example.test E2E_DATA=/tmp/e2edata scripts/start-server.sh
 *   API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
 *   npx playwright test tests/calendar-feeds.spec.ts --reporter=list
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import http from 'node:http';

import { ApiRecorder } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const domain = 'vaultdrive.localhost';
const port = process.env.E2E_BASE_URL ? new URL(process.env.E2E_BASE_URL).port || '80' : process.env.PORT || '4173';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;
const calendarSettings = hostUrl('account', '/u/0/calendar/calendars');

const run = Date.now().toString(36);
const feedTitle = `e2e feed ${run}`;

const fetchFromHost = (app: string, path: string) =>
    new Promise<string>((resolve) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            let body = '';
            res.on('data', (chunk) => (body += chunk));
            res.on('end', () => resolve(res.statusCode === 200 ? body : ''));
        }).on('error', () => resolve(''));
    });

const expectedFailures: { method: string; path: RegExp; status: number }[] = [
    { method: 'GET', path: /\/core\/v4\/(users|auth\/sessions\/local\/key)$/, status: 401 },
    { method: 'GET', path: /\/auth\/v4\/sessions\/local\/key$/, status: 401 },
    { method: 'POST', path: /\/auth\/v4\/refresh$/, status: 422 },
    { method: 'POST', path: /\/core\/v4\/auth\/refresh$/, status: 422 },
    // The test reads a deleted link's feed on purpose.
    { method: 'GET', path: /\/calendar\/v1\/url\/[^/]+\/calendar\.ics$/, status: 404 },
];

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
let recorder: ApiRecorder;
let fullLink = '';
const failures: string[] = [];

test.beforeAll(async ({ browser }) => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    const served =
        (await fetchFromHost('calendar', '/')).includes('<html') && (await fetchFromHost('account', '/drive/signup')).includes('Sign-up');
    test.skip(!served, 'Needs the Account and Calendar apps (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client).');
    context = await browser.newContext({ viewport: { width: 1400, height: 900 }, timezoneId: 'UTC' });
    page = await context.newPage();
    recorder = new ApiRecorder();
    recorder.watch(page);
    page.on('response', async (res) => {
        const url = new URL(res.url());
        if (!/^\/(internal-)?api\//.test(url.pathname) || res.status() < 300 || res.status() === 304) {
            return;
        }
        const path = url.pathname.replace(/^\/(internal-)?api/, '');
        const method = res.request().method();
        if (expectedFailures.some((e) => e.method === method && e.path.test(path) && e.status === res.status())) {
            return;
        }
        const body = await res.text().catch(() => '');
        const line = `${res.status()} ${method} ${path} ${body.slice(0, 300)}`;
        console.log(`[api] ${line}`);
        failures.push(line);
    });
    page.on('console', (msg) => {
        if (msg.type() === 'error') {
            console.log(`[console] ${msg.text().slice(0, 300)}`);
        }
    });
});

test.afterAll(async () => {
    await context?.close();
});

test.beforeEach(() => {
    recorder?.reset();
    failures.length = 0;
});

test.afterEach(async ({}, testInfo) => {
    await recorder?.attach(testInfo);
    expect(failures, 'failed API calls').toEqual([]);
});

const dismissDialogs = async (p: Page) => {
    for (let i = 0; i < 8; i++) {
        const dialog = p.getByRole('dialog');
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

const noErrorToast = async (p: Page) => {
    await p.waitForTimeout(1_000);
    const toasts = await p.locator('.notification--error, .notification--warning').allInnerTexts();
    expect(toasts, 'error notifications').toEqual([]);
};

const openCalendar = async () => {
    await page.goto(hostUrl('calendar'));
    await page.waitForURL((url) => url.host === `account.${domain}:${port}`, { timeout: 60_000 });
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.getByRole('button', { name: 'Continue', exact: true }).click();
    }
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
    await page.waitForURL((url) => url.host === `calendar.${domain}:${port}`, { timeout: 60_000 });
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 90_000 });
    await dismissDialogs(page);
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeEnabled();
};

// Reads a feed from the page, so the request goes through the app's own /api. A branded build
// (minimal.mjs) writes links to the app's own host; Proton's unchanged one to calendar.proton.me,
// so only the path and query are used.
const readFeed = (link: string) =>
    page.evaluate(async (l) => {
        const parsed = new URL(l);
        const u = parsed.pathname + parsed.search;
        const res = await fetch(u);
        return { status: res.status, type: res.headers.get('content-type') || '', body: await res.text() };
    }, link);

// Settings > Calendars > the first calendar > Share with anyone > Create link.
const createLink = async (access: 'Limited' | 'Full') => {
    await page.getByRole('button', { name: /^Create a link to share with anyone/ }).click();
    const modal = page.getByRole('dialog');
    await expect(modal.getByRole('heading', { name: 'Create public link' })).toBeVisible();
    if (access === 'Full') {
        await modal.getByRole('button', { name: /Limited view/ }).click();
        await page.getByRole('option', { name: /Full view/ }).or(page.getByTitle(/Full view/)).first().click();
    }
    await modal.getByRole('button', { name: 'Create', exact: true }).click();
    const success = page.getByRole('dialog').filter({ hasText: 'Your calendar link' });
    await expect(success).toBeVisible({ timeout: 30_000 });
    const link = (await success.locator('.text-break-all').innerText()).trim();
    await success.getByRole('button', { name: 'Cancel' }).click();
    await expect(success).toBeHidden();
    return link;
};

test('share a calendar with a public link and read its feeds', async () => {
    await openCalendar();
    await page.getByTestId('calendar-view:new-event-button').click();
    await expect(page.getByPlaceholder('Add title')).toBeVisible({ timeout: 30_000 });
    await page.getByPlaceholder('Add title').fill(feedTitle);
    await page.getByTestId('create-event-modal:save').click();
    await expect(page.getByTestId('create-event-modal:save')).toBeHidden({ timeout: 30_000 });
    await expect(page.getByText(feedTitle, { exact: true }).first()).toBeVisible();

    await page.goto(calendarSettings);
    await page.getByRole('link', { name: 'Open settings' }).first().click();
    await expect(page.getByRole('heading', { name: 'Share with anyone' })).toBeVisible({ timeout: 30_000 });
    await noErrorToast(page);

    const full = await createLink('Full');
    expect(full).toMatch(/^https?:\/\/[^/]+\/api\/calendar\/v1\/url\/[^/]+\/calendar\.ics\?CacheKey=[^&]+&PassphraseKey=.+$/);
    let feed = await readFeed(full);
    expect(feed.status, 'full feed').toBe(200);
    expect(feed.type).toContain('text/calendar');
    expect(feed.body).toContain('BEGIN:VCALENDAR');
    expect(feed.body).toContain(`SUMMARY:${feedTitle}`);

    const limited = await createLink('Limited');
    expect(limited).not.toContain('PassphraseKey');
    feed = await readFeed(limited);
    expect(feed.status, 'limited feed').toBe(200);
    expect(feed.body).toContain('SUMMARY:Busy');
    expect(feed.body).not.toContain(feedTitle);

    fullLink = full;
    await noErrorToast(page);
    expect(recorder.find('POST', '/calendar/v1/{id}/urls').length, 'links made').toBe(2);
});

test('subscribe to a calendar by its URL', async () => {
    // Settings > Calendars > Other calendars > Add calendar, with the full link made above: the
    // server reads it in process, encrypts its events to the new calendar's key, and the app
    // shows the event twice, in the calendar and in its subscribed copy.
    await page.goto(calendarSettings);
    await page.getByTestId('subscribed-calendars-section').getByTestId('calendar-setting-page:add-calendar').click();
    const modal = page.getByRole('dialog');
    await modal.getByTestId('input:calendar-subscription').fill(fullLink);
    await modal.getByRole('button', { name: 'Add calendar', exact: true }).click();
    await expect(modal).toBeHidden({ timeout: 30_000 });
    await noErrorToast(page);
    expect(recorder.find('POST', '/calendar/v1/subscription/validate').length, 'validated').toBe(1);

    await expect(async () => {
        await page.goto(hostUrl('calendar'));
        await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 30_000 });
        await expect(page.getByText(feedTitle, { exact: true })).toHaveCount(2, { timeout: 10_000 });
    }).toPass({ timeout: 90_000 });
    await noErrorToast(page);
});

test('delete a public link', async () => {
    await page.goto(calendarSettings);
    await page.getByRole('link', { name: 'Open settings' }).first().click();
    await expect(page.getByRole('heading', { name: 'Share with anyone' })).toBeVisible({ timeout: 30_000 });
    // The links are listed; delete the full one and its feed is gone.
    const table = page.locator('table').filter({ hasText: 'Full view' });
    await expect(table.getByRole('row').filter({ hasText: 'Limited view' })).toHaveCount(1);
    // The row's actions: "Copy link", and the dropdown next to it.
    await table.getByRole('row').filter({ hasText: 'Full view' }).locator('button').last().click();
    await page.getByRole('button', { name: 'Delete link' }).first().click();
    await page.locator('dialog button[type="submit"]', { hasText: 'Delete link' }).click();
    await expect(page.getByText('Link deleted')).toBeVisible({ timeout: 30_000 });
    const feed = await readFeed(fullLink);
    expect(feed.status, 'deleted link').toBe(404);
    await noErrorToast(page);
    expect(recorder.find('DELETE', '/calendar/v1/{id}/urls/{id}').length, 'link deleted').toBe(1);

    // Clean up the event.
    await page.goto(hostUrl('calendar'));
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 60_000 });
    // Hide the subscribed calendar (the second in the sidebar), and delete the event itself.
    const subscribed = page.locator('[data-testid^="calendar-checkbox-"]').nth(1);
    await subscribed.click();
    await expect(page.getByText(feedTitle, { exact: true })).toHaveCount(1, { timeout: 30_000 });
    await page.getByText(feedTitle, { exact: true }).first().click();
    await page.getByRole('button', { name: 'Delete' }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
    await expect(page.getByText(feedTitle, { exact: true })).toBeHidden({ timeout: 30_000 });
});

test('add and remove a public holidays calendar', async () => {
    await page.goto(calendarSettings);
    await page.getByTestId('calendar-setting-page:add-holidays-calendar').click();
    const modal = page.getByRole('dialog', { name: 'Add public holidays' });
    await modal.getByTestId('country-select').click();
    await page.getByRole('searchbox').or(page.getByPlaceholder(/Filter|Search/)).first().fill('United States');
    await page.getByRole('option', { name: /United States/ }).or(page.getByTitle('United States')).first().click();
    await modal.getByTestId('holidays-calendar-modal:submit').click();
    await expect(modal).toBeHidden({ timeout: 30_000 });
    await noErrorToast(page);
    expect(recorder.find('GET', '/calendar/v1/directory').length, 'directory read').toBeGreaterThan(0);
    expect(recorder.find('POST', '/calendar/v1/{id}/invitations/{id}/join').length, 'joined').toBe(1);

    // The server computes the holidays and writes them to the new calendar.
    await expect(async () => {
        await page.goto(hostUrl('calendar', `/month/${new Date().getUTCFullYear()}/12/25`));
        await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 30_000 });
        await expect(page.getByText('Christmas Day').first()).toBeVisible({ timeout: 10_000 });
    }).toPass({ timeout: 90_000 });
    await noErrorToast(page);

    // Its settings page deletes it. The calendar is the user's own here (Proton's belong to
    // Proton), so the app deletes it as an owned calendar rather than with the managed route.
    await page.goto(calendarSettings);
    await page.getByRole('row').filter({ hasText: 'Holidays in United States' }).getByRole('link', { name: 'Open settings' }).click();
    await page.getByRole('button', { name: 'Delete', exact: true }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText('Calendar removed')).toBeVisible({ timeout: 30_000 });
    expect(
        recorder.find('DELETE', '/calendar/v1/{id}').filter((c) => /^\/calendar\/v1\/\{id\}(\/managed)?$/.test(c.path)).length,
        'removed'
    ).toBe(1);
});
