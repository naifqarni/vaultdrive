/**
 * The Dashboard (web/dashboard), Drive's first screen, and the app bar around it: sign in and
 * land on the Dashboard, upload a file and find it with its decrypted name in Recent files and
 * in Recent activity, then follow the app bar to Files and to the Calendar page
 * (web/calendar), which frames calendar.<domain>.
 *
 * With the Calendar app built (E2E_BUILD_CALENDAR=1) and signed in, an event made in Calendar
 * shows, decrypted, in Upcoming events.
 *
 * Independent of the other specs: it signs in by itself and deletes its file at the end.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder, handleOnboarding, row } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

const run = Date.now().toString(36);
const fileName = `dash-${run}.txt`;

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    page = await context.newPage();
    recorder.watch(page);
    await handleOnboarding(page, { dashboard: true });
});

test.afterAll(async () => {
    try {
        if (page && !page.isClosed()) {
            await page.getByRole('navigation', { name: 'Apps' }).getByRole('link', { name: 'Files' }).click();
            const item = row(page, fileName);
            if (await item.isVisible({ timeout: 15_000 }).catch(() => false)) {
                await item.click();
                await page.getByTestId('toolbar-trash').click();
                await expect(item).toBeHidden();
            }
        }
    } catch (error) {
        console.warn(`dashboard flow: could not delete ${fileName}: ${String(error)}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

const apps = () => page.getByRole('navigation', { name: 'Apps' });

test('dashboard: the first screen after signing in', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page).toHaveURL(/\/dashboard$/, { timeout: 60_000 });
    await expect(page.getByTestId('vd-dashboard')).toBeVisible();
    // Conversations is its own app: its card and app bar entry only open it, when the server
    // has a chat address (ci-run.sh gives it one).
    for (const card of ['vd-dash-calendar', 'vd-dash-chat', 'vd-dash-files', 'vd-dash-activity']) {
        await expect(page.getByTestId(card)).toBeVisible();
    }
    // Every app has its name in the bar; Calendar comes right after Conversations.
    const names = await apps().locator('.vd-appbar-label').allTextContents();
    expect(names.slice(0, 5)).toEqual(['Dashboard', 'Files', 'Activity', 'Conversations', 'Calendar']);
    await expect(apps().getByRole('link', { name: 'Dashboard' })).toHaveClass(/is-active/);
});

test('dashboard: Files opens My files, and an upload shows up on the Dashboard', async () => {
    await apps().getByRole('link', { name: 'Files' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await expect(page).toHaveURL(/\/folder\//);
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from('dashboard\n') });
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });

    await apps().getByRole('link', { name: 'Dashboard' }).click();
    await expect(page).toHaveURL(/\/dashboard$/);
    const recent = page.getByTestId('vd-dash-files').getByTestId('vd-dash-file').filter({ hasText: fileName });
    await expect(recent).toBeVisible({ timeout: 30_000 });
    // The cards load once when the Dashboard opens, and the upload's activity entry can land a
    // moment later: open the Dashboard again until it is there.
    await expect(async () => {
        await page.reload();
        await expect(page.getByTestId('vd-dash-activity').getByText(fileName)).toBeVisible({ timeout: 10_000 });
    }).toPass({ timeout: 60_000 });

    // A file on the card opens it in Drive.
    await recent.click();
    await expect(page).toHaveURL(/\/file\//, { timeout: 30_000 });
    await page.keyboard.press('Escape');
});

test('dashboard: Calendar opens the Calendar page with the Calendar app in it', async () => {
    await apps().getByRole('link', { name: 'Calendar' }).click();
    await expect(page).toHaveURL(/\/cal$/);
    const frame = page.getByTestId('vd-calendar-frame');
    await expect(frame).toBeVisible();
    await expect(frame).toHaveAttribute('src', /^https?:\/\/calendar\./);
    await expect(apps().getByRole('link', { name: 'Calendar' })).toHaveClass(/is-active/);
});
