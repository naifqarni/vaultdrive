/**
 * Photos and albums, driven through Proton's Drive web client: upload JPEGs with EXIF capture
 * dates, see them in the timeline grouped by month with thumbnails, preview one, mark one as a
 * favourite, then create an album, add photos, rename it, share it with another user, remove a photo from
 * it and delete it. At the end the run's photos are trashed and deleted for good.
 *
 * The photos are the fixtures in tests/fixtures (generated with Pillow, EXIF DateTimeOriginal
 * 2023-05-14, 2023-05-20 and 2021-08-03). Each run appends its id after the JPEG end marker, so
 * the content hashes differ between runs and the client's duplicate check never skips them.
 */
import { type BrowserContext, type Locator, type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { ApiRecorder, handleOnboarding, row } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const run = Date.now().toString(36);

const fixture = (file: string, name: string) => ({
    name,
    mimeType: 'image/jpeg',
    buffer: Buffer.concat([readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'fixtures', file)), Buffer.from(`\n${run}\n`)]),
});
const photos = [
    fixture('photo-may-a.jpg', `may-a-${run}.jpg`),
    fixture('photo-may-b.jpg', `may-b-${run}.jpg`),
    fixture('photo-aug.jpg', `aug-${run}.jpg`),
];
const album = `album-${run}`;
const renamedAlbum = `trip-${run}`;

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
const recorder = new ApiRecorder();
const consoleErrors: string[] = [];

test.beforeAll(async ({ browser }) => {
    context = await browser.newContext();
    page = await context.newPage();
    recorder.watch(page);
    page.on('console', (message) => {
        if (message.type() === 'error') {
            consoleErrors.push(`${page.url()}: ${message.text()}`);
        }
    });
    page.on('pageerror', (error) => consoleErrors.push(`${page.url()}: ${error.message}`));
    await handleOnboarding(page);
});

test.afterAll(async () => {
    test.setTimeout(180_000);
    if (page && process.env.E2E_KEEP !== '1') {
        await cleanUp().catch((e) => console.warn(`photos cleanup: ${e}`));
    }
    if (consoleErrors.length) {
        console.log(`browser console errors:\n${consoleErrors.slice(0, 60).join('\n')}`);
    }
    await context?.close();
});

test.beforeEach(() => {
    recorder.reset();
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
});

/** The card of a photo, found by its thumbnail's alt text ("Photo - JPEG image - name"). */
const card = (name: string): Locator =>
    page.getByTestId('photos-card').filter({ has: page.locator(`[alt$=" - ${name}"], [data-testid$=" - ${name}"]`) });

const albumCard = (name: string): Locator => page.getByTestId('albums-card').filter({ hasText: name });

const closeDialogs = async () => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

const openTimeline = async () => {
    await page.goto('/photos');
    await expect(page.getByTestId('toolbar-photos-upload').first()).toBeVisible({ timeout: 60_000 });
};

const openAlbums = async () => {
    await page.goto('/photos/albums');
    await expect(page.getByTestId('toolbar-new-album')).toBeVisible({ timeout: 60_000 });
};

const selectPhotos = async (names: string[]) => {
    for (const name of names) {
        const item = card(name);
        await item.hover();
        await item.getByTestId('photos-card-checkbox').check();
    }
    await expect(page.getByTestId('photos-selected-count')).toContainText(String(names.length));
};

const albumMenu = async (name: string, action: string) => {
    const item = albumCard(name);
    await expect(item).toBeVisible({ timeout: 30_000 });
    await item.hover();
    await item.getByRole('button', { name: 'More' }).click();
    await page.getByRole('button', { name: action }).click();
};

/** Trashes the run's photos from the timeline, then deletes them from the trash for good. */
const cleanUp = async () => {
    await closeDialogs();
    await openTimeline();
    const present: string[] = [];
    for (const photo of photos) {
        if (await card(photo.name).isVisible({ timeout: 10_000 }).catch(() => false)) {
            present.push(photo.name);
        }
    }
    if (present.length) {
        await selectPhotos(present);
        await page.getByTestId('toolbar-trash').click();
        const confirm = page.getByRole('dialog').getByRole('button', { name: /^(Move to trash|Delete|Confirm)$/ });
        if (await confirm.isVisible({ timeout: 3_000 }).catch(() => false)) {
            await confirm.click();
        }
        await expect(card(present[0])).toBeHidden();
    }
    await page.goto('/trash');
    for (const photo of photos) {
        const item = row(page, photo.name);
        if (!(await item.isVisible({ timeout: 10_000 }).catch(() => false))) {
            continue;
        }
        await item.click();
        await page.getByTestId('toolbar-delete').click();
        await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently', exact: true }).click();
        await expect(item).toBeHidden();
    }
};

test('photos: open the section', async () => {
    test.skip(!username || !password, 'Set E2E_USERNAME and E2E_PASSWORD.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Photos' }).click();
    await expect(page).toHaveURL(/\/photos/);
    await expect(page.getByTestId('toolbar-photos-upload').first()).toBeVisible({ timeout: 60_000 });
});

test('photos: upload', async () => {
    const [chooser] = await Promise.all([
        page.waitForEvent('filechooser'),
        page.getByTestId('toolbar-photos-upload').first().click(),
    ]);
    await chooser.setFiles(photos);
    for (const photo of photos) {
        await expect(card(photo.name)).toBeVisible({ timeout: 90_000 });
    }
});

test('photos: timeline grouped by capture date, with thumbnails', async () => {
    // A reload proves the order and the dates come from the server.
    await openTimeline();
    for (const photo of photos) {
        await expect(card(photo.name).getByTestId('photos-card-thumbnail')).toBeVisible({ timeout: 60_000 });
    }
    const may = page.locator('[data-testid="month-text"][data-year="2023"]');
    const august = page.locator('[data-testid="month-text"][data-year="2021"]');
    await expect(may).toBeVisible();
    await expect(may).toContainText(/May/i);
    await expect(august).toBeVisible();
    await expect(august).toContainText(/August/i);

    // Newest first: both May 2023 photos before the August 2021 one.
    const boxes = await Promise.all(photos.map((p) => card(p.name).boundingBox()));
    const augustHeader = await august.boundingBox();
    expect(boxes[0]!.y).toBeLessThan(augustHeader!.y);
    expect(boxes[1]!.y).toBeLessThan(augustHeader!.y);
    expect(boxes[2]!.y).toBeGreaterThan(augustHeader!.y);
});

test('photos: preview', async () => {
    await card(photos[0].name).click();
    const preview = page.locator('.file-preview');
    await expect(preview).toBeVisible({ timeout: 30_000 });
    await expect(preview.getByText(photos[0].name)).toBeVisible();
    await expect(preview.locator('img[src^="blob:"]').first()).toBeVisible({ timeout: 60_000 });
    await page.keyboard.press('Escape');
    await expect(preview).toBeHidden();
});

test('photos: favorite', async () => {
    const item = card(photos[1].name);
    // The heart is in the card's top corner, which the sticky tag bar can cover when the grid is
    // scrolled a little: bring the card to the middle first.
    await item.evaluate((el) => el.scrollIntoView({ block: 'center' }));
    await item.hover();
    const heart = item.getByRole('button', { name: 'Mark as favorite' });
    await heart.click();
    await expect(item.locator('button[aria-pressed="true"]')).toBeAttached({ timeout: 30_000 });

    // Kept by the server: still a favourite after a reload, and listed under the Favorites tag.
    await openTimeline();
    await card(photos[1].name).hover();
    await expect(card(photos[1].name).locator('button[aria-pressed="true"]')).toBeAttached({ timeout: 30_000 });
    const favorites = page.getByRole('button', { name: /Favorites/ }).first();
    if (await favorites.isVisible().catch(() => false)) {
        await favorites.click();
        await expect(card(photos[1].name)).toBeVisible({ timeout: 30_000 });
        await expect(card(photos[0].name)).toBeHidden();
        await favorites.click();
    }
});

test('photos: create an album and add photos', async () => {
    await openAlbums();
    await page.getByTestId('toolbar-new-album').click();
    const dialog = page.getByRole('dialog', { name: 'Create new album' });
    await dialog.getByLabel('Album name').fill(album);
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(dialog).toBeHidden({ timeout: 30_000 });

    await openTimeline();
    await selectPhotos([photos[0].name, photos[2].name]);
    await page.getByTestId('toolbar-add-to-album').click();
    await page.getByRole('dialog').getByRole('button', { name: new RegExp(`^Add to "${album}"`) }).click();
    await expect(page.getByRole('dialog')).toBeHidden({ timeout: 60_000 });

    await openAlbums();
    await expect(albumCard(album)).toBeVisible({ timeout: 30_000 });
    await expect(albumCard(album)).toContainText(/2 (photos|items)/);
    await albumCard(album).click();
    await expect(card(photos[0].name)).toBeVisible({ timeout: 60_000 });
    await expect(card(photos[2].name)).toBeVisible();
    await expect(card(photos[1].name)).toBeHidden();
});

test('photos: remove a photo from the album', async () => {
    await selectPhotos([photos[2].name]);
    await page.getByTestId('toolbar-remove-album-photos').click();
    // The photo is also in the timeline, so no "save before removing" question is expected;
    // answer it anyway if the client asks.
    const keep = page.getByRole('dialog').getByRole('button', { name: /^(Save and remove|Remove)$/ });
    if (await keep.isVisible({ timeout: 3_000 }).catch(() => false)) {
        await keep.click();
    }
    await expect(card(photos[2].name)).toBeHidden({ timeout: 30_000 });
    await page.reload();
    await expect(card(photos[0].name)).toBeVisible({ timeout: 60_000 });
    await expect(card(photos[2].name)).toBeHidden();

    // Still in the timeline.
    await openTimeline();
    await expect(card(photos[2].name)).toBeVisible({ timeout: 60_000 });
});

test('photos: rename the album', async () => {
    await openAlbums();
    await albumMenu(album, 'Rename album');
    const dialog = page.getByRole('dialog', { name: 'Rename album' });
    await dialog.getByLabel('Album name').fill(renamedAlbum);
    await dialog.getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(dialog).toBeHidden({ timeout: 30_000 });
    await page.reload();
    await expect(albumCard(renamedAlbum)).toBeVisible({ timeout: 60_000 });
    await expect(albumCard(album)).toBeHidden();
});

test('photos: share the album with another user', async ({ browser }) => {
    // This client offers no public link for albums (useSharingModalState: public sharing is off
    // for albums), so the album is shared with a person: E2E_SECOND_USER (default bob), who must
    // exist on the server with E2E_SECOND_PASSWORD (default the first user's password).
    const other = process.env.E2E_SECOND_USER || 'bob';
    const otherPassword = process.env.E2E_SECOND_PASSWORD || password;
    await openAlbums();
    await albumMenu(renamedAlbum, 'Share album');
    const input = page.getByPlaceholder(/Add people/).first();
    await expect(input).toBeVisible({ timeout: 30_000 });
    await input.fill(`${other}@example.test`);
    await input.press('Enter');
    await page.getByRole('dialog').getByRole('button', { name: 'Share', exact: true }).click();
    await expect(page.getByTestId('share-members').getByText(`${other}@example.test`).first()).toBeVisible({ timeout: 60_000 });
    await closeDialogs();
    await page.reload();
    await expect(albumCard(renamedAlbum)).toContainText('Shared', { timeout: 60_000 });

    const guestContext = await browser.newContext();
    const guest = await guestContext.newPage();
    recorder.watch(guest);
    try {
        await handleOnboarding(guest);
        await guest.goto('/login');
        await guest.locator('#username').fill(other);
        await guest.locator('#password').fill(otherPassword);
        await guest.getByRole('button', { name: 'Sign in' }).click();
        await expect(guest.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
        await guest.goto('/photos/albums');
        // The invitation shows as a banner on the albums page: join the album.
        const banner = guest.getByText(`invited you to join ${renamedAlbum}`).locator('xpath=ancestor::div[.//button][1]');
        await banner.getByRole('button', { name: 'Join album' }).click({ timeout: 60_000 });
        await expect(banner).toBeHidden({ timeout: 60_000 });
        const shared = guest.getByTestId('albums-card').filter({ hasText: renamedAlbum });
        await expect(shared).toBeVisible({ timeout: 60_000 });
        await shared.click();
        await expect(
            guest.getByTestId('photos-card').filter({ has: guest.locator(`[alt$=" - ${photos[0].name}"], [data-testid$=" - ${photos[0].name}"]`) })
        ).toBeVisible({ timeout: 60_000 });
    } finally {
        await guestContext.close();
    }
});

test('photos: delete the album', async () => {
    await openAlbums();
    await albumMenu(renamedAlbum, 'Delete album');
    const dialog = page.getByRole('dialog', { name: /^Delete / });
    await dialog.getByRole('button', { name: /^(Delete album|Delete without saving)$/ }).click();
    await expect(albumCard(renamedAlbum)).toBeHidden({ timeout: 30_000 });
    await page.reload();
    await expect(page.getByTestId('toolbar-new-album')).toBeVisible({ timeout: 60_000 });
    await page.waitForTimeout(2_000);
    await expect(albumCard(renamedAlbum)).toBeHidden();

    // The photos stay in the timeline.
    await openTimeline();
    for (const photo of photos) {
        await expect(card(photo.name)).toBeVisible({ timeout: 60_000 });
    }
});
