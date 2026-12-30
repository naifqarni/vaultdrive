/**
 * Proton Calendar (applications/calendar) against the server: sign in through the Account app,
 * open Calendar, create an event, and find it again after a reload. Calendar is built in SSO mode
 * (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client) and served for calendar.* hosts,
 * so it shares the Account app's sign-in with Drive.
 *
 * On first use the app creates the user's default calendar itself (POST /calendar/v1 and its keys),
 * so this also covers calendar setup. Independent of the other specs; it deletes its event at the
 * end.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import http from 'node:http';

import { ApiRecorder, handleOnboarding } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const domain = 'vaultdrive.localhost';
const port = process.env.E2E_BASE_URL ? new URL(process.env.E2E_BASE_URL).port || '80' : process.env.PORT || '4173';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;

const run = Date.now().toString(36);
const title = `e2e meeting ${run}`;

// GET a path from the proxy for a given host name (asks 127.0.0.1 with that Host header).
const fetchFromHost = (app: string, path: string) =>
    new Promise<string>((resolve) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            let body = '';
            res.on('data', (chunk) => (body += chunk));
            res.on('end', () => resolve(res.statusCode === 200 ? body : ''));
        }).on('error', () => resolve(''));
    });

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();
const serverErrors: string[] = [];

test.beforeAll(async ({ browser }) => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    const served = (await fetchFromHost('calendar', '/')).includes('<html') && (await fetchFromHost('account', '/drive/signup')).includes('Sign-up');
    test.skip(!served, 'Needs the Account and Calendar apps (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1 npm run build:client).');
    context = await browser.newContext({ viewport: { width: 1280, height: 800 }, timezoneId: 'UTC' });
    page = await context.newPage();
    recorder.watch(page);
    page.on('response', (res) => {
        if (res.status() >= 500 && res.url().includes('/api/')) {
            serverErrors.push(`${res.status()} ${res.request().method()} ${new URL(res.url()).pathname}`);
        }
    });
    await handleOnboarding(page);
});

test.afterAll(async () => {
    try {
        if (page && !page.isClosed()) {
            const event = page.getByText(title, { exact: true }).first();
            if (await event.isVisible({ timeout: 5_000 }).catch(() => false)) {
                await event.click();
                await page.getByRole('button', { name: 'Delete' }).first().click();
                await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
                await expect(event).toBeHidden();
            }
        }
    } catch (error) {
        console.warn(`calendar flow: could not delete "${title}": ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    expect(serverErrors, 'server errors').toEqual([]);
});

// Calendar's first-run dialogs (the welcome tour, the time zone question): step through or close
// whichever shows. The tour opens a moment after the week view.
const dismissDialogs = async () => {
    for (let i = 0; i < 8; i++) {
        const dialog = page.getByRole('dialog');
        if (!(await dialog.first().isVisible({ timeout: i === 0 ? 10_000 : 3_000 }).catch(() => false))) {
            return;
        }
        const close = dialog.getByRole('button', { name: /^(Close|Got it|Skip|Cancel|Continue|Get started|Next|Done|Keep current time zone|No|Not now)$/ });
        if (!(await close.first().isVisible().catch(() => false))) {
            return;
        }
        await close.first().click();
    }
};

test('open Calendar', async () => {
    // Calendar in SSO mode sends the browser to account.<domain> to sign in; the Account app
    // hands a forked session back to calendar.<domain>.
    await page.goto(hostUrl('calendar'));
    await page.waitForURL((url) => url.host === `account.${domain}:${port}`, { timeout: 60_000 });
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.getByRole('button', { name: 'Continue', exact: true }).click();
    }
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: /^(Sign in|Continue)$/ }).click();
    await page.waitForURL((url) => url.host === `calendar.${domain}:${port}`, { timeout: 60_000 });
    // The first time, the app creates the default calendar before the week view shows.
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 90_000 });
    await dismissDialogs();
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeEnabled();
});

test('create an event', async () => {
    // Right after the first calendar is set up the app may reload itself once: retry the click.
    await expect(async () => {
        await page.getByTestId('calendar-view:new-event-button').click();
        await expect(page.getByPlaceholder('Add title')).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
    // One default reminder, a device one: the server sends no reminder emails, and an email
    // reminder in the defaults showed as a second row with a blank type (calDefaultPartDayNotifications).
    await expect(page.getByRole('dialog').getByText('minutes before', { exact: true })).toHaveCount(1);
    await page.getByPlaceholder('Add title').fill(title);
    await page.getByTestId('create-event-modal:save').click();
    await expect(page.getByTestId('create-event-modal:save')).toBeHidden({ timeout: 30_000 });
    await expect(page.getByText(title, { exact: true }).first()).toBeVisible();

    // From the server, not the app's cache.
    await page.reload();
    await expect(page.getByTestId('calendar-view:new-event-button')).toBeVisible({ timeout: 60_000 });
    await dismissDialogs();
    await expect(page.getByText(title, { exact: true }).first()).toBeVisible({ timeout: 30_000 });
});

test('switch to Drive', async () => {
    // The app switcher every app shares (web/scripts/app-switcher.mjs), in place of Proton's.
    await page.getByTestId('vd-app-switcher').first().click();
    const switcher = page.locator('.vd-switcher');
    const drive = switcher.getByTestId('vd-app-switcher-drive');
    await expect(drive).toHaveAttribute('href', new RegExp(`^http://drive\\.${domain.replace('.', '\\.')}:${port}/`));
    await expect(drive).toHaveAttribute('target', '_blank');
    // Calendar is this app: current, and opens in this tab.
    await expect(switcher.getByTestId('vd-app-switcher-calendar')).toHaveAttribute('aria-current', 'page');
    await expect(switcher.getByTestId('vd-app-switcher-calendar')).toHaveAttribute('target', '_self');
    for (const app of ['docs', 'contacts']) {
        await expect(switcher.getByTestId(`vd-app-switcher-${app}`)).toBeVisible();
    }
    await page.screenshot({ path: 'test-results/app-switcher/calendar.png' });
    await page.keyboard.press('Escape');
});
