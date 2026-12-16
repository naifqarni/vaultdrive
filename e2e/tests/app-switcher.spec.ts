/**
 * Separate apps on one account (web/scripts/app-switcher.mjs): Drive, Docs, Chat, Calendar and
 * Contacts are reached from the app switcher in the top bar, not from tabs inside Drive.
 *
 *   - The switcher lists the five apps. Drive (this app) and Contacts (a page of the Drive app)
 *     open in this tab; Docs, Calendar and Chat in a new one, each at its own host. Chat's address
 *     is the server's (VAULTDRIVE_CHAT_URL), and its entry is a plain link out (noopener).
 *   - Contacts is a page of its own at /people, with no Drive around it, where a contact is added.
 *   - Drive's old Calendar page (/cal) goes on to the Calendar app.
 *   - "New document" makes a Proton document and opens Docs in a new tab.
 *
 * Starts at http://localhost:<port>, like docs-flows: the apps find each other by host name
 * (docs.localhost, calendar.localhost), which serve-client.mjs serves. The server runs with a chat
 * address (ci-run.sh, scenario app-switcher). Calendar's own switcher is checked in calendar.spec.ts.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { handleOnboarding } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const chatOrigin = process.env.E2E_CHAT_ORIGIN || '';
const port = Number(process.env.PORT || 4173);
const driveURL = `http://localhost:${port}`;
const shots = 'test-results/app-switcher';
const contact = `Switcher ${Date.now().toString(36)}`;

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');

let context: BrowserContext;
let page: Page;
const errors: string[] = [];

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    page = await context.newPage();
    page.on('pageerror', (e) => errors.push(e.message));
    await handleOnboarding(page);
    await page.goto(`${driveURL}/login`);
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page).toHaveURL(/\/folder\//, { timeout: 60_000 });
});

test.afterAll(async () => {
    await context?.close();
});

const openSwitcher = async (on: Page = page) => {
    await on.getByTestId('vd-app-switcher').filter({ visible: true }).first().click();
    await expect(on.locator('.vd-switcher')).toBeVisible();
};

const entry = (app: string, on: Page = page) => on.locator('.vd-switcher').getByTestId(`vd-app-switcher-${app}`);

test('the switcher lists the apps, each at its own address', async () => {
    await openSwitcher();
    const drive = entry('drive');
    await expect(drive).toHaveAttribute('aria-current', 'page');
    await expect(drive).toHaveAttribute('target', '_self');
    expect(new URL((await drive.getAttribute('href'))!).host).toBe(`localhost:${port}`);

    for (const [app, host] of [
        ['docs', `docs.localhost:${port}`],
        ['calendar', `calendar.localhost:${port}`],
    ]) {
        const link = entry(app);
        expect(new URL((await link.getAttribute('href'))!).host, app).toBe(host);
        await expect(link).toHaveAttribute('target', '_blank');
        await expect(link).toHaveAttribute('rel', /noopener/);
        await expect(link).not.toHaveAttribute('aria-current', 'page');
    }

    const contacts = entry('contacts');
    expect(new URL((await contacts.getAttribute('href'))!).pathname).toMatch(/^(\/u\/\d+)?\/people$/);
    await expect(contacts).toHaveAttribute('target', '_self');

    // Chat: the server's chat address, a plain link out; Drive frames no chat.
    if (chatOrigin) {
        const chat = entry('chat');
        await expect(chat).toHaveAttribute('href', `${chatOrigin}/`);
        await expect(chat).toHaveAttribute('target', '_blank');
        await expect(chat).toHaveAttribute('rel', /noopener/);
    }
    expect(await page.locator('iframe[src*="chat"]').count()).toBe(0);

    await expect(page.locator('.vd-switcher-foot')).toContainText(username);
    expect(new URL((await entry('account').getAttribute('href'))!).host).toBe(`account.localhost:${port}`);
    await page.screenshot({ path: `${shots}/1-switcher.png` });
    await page.keyboard.press('Escape');
});

test('Contacts is an app of its own, where a contact is added', async () => {
    await openSwitcher();
    await entry('contacts').click();
    await expect(page).toHaveURL(/\/people$/);
    const app = page.getByTestId('vd-contacts-app');
    await expect(app).toBeVisible({ timeout: 30_000 });
    // No Drive around it: no file list, no New button, no Drive sidebar.
    await expect(page.getByRole('button', { name: /^New/ })).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'My files' })).toHaveCount(0);

    await app.getByTestId('contacts:add-contact').click();
    const dialog = page.getByRole('dialog');
    await dialog.getByPlaceholder(/First name/).fill(contact);
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog).toBeHidden();
    await expect(app.getByText(contact).first()).toBeVisible();

    // Here, Contacts is the current app.
    await openSwitcher();
    await expect(entry('contacts')).toHaveAttribute('aria-current', 'page');
    await expect(entry('drive')).not.toHaveAttribute('aria-current', 'page');
    await page.keyboard.press('Escape');
    await page.screenshot({ path: `${shots}/2-contacts.png` });

    // Clean up: the contact goes.
    await app.getByText(contact).first().click();
    await page.getByRole('dialog').getByRole('button', { name: /Delete/ }).first().click();
    await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).last().click();
    await expect(app.getByText(contact)).toHaveCount(0);

    // Back to Drive from the switcher.
    await openSwitcher();
    await entry('drive').click();
    await expect(page).toHaveURL(/\/folder\//, { timeout: 30_000 });
});

test("Drive's old Calendar page goes on to the Calendar app", async () => {
    const leaving = page.waitForRequest((req) => req.isNavigationRequest() && new URL(req.url()).host === `calendar.localhost:${port}`);
    await page.goto(`${driveURL}/cal`).catch(() => undefined);
    await leaving;
    await page.goto(driveURL);
    await expect(page).toHaveURL(/\/folder\//, { timeout: 60_000 });
});

test('"New document" opens Docs in a new tab', async () => {
    test.skip(process.env.E2E_DOCS !== '1', 'set E2E_DOCS=1 (needs the Docs build)');
    await page.getByRole('button', { name: /^New/ }).first().click();
    const item = page.getByTestId('dropdown-create-document');
    await expect(item).toBeVisible();
    await page.screenshot({ path: `${shots}/3-new-menu.png` });
    // The office suite's own "New document" is gone, so the menu has one.
    await expect(page.getByTestId('dropdown-office-new-document')).toHaveCount(0);
    await expect(page.getByTestId('dropdown-office-new-spreadsheet')).toBeVisible();
    const [docs] = await Promise.all([context.waitForEvent('page'), item.click()]);
    await docs.waitForURL((url) => url.hostname.startsWith('docs.'), { timeout: 60_000 });
    await docs.close();
});

test('no page errors', () => {
    expect(errors).toEqual([]);
});
