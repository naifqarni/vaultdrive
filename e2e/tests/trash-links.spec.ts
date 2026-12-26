/**
 * Trash in depth and public link options, driven through Proton's Drive web client.
 *
 * Trash: a folder with nested children goes to the trash and comes back whole; several items at
 * once; an item whose parent is also in the trash; delete permanently (the storage shown in the
 * sidebar goes down); "Empty trash". The last one empties the whole trash of the account, so it
 * runs only on a throwaway server: set E2E_EMPTY_TRASH=1.
 *
 * Public links: a folder link opened logged out (browse, download a file, download the folder),
 * a password, an expiry date, deleting the link, a file link with a preview, and a link with
 * edit access (upload into the shared folder from the public page).
 *
 * Independent of the other specs: each group signs in by itself and deletes its folder at the end.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { ApiRecorder, deleteForever, handleOnboarding, readDownload, selectOnly } from './helpers';

// Rows by exact name: the trash and search lists show each item's location, which holds the
// names of its parents.
const row = (page: Page, name: string) =>
    page.getByTestId('drive-explorer-row').filter({ has: page.getByText(name, { exact: true }) });
const selectItem = async (page: Page, name: string) => {
    await expect(row(page, name)).toBeVisible();
    await selectOnly(row(page, name));
};
const openFolder = async (page: Page, name: string) => {
    await expect(row(page, name)).toBeVisible();
    await row(page, name).dblclick();
    await expect(row(page, name)).toBeHidden();
};

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const run = Date.now().toString(36);

const recorder = new ApiRecorder();
const consoleErrors: string[] = [];

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

const newSignedInPage = async (browser: Browser) => {
    const context = await browser.newContext();
    const page = await context.newPage();
    recorder.watch(page);
    watchConsole(page);
    await handleOnboarding(page);
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    return { context, page };
};

const watchConsole = (page: Page) => {
    page.on('console', (message) => {
        if (message.type() === 'error') {
            consoleErrors.push(`${page.url()}: ${message.text()}`);
        }
    });
    page.on('pageerror', (error) => consoleErrors.push(`${page.url()}: ${error.message}`));
};

test.afterAll(() => {
    if (consoleErrors.length) {
        console.log(`browser console errors:\n${consoleErrors.slice(0, 60).join('\n')}`);
    }
});

const createFolder = async (page: Page, name: string) => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(name);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, name)).toBeVisible();
};

const upload = async (page: Page, files: { name: string; mimeType: string; buffer: Buffer }[]) => {
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('toolbar-upload-file').click(),
    ]);
    await chooser.setFiles(files);
    for (const file of files) {
        await expect(row(page, file.name)).toBeVisible({ timeout: 60_000 });
    }
    // Done when the upload panel has none of them still going (a running upload reads
    // "Encrypting on this device as it uploads", web/scripts/ledger-drive.mjs): the list
    // redraws the row when its upload completes, and a selection made before that is lost.
    await expect
        .poll(
            async () => {
                const going: string[] = [];
                for (const r of await page.getByTestId('transfer-item-row').all()) {
                    const name = (await r.getByTestId('transfer-row:name').textContent().catch(() => '')) || '';
                    const status = (await r.getByTestId('transfer-row:status').textContent().catch(() => '')) || '';
                    if (files.some((f) => name.includes(f.name)) && /Uploading|Encrypting|Preparing|Waiting|Paused/.test(status)) {
                        going.push(`${name}: ${status}`);
                    }
                }
                return going;
            },
            { timeout: 120_000 }
        )
        .toEqual([]);
};

const text = (name: string, content: string) => ({ name, mimeType: 'text/plain', buffer: Buffer.from(content) });

/** Selects several rows with their checkboxes. */
const selectMany = async (page: Page, names: string[]) => {
    for (const name of names) {
        const item = row(page, name);
        await expect(item).toBeVisible();
        await item.hover();
        await item.getByRole('checkbox').check();
    }
};

const goToTrash = async (page: Page) => {
    await page.getByRole('link', { name: 'Trash', exact: true }).click();
    await expect(page).toHaveURL(/\/trash/);
};

const usedSpace = async (page: Page) => {
    const el = page.getByTestId('app-used-space').first();
    await expect(el).toBeVisible();
    return (await el.textContent())?.trim() || '';
};

/** "3.02 MB" -> bytes (approximately), for comparisons. */
const parseSize = (value: string) => {
    const match = /([\d.,]+)\s*([KMGT]?B)/i.exec(value.replace(/ /g, ' '));
    if (!match) {
        return NaN;
    }
    const units: Record<string, number> = { B: 1, KB: 1024, MB: 1024 ** 2, GB: 1024 ** 3, TB: 1024 ** 4 };
    return parseFloat(match[1].replace(',', '.')) * units[match[2].toUpperCase()];
};

test.describe.serial('trash', () => {
    const root = `e2e-trash-${run}`;
    const tree = `tree-${run}`;
    const sub = `sub-${run}`;
    const top = `top-${run}.txt`;
    const deep = `deep-${run}.txt`;
    const many = [`a-${run}.txt`, `b-${run}.txt`, `c-${run}.txt`];
    const big = `big-${run}.bin`;
    let context: BrowserContext;
    let page: Page;
    let rootUrl = '';

    test.beforeAll(async ({ browser }) => {
        test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
        ({ context, page } = await newSignedInPage(browser));
    });

    test.afterAll(async () => {
        test.setTimeout(180_000);
        if (page && process.env.E2E_KEEP !== '1') {
            await deleteForever(page, [root]).catch((e) => console.warn(`trash cleanup: ${e}`));
        }
        await context?.close();
    });

    test('trash: set up a nested folder', async () => {
        await createFolder(page, root);
        await openFolder(page, root);
        rootUrl = page.url();
        await createFolder(page, tree);
        await openFolder(page, tree);
        await upload(page, [text(top, 'top\n')]);
        await createFolder(page, sub);
        await openFolder(page, sub);
        await upload(page, [text(deep, 'deep\n')]);
        await page.goto(rootUrl);
        await upload(page, many.map((name) => text(name, `${name}\n`)));
    });

    test('trash: a folder with nested children', async () => {
        await selectItem(page, tree);
        await page.getByTestId('toolbar-trash').click();
        await expect(row(page, tree)).toBeHidden();
        await page.reload();
        await expect(row(page, many[0])).toBeVisible();
        await expect(row(page, tree)).toBeHidden();

        // Only the folder is listed in the trash, not its children.
        await goToTrash(page);
        await expect(row(page, tree)).toBeVisible();
        await expect(row(page, sub)).toBeHidden();
        await expect(row(page, deep)).toBeHidden();
        await expect(row(page, top)).toBeHidden();
    });

    test('trash: children of a trashed folder are not found by search', async () => {
        const field = page.locator('.searchfield-container input');
        await field.click();
        await expect(field).not.toHaveAttribute('readonly', /.*/, { timeout: 120_000 });
        const gotIt = page.getByRole('button', { name: 'Got it' });
        if (await gotIt.isVisible({ timeout: 5_000 }).catch(() => false)) {
            await gotIt.click();
        }
        await field.fill(`deep-${run}`);
        await field.press('Enter');
        await expect(page).toHaveURL(/\/search/);
        // Give the results time to show, then check the trashed child is not among them.
        await expect(page.getByText(/Found \d+ result|No results found/).first()).toBeVisible({ timeout: 60_000 });
        await expect(row(page, deep)).toBeHidden();
    });

    test('trash: restore brings back the whole tree', async () => {
        test.setTimeout(240_000);
        await goToTrash(page);
        await selectItem(page, tree);
        await page.getByTestId('toolbar-restore').click();
        await expect(row(page, tree)).toBeHidden();

        await page.goto(rootUrl);
        await openFolder(page, tree);
        await expect(row(page, top)).toBeVisible();
        await openFolder(page, sub);
        await expect(row(page, deep)).toBeVisible();

        // Search finds the restored child again, once the index has caught up with the event
        // (the client re-walks a restored folder's subtree).
        const field = page.locator('.searchfield-container input');
        await expect
            .poll(
                async () => {
                    // A fresh page each time: the results page does not search again for
                    // the same words.
                    await page.goto(rootUrl);
                    await expect(field).not.toHaveAttribute('readonly', /.*/, { timeout: 60_000 });
                    await field.fill(`deep-${run}`);
                    await field.press('Enter');
                    return row(page, deep)
                        .waitFor({ timeout: 5_000 })
                        .then(() => true)
                        .catch(() => false);
                },
                { timeout: 150_000, intervals: [5_000] }
            )
            .toBe(true);
    });

    test('trash: several items at once, restore several', async () => {
        await page.goto(rootUrl);
        await selectMany(page, many);
        await page.getByTestId('toolbar-trash').click();
        for (const name of many) {
            await expect(row(page, name)).toBeHidden();
        }

        await goToTrash(page);
        for (const name of many) {
            await expect(row(page, name)).toBeVisible();
        }
        await selectMany(page, many.slice(0, 2));
        await page.getByTestId('toolbar-restore').click();
        await expect(page.getByText('2 items restored from trash')).toBeVisible();
        await expect(row(page, many[0])).toBeHidden();
        await expect(row(page, many[1])).toBeHidden();
        await expect(row(page, many[2])).toBeVisible();

        await page.goto(rootUrl);
        await expect(row(page, many[0])).toBeVisible();
        await expect(row(page, many[1])).toBeVisible();
        await expect(row(page, many[2])).toBeHidden();
    });

    test('trash: restore an item whose parent is also in the trash', async () => {
        // Trash the child first, then its parent: both are listed in the trash.
        await page.goto(rootUrl);
        await openFolder(page, tree);
        await selectItem(page, sub);
        await page.getByTestId('toolbar-trash').click();
        await expect(row(page, sub)).toBeHidden();
        await page.goto(rootUrl);
        await selectItem(page, tree);
        await page.getByTestId('toolbar-trash').click();
        await expect(row(page, tree)).toBeHidden();

        await goToTrash(page);
        await expect(row(page, tree)).toBeVisible();
        await expect(row(page, sub)).toBeVisible();

        // The child cannot go back into a folder that is in the trash: the client shows the error
        // and the child stays in the trash.
        await selectItem(page, sub);
        await page.getByTestId('toolbar-restore').click();
        await expect(page.locator('.notifications-container').getByText(/parent|not available|trash/i).first()).toBeVisible();
        await page.reload();
        await expect(row(page, sub)).toBeVisible();

        // Restoring the parent first, then the child, works.
        await selectItem(page, tree);
        await page.getByTestId('toolbar-restore').click();
        await expect(row(page, tree)).toBeHidden();
        await selectItem(page, sub);
        await page.getByTestId('toolbar-restore').click();
        await expect(row(page, sub)).toBeHidden();
        await page.goto(rootUrl);
        await openFolder(page, tree);
        await openFolder(page, sub);
        await expect(row(page, deep)).toBeVisible();
    });

    test('trash: delete permanently lowers the storage used', async () => {
        await page.goto(rootUrl);
        const before = parseSize(await usedSpace(page));
        // 3 MiB of random bytes, so the change shows in the sidebar's rounded figure.
        const buffer = Buffer.alloc(3 * 1024 * 1024);
        for (let i = 0; i < buffer.length; i += 4) {
            buffer.writeUInt32LE((Math.random() * 0xffffffff) >>> 0, i);
        }
        await upload(page, [{ name: big, mimeType: 'application/octet-stream', buffer }]);
        await expect.poll(async () => parseSize(await usedSpace(page)), { timeout: 60_000 }).toBeGreaterThan(before + 2 * 1024 * 1024);
        const withFile = parseSize(await usedSpace(page));

        // The list can redraw the new row once more (its events) and drop the selection before
        // Trash is clicked: select and click again until the trash call goes out.
        await expect(async () => {
            await selectItem(page, big);
            const sent = page.waitForRequest((r) => /\/trash_multiple$/.test(new URL(r.url()).pathname), { timeout: 5_000 });
            await page.getByTestId('toolbar-trash').click({ timeout: 5_000 });
            await sent;
        }).toPass({ timeout: 60_000 });
        await expect(row(page, big)).toBeHidden();
        await goToTrash(page);
        await selectMany(page, [big, many[2]]);
        await page.getByTestId('toolbar-delete').click();
        await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently', exact: true }).click();
        await expect(row(page, big)).toBeHidden();
        await expect(row(page, many[2])).toBeHidden();
        await page.reload();
        await expect(page.getByTestId('empty-trash')).toBeVisible();
        await page.waitForTimeout(2_000);
        await expect(row(page, big)).toBeHidden();

        // The sidebar follows (through the events), and so does a fresh load.
        await expect.poll(async () => parseSize(await usedSpace(page)), { timeout: 60_000 }).toBeLessThan(withFile - 2 * 1024 * 1024);
    });

    test('trash: empty trash', async () => {
        test.skip(process.env.E2E_EMPTY_TRASH !== '1', 'Empties the whole trash of the account: set E2E_EMPTY_TRASH=1.');
        await page.goto(rootUrl);
        await selectMany(page, many.slice(0, 2));
        await page.getByTestId('toolbar-trash').click();
        await expect(row(page, many[0])).toBeHidden();
        await goToTrash(page);
        await expect(row(page, many[0])).toBeVisible();
        await page.getByTestId('empty-trash').click();
        await page.getByRole('dialog').getByRole('button', { name: 'Empty trash', exact: true }).click();
        // The toast and its screen-reader copy (aria-live) both carry the text.
        await expect(page.getByText('All items deleted permanently from trash').first()).toBeVisible();
        await expect(page.getByTestId('drive-explorer-row')).toHaveCount(0);
        await page.reload();
        await expect(row(page, many[0])).toBeHidden();
        await expect(row(page, many[1])).toBeHidden();
        await page.waitForTimeout(2_000);
        await expect(page.getByTestId('drive-explorer-row')).toHaveCount(0);
    });
});

/** Opens the share dialog of the selected item and turns the public link on; returns the URL. */
const createPublicLink = async (page: Page, name: string) => {
    await selectItem(page, name);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    const url = new URL(await link.inputValue());
    return `${url.pathname}${url.hash}`;
};

const closeDialogs = async (page: Page) => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

/** Opens the share dialog's "Public link settings" for the selected item. */
const openLinkSettings = async (page: Page, name: string) => {
    await selectItem(page, name);
    await page.getByTestId('toolbar-share-link').click();
    await expect(page.getByTestId('share-modal-shareWithAnyoneSection')).toBeVisible();
    await page.getByTestId('public-link-settings-button').click();
    await expect(page.getByText('Public link settings')).toBeVisible();
};

const guestPage = async (browser: Browser) => {
    const context = await browser.newContext();
    const guest = await context.newPage();
    recorder.watch(guest);
    watchConsole(guest);
    return { context, guest };
};

const downloadFromPublicPage = async (guest: Page) =>
    readDownload(guest, async () => {
        await guest.getByTestId('dropdown-download-button').or(guest.getByRole('button', { name: /^Download/ })).first().click();
        const item = guest.getByTestId('download-button');
        await item
            .waitFor({ timeout: 3_000 })
            .then(() => item.click())
            .catch(() => {});
    });

test.describe.serial('public links', () => {
    const root = `e2e-links-${run}`;
    const shared = `shared-${run}`;
    const inner = `inner-${run}`;
    const note = `note-${run}.txt`;
    const innerNote = `inner-note-${run}.txt`;
    const picture = `picture-${run}.png`;
    const noteContent = `public note ${run}\n`;
    const linkPassword = `pw-${run}`;
    let context: BrowserContext;
    let page: Page;
    let rootUrl = '';
    let sharedUrl = '';
    let folderLink = '';

    test.beforeAll(async ({ browser }) => {
        test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
        ({ context, page } = await newSignedInPage(browser));
    });

    test.afterAll(async () => {
        test.setTimeout(180_000);
        if (page && process.env.E2E_KEEP !== '1') {
            await closeDialogs(page);
            await deleteForever(page, [root]).catch((e) => console.warn(`links cleanup: ${e}`));
        }
        await context?.close();
    });

    test('link: set up a folder with a subfolder', async () => {
        await createFolder(page, root);
        await openFolder(page, root);
        rootUrl = page.url();
        await createFolder(page, shared);
        await openFolder(page, shared);
        sharedUrl = page.url();
        await upload(page, [text(note, noteContent), { name: picture, mimeType: 'image/png', buffer: tinyPng() }]);
        await createFolder(page, inner);
        await openFolder(page, inner);
        await upload(page, [text(innerNote, 'inner\n')]);
        await page.goto(rootUrl);
        await expect(row(page, shared)).toBeVisible();
    });

    test('link: folder link opened logged out, browse and download', async ({ browser }) => {
        folderLink = await createPublicLink(page, shared);
        await closeDialogs(page);

        const { context: guestContext, guest } = await guestPage(browser);
        try {
            await guest.goto(folderLink);
            await expect(row(guest, note)).toBeVisible({ timeout: 60_000 });
            await expect(row(guest, inner)).toBeVisible();

            // One file.
            await selectOnly(row(guest, note));
            const file = await downloadFromPublicPage(guest);
            expect(file.name).toBe(note);
            expect(readFileSync(file.path, 'utf8')).toBe(noteContent);

            // Into the subfolder and back.
            await row(guest, inner).dblclick();
            await expect(row(guest, innerNote)).toBeVisible({ timeout: 30_000 });
            // Back up through the breadcrumb (the public page keeps no history entries).
            await guest.getByText(shared, { exact: true }).first().click();
            await expect(row(guest, note)).toBeVisible({ timeout: 30_000 });

            // The whole folder, as a zip.
            await guest.reload();
            await expect(row(guest, note)).toBeVisible({ timeout: 60_000 });
            const zip = await downloadFromPublicPage(guest);
            expect(zip.name).toMatch(/\.zip$/);
            const bytes = readFileSync(zip.path);
            expect(bytes.subarray(0, 2).toString()).toBe('PK');
            for (const name of [note, innerNote, picture]) {
                expect(bytes.includes(Buffer.from(name))).toBe(true);
            }
        } finally {
            await guestContext.close();
        }
    });

    test('link: password protected', async ({ browser }) => {
        await page.goto(rootUrl);
        await openLinkSettings(page, shared);
        await page.locator('#togglePassword').locator('xpath=..').click();
        await page.getByTestId('password-input').fill(linkPassword);
        await page.getByRole('button', { name: 'Save changes' }).click();
        await expect(page.getByText('Public link settings')).toBeHidden({ timeout: 30_000 });
        // The link with a custom password has no key in its fragment for the password part.
        const url = new URL(await page.getByTestId('share-anyone-url').inputValue());
        const passwordLink = `${url.pathname}${url.hash}`;
        await closeDialogs(page);

        const { context: guestContext, guest } = await guestPage(browser);
        try {
            await guest.goto(passwordLink);
            await expect(guest.getByText('This link is password protected')).toBeVisible({ timeout: 60_000 });
            await guest.locator('input[type="password"]').fill('wrong password');
            await guest.getByRole('button', { name: 'Continue' }).click();
            await expect(guest.getByText(/incorrect|wrong|invalid/i).first()).toBeVisible({ timeout: 30_000 });
            await expect(row(guest, note)).toBeHidden();

            await guest.locator('input[type="password"]').fill(linkPassword);
            await guest.getByRole('button', { name: 'Continue' }).click();
            await expect(row(guest, note)).toBeVisible({ timeout: 60_000 });
        } finally {
            await guestContext.close();
        }

        // Turn the password off again; the plain link works with no question.
        await openLinkSettings(page, shared);
        await page.locator('#togglePassword').locator('xpath=..').click();
        await page.getByRole('button', { name: 'Save changes' }).click();
        await expect(page.getByText('Public link settings')).toBeHidden({ timeout: 30_000 });
        const plain = new URL(await page.getByTestId('share-anyone-url').inputValue());
        folderLink = `${plain.pathname}${plain.hash}`;
        await closeDialogs(page);
        const second = await guestPage(browser);
        try {
            await second.guest.goto(folderLink);
            await expect(row(second.guest, note)).toBeVisible({ timeout: 60_000 });
        } finally {
            await second.context.close();
        }
    });

    test('link: expiry date', async ({ browser }) => {
        await page.goto(rootUrl);
        await openLinkSettings(page, shared);
        await page.locator('#toggleExpiration').locator('xpath=..').click();
        const dateInput = page.getByTestId('expiration-data-input');
        await expect(dateInput).toBeVisible();
        // A week from now, typed in the input's own format.
        const date = new Date(Date.now() + 7 * 24 * 3600 * 1000);
        await dateInput.click();
        // The input parses date-fns' 'PP' format: "Dec 17, 2026".
        await dateInput.fill(date.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' }));
        await dateInput.press('Enter');
        await page.getByRole('button', { name: 'Save changes' }).click();
        await expect(page.getByText('Public link settings')).toBeHidden({ timeout: 30_000 });
        await closeDialogs(page);

        // Reopening the settings shows the expiry kept by the server.
        await page.reload();
        await openLinkSettings(page, shared);
        await expect(page.locator('#toggleExpiration')).toBeChecked();
        await expect(page.getByTestId('expiration-data-input')).not.toHaveValue('');
        await page.getByRole('button', { name: 'Back', exact: true }).last().click();
        await closeDialogs(page);

        // Still open before the date.
        const { context: guestContext, guest } = await guestPage(browser);
        try {
            await guest.goto(folderLink);
            await expect(row(guest, note)).toBeVisible({ timeout: 60_000 });
        } finally {
            await guestContext.close();
        }
    });

    test('link: file link with a preview', async ({ browser }) => {
        await page.goto(sharedUrl);
        const fileLink = await createPublicLink(page, picture);
        await closeDialogs(page);
        const { context: guestContext, guest } = await guestPage(browser);
        try {
            await guest.goto(fileLink);
            await expect(guest.getByText(picture).first()).toBeVisible({ timeout: 60_000 });
            // The file page shows the image itself.
            await expect(guest.locator('img[src^="blob:"]').first()).toBeVisible({ timeout: 60_000 });
            const file = await downloadFromPublicPage(guest);
            expect(file.name).toBe(picture);
            expect(readFileSync(file.path).equals(tinyPng())).toBe(true);
        } finally {
            await guestContext.close();
        }
    });

    test('link: editors can upload through the public page', async ({ browser }) => {
        await page.goto(rootUrl);
        await selectItem(page, shared);
        await page.getByTestId('toolbar-share-link').click();
        const section = page.getByTestId('share-modal-shareWithAnyoneSection');
        await section.getByRole('button', { name: /can view/i }).click();
        await page.getByRole('button', { name: /^Editor/ }).click();
        await expect(section.getByRole('button', { name: /can edit/i })).toBeVisible({ timeout: 30_000 });
        await closeDialogs(page);

        const uploaded = `from-guest-${run}.txt`;
        const { context: guestContext, guest } = await guestPage(browser);
        try {
            await guest.goto(folderLink);
            await expect(row(guest, note)).toBeVisible({ timeout: 60_000 });
            // Editors get a "Create" menu with an upload item.
            await guest.getByTestId('toolbar-upload-create').click();
            const [chooser] = await Promise.all([
                guest.waitForEvent('filechooser'),
                guest.getByText(/^Upload file/).first().click(),
            ]);
            await chooser.setFiles(text(uploaded, 'hello from the public page\n'));
            await expect(row(guest, uploaded)).toBeVisible({ timeout: 60_000 });
        } finally {
            await guestContext.close();
        }

        await page.goto(sharedUrl);
        await expect(row(page, uploaded)).toBeVisible({ timeout: 30_000 });
        await selectItem(page, uploaded);
        const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
        expect(readFileSync(download.path, 'utf8')).toBe('hello from the public page\n');
    });

    test('link: deleting the link stops it working', async ({ browser }) => {
        await page.goto(rootUrl);
        await selectItem(page, shared);
        await page.getByTestId('toolbar-share-link').click();
        const section = page.getByTestId('share-modal-shareWithAnyoneSection');
        await expect(section.getByRole('checkbox').first()).toBeChecked();
        await section.locator('label:has(input[type="checkbox"])').first().click();
        // Turning it off asks for confirmation on some versions.
        const confirm = page.getByRole('dialog').getByRole('button', { name: /^(Delete link|Delete|Remove|Stop sharing|Confirm)$/ });
        if (await confirm.first().isVisible({ timeout: 3_000 }).catch(() => false)) {
            await confirm.first().click();
        }
        await expect(section.getByRole('checkbox').first()).not.toBeChecked({ timeout: 30_000 });
        await closeDialogs(page);

        const { context: guestContext, guest } = await guestPage(browser);
        try {
            await guest.goto(folderLink);
            await expect(guest.getByText(/couldn't find that one|does not exist|has been removed|no longer available/i).first()).toBeVisible({
                timeout: 60_000,
            });
            await expect(row(guest, note)).toBeHidden();
        } finally {
            await guestContext.close();
        }
    });
});

/** A 64x48 red PNG. */
function tinyPng() {
    return Buffer.from(
        'iVBORw0KGgoAAAANSUhEUgAAAEAAAAAwCAIAAAAuKetIAAAAUklEQVR4nO3PMQ0AIADAMEAI/qUgCxEcDcmqYJtn7/GzpQNeNaA1oDWgNaA1oDWgNaA1oDWgNaA1oDWgNaA1oDWgNaA1oDWgNaA1oDWgNaA1oF2vFwFk2XER3gAAAABJRU5ErkJggg==',
        'base64'
    );
}
