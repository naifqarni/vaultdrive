/**
 * The guided first use (web/first-use): the walkthrough of what protects a person's files, in
 * place of Proton's welcome dialog. Replayed with ?tour and from the account menu, stepped
 * through to the end, and gone after "Start using Drive". Changes nothing in the account but
 * the welcome flag, which a finished walkthrough sets (PUT /core/v4/settings/welcome).
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { ApiRecorder } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    page = await context.newPage();
    recorder.watch(page);
});

test.afterAll(async () => {
    await context?.close();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

const tour = () => page.getByTestId('vd-first-use');

test('first use: steps through the walkthrough from ?tour', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    // A new account gets the walkthrough by itself; any other gets it from ?tour.
    if (!(await tour().isVisible({ timeout: 30_000 }).catch(() => false))) {
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
        await page.goto('/?tour');
    }
    await expect(tour()).toBeVisible({ timeout: 60_000 });
    await expect(tour()).toHaveAttribute('data-step', 'welcome');
    await expect(tour()).toContainText('encrypted in this browser before it is uploaded');

    const seen: string[] = [];
    for (let i = 0; i < 8; i++) {
        const step = (await tour().getAttribute('data-step')) || '';
        seen.push(step);
        if (step === 'done') {
            break;
        }
        await tour().getByTestId('vd-first-use-next').click();
        await expect(tour()).not.toHaveAttribute('data-step', step);
    }
    expect(seen[0]).toBe('welcome');
    expect(seen).toEqual(expect.arrayContaining(['encrypt', 'keys', 'sharing', 'done']));
    await expect(tour().getByTestId('vd-first-use-move')).toBeVisible();

    await tour().getByTestId('vd-first-use-back').click();
    await expect(tour()).toHaveAttribute('data-step', 'sharing');
    await tour().getByTestId('vd-first-use-next').click();

    await tour().getByTestId('vd-first-use-next').click();
    await expect(tour()).toBeHidden();
});

test('first use: the account menu offers it again', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await expect(tour()).toBeHidden();
    await page.getByTestId('heading:userdropdown').click();
    await page.getByTestId('userdropdown:button:tour').click();
    await expect(tour()).toBeVisible();
    await expect(tour()).toHaveAttribute('data-step', 'welcome');
    await tour().getByTestId('vd-first-use-skip').click();
    await expect(tour()).toBeHidden();
});
