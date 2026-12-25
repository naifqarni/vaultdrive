/**
 * Sharing with people and teams in one organization, through the real Drive web client, with
 * each person in their own browser context:
 *
 *  - the owner (E2E_USERNAME) shares a folder with a colleague (E2E_SHARE_MEMBER, default bob)
 *    as a viewer; the colleague accepts it under "Shared with me", opens it, previews and
 *    downloads a file, and can neither upload nor rename (the UI offers no such action and the
 *    server refuses the request);
 *  - the owner makes them an editor; they upload a file, make a subfolder and rename a file,
 *    and the owner sees all of it;
 *  - the colleague goes deep into nested folders of the share;
 *  - the owner shares a single file, then removes access, and the colleague loses it;
 *  - the colleague leaves a share by themselves ("Remove me");
 *  - the colleague sees the owner's changes without reloading, moves and trashes inside the
 *    share and copies a file of it to their own drive; the owner lists what they share;
 *  - the owner lets editors manage access, and the editor invites a third colleague
 *    (E2E_SHARE_OTHER, default carol); then turns it off again;
 *  - the owner trashes and restores the shared folder; the colleague declines an invitation;
 *  - the owner shares with a team (a contact group shared with its members);
 *  - the owner invites an address that has no account on the server yet; with
 *    E2E_VAULTDRIVE_BIN and E2E_DATA the newcomer then gets an account and finds the share.
 *
 * The three accounts share E2E_PASSWORD and must be members of one organization:
 * scripts/sharing-users.sh makes them on a server started by scripts/start-server.sh.
 * Skipped unless E2E_SHARE_MEMBER is set. Every 5xx the client gets fails the test it happened
 * in; 4xx answers and console errors are printed. Screenshots go to test-results/sharing/.
 */
import { type Browser, type BrowserContext, type Locator, type Page, type TestInfo, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

import { deleteForever, handleOnboarding, openFolder, readDownload, row, selectItem, selectOnly } from './helpers';

const owner = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const memberName = process.env.E2E_SHARE_MEMBER || '';
const otherName = process.env.E2E_SHARE_OTHER || 'carol';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
// With the server's binary and data directory, the newcomer invited by address gets an account.
const serverBin = process.env.E2E_VAULTDRIVE_BIN || '';
const serverData = process.env.E2E_DATA || '';
const run = Date.now().toString(36);
const shots = 'test-results/sharing';

test.skip(!owner || !password || !memberName, 'set E2E_USERNAME, E2E_PASSWORD and E2E_SHARE_MEMBER');
test.describe.configure({ mode: 'serial' });

const folder = `team-${run}`;
const file = `notes-${run}.txt`;
const fileBody = `hello from ${owner} ${run}\n`;
const single = `single-${run}.txt`;
const nested = ['deep-1', 'deep-2', 'deep-3'];
const deepFile = `deep-${run}.txt`;
const leaveFolder = `leave-${run}`;
const teamFolder = `teamshare-${run}`;
const team = `Team ${run}`;
const declined = `declined-${run}`;
const newcomer = `newcomer-${run}`;
const newcomerEmail = `${newcomer}@example.com`;

interface Person {
    name: string;
    email: string;
    context: BrowserContext;
    page: Page;
    failures: string[]; // API answers of 400 and up, for the report
    errors: string[]; // uncaught page errors
    console: string[]; // console errors
    uid: string; // the session's UID, for calls made outside the client
}

let alice: Person;
let bob: Person;
let carol: Person;

const signIn = async (browser: Browser, name: string): Promise<Person> => {
    const context = await browser.newContext();
    const page = await context.newPage();
    const person: Person = { name, email: `${name}@${emailDomain}`, context, page, failures: [], errors: [], console: [], uid: '' };
    page.on('request', (request) => {
        const uid = request.headers()['x-pm-uid'];
        if (uid) {
            person.uid = uid;
        }
    });
    page.on('response', (response) => {
        const url = new URL(response.url());
        if (response.status() >= 400 && /^\/api\//.test(url.pathname)) {
            person.failures.push(`${response.request().method()} ${url.pathname} ${response.status()}`);
        }
    });
    page.on('pageerror', (e) => person.errors.push(e.message));
    page.on('console', (m) => {
        if (m.type() === 'error' && !/Failed to load resource|proton\.me|telemetry|metrics|FlagProvider/.test(m.text())) {
            person.console.push(m.text().slice(0, 500));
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

/** Calls the API with a person's session, as a client that skips the UI would. */
const api = async (p: Person, method: string, path: string, data?: unknown) => {
    const response = await p.context.request.fetch(`/api/${path}`, {
        method,
        data,
        headers: { 'x-pm-uid': p.uid, 'x-pm-appversion': 'web-drive@5.0.0' },
    });
    const body = await response.json().catch(() => ({}));
    return { status: response.status(), body };
};

/** The shared-with-me items of a person: volume, share and link IDs. */
const sharedLinks = async (p: Person) => {
    const { body } = await api(p, 'GET', 'drive/v2/sharedwithme');
    return body.Links as { VolumeID: string; ShareID: string; LinkID: string }[];
};

// A new account has no volume yet: the client asks for it, gets 422 (2501) and makes one.
const expected = /^GET \/api\/drive\/v2\/shares\/(my-files|photos) 422$/;

/** Fails on 5xx answers seen since the last check; lists the 4xx ones in the report. */
const checkAnswers = async (testInfo: TestInfo, ...people: Person[]) => {
    const lines: string[] = [];
    for (const p of people) {
        for (const f of p.failures.splice(0)) {
            if (!expected.test(f)) {
                lines.push(`${p.name}: ${f}`);
            }
        }
        for (const e of p.console.splice(0)) {
            console.log(`[${testInfo.title}] ${p.name} console error: ${e}`);
        }
    }
    if (lines.length) {
        await testInfo.attach('api-failures', { body: lines.join('\n'), contentType: 'text/plain' });
        console.log(`[${testInfo.title}] answers >= 400:\n  ${lines.join('\n  ')}`);
    }
    expect(lines.filter((l) => / 5\d\d$/.test(l))).toEqual([]);
};

const shot = (p: Person, name: string) => p.page.screenshot({ path: `${shots}/${p.name}-${name}.png` }).catch(() => {});

const newFolder = async (page: Page, name: string) => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(name);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, name)).toBeVisible();
};

const upload = async (page: Page, name: string, body: string) => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name, mimeType: 'text/plain', buffer: Buffer.from(body) });
    await expect(row(page, name)).toBeVisible({ timeout: 60_000 });
};

/** A row whose name is exactly name (the trash also shows each item's location). */
const exactRow = (page: Page, name: string) =>
    page.getByTestId('drive-explorer-row').filter({ has: page.getByText(name, { exact: true }) });

const goHome = async (page: Page) => {
    // Wait for the toolbar, not the "load" event: in Firefox a load once never came (a
    // request the page keeps open), and the toolbar is what the test needs.
    await page.goto('/', { waitUntil: 'commit' });
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
};

/** Opens the share dialog of an item in the current listing. */
const openShareDialog = async (page: Page, name: string) => {
    await selectItem(page, name);
    await page.getByTestId('toolbar-share-link').click();
    const dialog = page.getByRole('dialog');
    await expect(dialog.getByText('Who has access').or(dialog.getByPlaceholder(/Add people/)).first()).toBeVisible();
    return dialog;
};

/** Invites people (emails or a group name) to an item, with the given role. */
const share = async (page: Page, name: string, who: string[], role: 'Viewer' | 'Editor') => {
    const dialog = await openShareDialog(page, name);
    const input = dialog.getByPlaceholder(/Add people/).first();
    for (const w of who) {
        await input.fill(w);
        if (w.includes('@')) {
            await input.press('Enter');
        } else {
            await page.getByRole('button', { name: new RegExp(`^${w} \\(\\d+\\)$`) }).click();
        }
    }
    // The role menu next to the input (it shows "can view" or "can edit").
    const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
    if (!(await roleButton.textContent())?.includes(role === 'Viewer' ? 'view' : 'edit')) {
        await roleButton.click();
        await page.getByRole('button', { name: new RegExp(`^${role}`) }).click();
    }
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    return dialog;
};

/** Turns "Allow editors to change permissions and share" on or off in a share dialog. */
const setEditorsManageAccess = async (page: Page, dialog: Locator, on: boolean) => {
    await dialog.getByRole('button', { name: 'Settings' }).click();
    const toggle = page.locator('#editorSharingSettingsModalToggle');
    await expect(toggle).toBeAttached();
    await page.waitForTimeout(500); // the settings dialog's fade-in
    await expect(async () => {
        if ((await toggle.isChecked()) !== on) {
            await page.locator('label[for="editorSharingSettingsModalToggle"]').click();
        }
        await expect(toggle).toBeChecked({ checked: on, timeout: 5_000 });
    }).toPass({ timeout: 30_000 });
    const notice = on ? 'Editors can change permissions and share' : "Editors can't change permissions or share";
    await expect(page.getByText(notice).first()).toBeVisible({ timeout: 30_000 });
};

const closeDialogs = async (page: Page) => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

const sharedWithMe = async (page: Page) => {
    await page.goto('/shared-with-me');
    await expect(page.getByText('Shared with me').first()).toBeVisible();
};

/** Accepts a pending invitation to the named item in "Shared with me". */
const accept = async (page: Page, name: string) => {
    await sharedWithMe(page);
    const item = row(page, name);
    await expect(item).toBeVisible({ timeout: 30_000 });
    const button = item.getByTestId('share-accept-button');
    if (await button.isVisible().catch(() => false)) {
        // A click while "Shared with me" is still redrawing its rows can be lost (seen in
        // WebKit). Wait for the accept call the click sends; if none went out, click again.
        const sent = () => page.waitForRequest((r) => /\/invitations\/[^/]+\/accept/.test(r.url()), { timeout: 10_000 });
        let accepted = false;
        for (let i = 0; i < 3 && !accepted; i++) {
            if (!(await button.isVisible().catch(() => false))) {
                break;
            }
            const request = sent();
            await button.click();
            accepted = await request.then(() => true, () => false);
        }
        if (!accepted) {
            console.log(`::warning::sharing accept(${name}): no accept call went out after 3 clicks`);
        }
        await expect(button).toBeHidden({ timeout: 30_000 });
    }
};

test.beforeAll(async ({ browser }) => {
    alice = await signIn(browser, owner);
    bob = await signIn(browser, memberName);
    carol = await signIn(browser, otherName);
});

test.afterEach(async ({}, testInfo) => {
    // A failed test: list what the API refused, and the console errors, to see why.
    if (testInfo.status !== testInfo.expectedStatus) {
        await checkAnswers(testInfo, ...[alice, bob, carol].filter(Boolean)).catch(() => {});
    }
});

test.afterAll(async () => {
    // Delete what the run made (E2E_KEEP=1 keeps it).
    if (process.env.E2E_KEEP !== '1') {
        await deleteForever(alice.page, [folder, single, leaveFolder, teamFolder, declined]).catch((e) =>
            console.warn(`sharing: could not delete the owner's folders: ${String(e)}`)
        );
        await deleteForever(bob.page, [`renamed-${file}`]).catch(() => {});
    }
    for (const p of [alice, bob, carol]) {
        if (p?.errors.length) {
            console.log(`${p.name} page errors:\n  ${p.errors.join('\n  ')}`);
        }
        await p?.context.close();
    }
});

test('owner shares a folder with a colleague as viewer', async () => {
    const page = alice.page;
    await newFolder(page, folder);
    await openFolder(page, folder);
    await upload(page, file, fileBody);
    await newFolder(page, nested[0]);
    await openFolder(page, nested[0]);
    await newFolder(page, nested[1]);
    await openFolder(page, nested[1]);
    await newFolder(page, nested[2]);
    await openFolder(page, nested[2]);
    await upload(page, deepFile, `deep ${run}\n`);
    await goHome(page);

    const dialog = await share(page, folder, [bob.email], 'Viewer');
    await expect(dialog.getByTestId('share-members').filter({ hasText: bob.email })).toBeVisible({ timeout: 60_000 });
    await expect(dialog.getByTestId('share-members').filter({ hasText: bob.email })).toContainText(/can view/i);
    await shot(alice, '01-shared-viewer');
    await closeDialogs(page);
    await checkAnswers(test.info(), alice);
});

test('viewer finds it in Shared with me, previews and downloads', async () => {
    const page = bob.page;
    await accept(page, folder);
    await shot(bob, '02-shared-with-me');
    await openFolder(page, folder);
    await expect(row(page, file)).toBeVisible();

    // Preview.
    await row(page, file).dblclick();
    await expect(page.getByText(fileBody.trim()).first()).toBeVisible({ timeout: 30_000 });
    await shot(bob, '03-preview');
    // The preview's own close button: Escape could land before the preview took focus and
    // leave it open over the list.
    const preview = page.getByTestId('file-preview');
    await preview.getByTestId('preview:button:close').click();
    await expect(preview).toBeHidden();
    await closeDialogs(page);

    // Download.
    await selectItem(page, file);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(download.name).toBe(file);
    expect(readFileSync(download.path, 'utf8')).toBe(fileBody);
    await checkAnswers(test.info(), bob);
});

test('viewer cannot upload, make folders or rename', async () => {
    const page = bob.page;
    await expect(row(page, file)).toBeVisible();
    await expect(page.getByTestId('toolbar-upload-file')).toHaveCount(0);
    await expect(page.getByTestId('toolbar-new-folder')).toHaveCount(0);
    await selectItem(page, file);
    await expect(page.getByTestId('toolbar-rename')).toHaveCount(0);
    await shot(bob, '04-viewer-toolbar');

    // The server refuses too: a client that skips the UI can neither rename the shared folder
    // nor make a folder or a file in it.
    // The listing is oldest first: this run's folder is the last item.
    const links = await sharedLinks(bob);
    expect(links.length).toBeGreaterThan(0);
    for (const l of links.slice(-1)) {
        const base = `drive/v2/volumes/${l.VolumeID}`;
        const rename = await api(bob, 'PUT', `${base}/links/${l.LinkID}/rename`, { Name: 'x', Hash: 'h', OriginalHash: 'h', NameSignatureEmail: bob.email });
        expect(rename.status, JSON.stringify(rename.body)).toBeGreaterThanOrEqual(400);
        expect(rename.status).toBeLessThan(500);
        const mkdir = await api(bob, 'POST', `${base}/folders`, {
            ParentLinkID: l.LinkID, Name: 'x', Hash: 'h', NodeKey: 'k', NodePassphrase: 'p', NodePassphraseSignature: 's',
            NodeHashKey: 'hk', SignatureEmail: bob.email,
        });
        expect(mkdir.status, JSON.stringify(mkdir.body)).toBeGreaterThanOrEqual(400);
        expect(mkdir.status).toBeLessThan(500);
        const mkfile = await api(bob, 'POST', `${base}/files`, {
            ParentLinkID: l.LinkID, Name: 'x', Hash: 'h', NodeKey: 'k', NodePassphrase: 'p', NodePassphraseSignature: 's',
            ContentKeyPacket: 'c', MIMEType: 'text/plain', SignatureEmail: bob.email,
        });
        expect(mkfile.status, JSON.stringify(mkfile.body)).toBeGreaterThanOrEqual(400);
        expect(mkfile.status).toBeLessThan(500);
    }
    bob.failures.splice(0); // the refusals above are expected
    await checkAnswers(test.info(), bob);
});

test('owner makes the colleague an editor', async () => {
    const page = alice.page;
    await goHome(page);
    const dialog = await openShareDialog(page, folder);
    const member = dialog.getByTestId('share-members').filter({ hasText: bob.email });
    await member.getByRole('button', { name: /can view/i }).click();
    await page.getByRole('button', { name: /^Editor/ }).click();
    await expect(member).toContainText(/can edit/i, { timeout: 30_000 });
    await shot(alice, '05-editor');
    await closeDialogs(page);
    await checkAnswers(test.info(), alice);
});

test('editor uploads, makes a folder and renames', async () => {
    const page = bob.page;
    await sharedWithMe(page);
    await openFolder(page, folder);
    await expect(page.getByTestId('toolbar-upload-file')).toBeVisible({ timeout: 30_000 });
    await upload(page, `from-bob-${run}.txt`, `bob was here ${run}\n`);
    await newFolder(page, `bob-folder-${run}`);
    await selectItem(page, file);
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(`renamed-${file}`);
    await page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(row(page, `renamed-${file}`)).toBeVisible();
    await shot(bob, '06-editor-changes');
    await checkAnswers(test.info(), bob);
});

test('owner sees the editor changes', async () => {
    const page = alice.page;
    await goHome(page);
    await openFolder(page, folder);
    await expect(row(page, `from-bob-${run}.txt`)).toBeVisible();
    await expect(row(page, `bob-folder-${run}`)).toBeVisible();
    await expect(row(page, `renamed-${file}`)).toBeVisible();
    await selectItem(page, `from-bob-${run}.txt`);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(`bob was here ${run}\n`);
    await shot(alice, '07-sees-changes');

    // Activity, newest first, names what the colleague did.
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Activity' }).first().click();
    const entries = page.getByTestId('activity-entry');
    await expect(entries.first()).toBeVisible({ timeout: 30_000 });
    await expect(entries.filter({ hasText: `from-bob-${run}.txt` }).first()).toBeVisible({ timeout: 30_000 });
    await expect(entries.filter({ hasText: `renamed-${file}` }).first()).toBeVisible();
    await page.getByRole('tab', { name: 'By others' }).click();
    await expect(entries.first()).toBeVisible({ timeout: 30_000 });
    await expect(entries.filter({ hasText: `bob-folder-${run}` }).first()).toBeVisible();
    await shot(alice, '07b-activity');
    await checkAnswers(test.info(), alice);
});

test('colleague goes deep into nested folders', async () => {
    const page = bob.page;
    await sharedWithMe(page);
    await openFolder(page, folder);
    for (const n of nested) {
        await openFolder(page, n);
    }
    await expect(row(page, deepFile)).toBeVisible();
    await selectItem(page, deepFile);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(`deep ${run}\n`);
    // A reload of the deep URL comes back to the same place.
    await page.reload();
    await expect(row(page, deepFile)).toBeVisible({ timeout: 60_000 });
    await shot(bob, '08-deep');
    await checkAnswers(test.info(), bob);
});

test('colleague sees the owner\'s changes without reloading', async () => {
    // The client polls the events of a volume it does not own every 60 s.
    test.setTimeout(300_000);
    await sharedWithMe(bob.page);
    await openFolder(bob.page, folder);
    await expect(row(bob.page, `renamed-${file}`)).toBeVisible();

    const page = alice.page;
    await goHome(page);
    await openFolder(page, folder);
    await upload(page, `live-${run}.txt`, `live ${run}\n`);
    await expect(row(bob.page, `live-${run}.txt`)).toBeVisible({ timeout: 100_000 });
    await selectItem(page, `live-${run}.txt`);
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(`live-renamed-${run}.txt`);
    await page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(row(bob.page, `live-renamed-${run}.txt`)).toBeVisible({ timeout: 100_000 });
    await shot(bob, '08b-live');
    await checkAnswers(test.info(), alice, bob);
});

test('editor moves and trashes inside the share, and copies to their own drive', async () => {
    const page = bob.page;
    await sharedWithMe(page);
    await openFolder(page, folder);

    // Move their own upload into the folder they made.
    await selectItem(page, `from-bob-${run}.txt`);
    await page.getByTestId('toolbar-move').click();
    const dialog = page.getByRole('dialog');
    const destination = dialog.getByTestId('directorytree-item-name').filter({ hasText: `bob-folder-${run}` });
    if (!(await destination.isVisible().catch(() => false))) {
        await dialog.getByRole('button', { name: `Toggle subfolders of ${folder}` }).click();
    }
    // The folder is chosen once Move turns on (a click while the tree is still loading its
    // children does not choose it; seen in WebKit).
    const move = dialog.getByRole('button', { name: 'Move', exact: true });
    await expect(async () => {
        await destination.click();
        await expect(move).toBeEnabled({ timeout: 3_000 });
    }).toPass({ timeout: 30_000 });
    await move.click();
    await expect(row(page, `from-bob-${run}.txt`)).toBeHidden();

    // Trash the live file.
    await selectItem(page, `live-renamed-${run}.txt`);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, `live-renamed-${run}.txt`)).toBeHidden();

    // Copy a file of the share into My files.
    await selectItem(page, `renamed-${file}`);
    await page.getByTestId('toolbar-copy').click();
    const copy = page.getByRole('dialog');
    await copy.getByTestId('directorytree-item-name').filter({ hasText: 'My files' }).first().click();
    await copy.getByRole('button', { name: 'Make a copy', exact: true }).click();
    await expect(page.getByText(`"renamed-${file}" copied`).first()).toBeVisible({ timeout: 60_000 });
    await goHome(page);
    await expect(row(page, `renamed-${file}`)).toBeVisible({ timeout: 30_000 });
    await selectItem(page, `renamed-${file}`);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(fileBody);
    await shot(bob, '08c-copied');

    // The owner sees the move, and the trashed file in their own trash.
    await goHome(alice.page);
    await openFolder(alice.page, folder);
    await expect(row(alice.page, `live-renamed-${run}.txt`)).toBeHidden({ timeout: 30_000 });
    await openFolder(alice.page, `bob-folder-${run}`);
    await expect(row(alice.page, `from-bob-${run}.txt`)).toBeVisible();
    await alice.page.goto('/trash');
    await expect(row(alice.page, `live-renamed-${run}.txt`)).toBeVisible({ timeout: 30_000 });
    await checkAnswers(test.info(), alice, bob);
});

test('owner lists what they share, and the colleague sees details', async () => {
    await alice.page.goto('/shared-urls');
    await expect(row(alice.page, folder)).toBeVisible({ timeout: 30_000 });
    await shot(alice, '08d-shared-by-me');

    const page = bob.page;
    await sharedWithMe(page);
    await selectItem(page, folder);
    await page.getByTestId('toolbar-details').click();
    const details = page.getByRole('dialog');
    await expect(details.getByText(alice.email).or(details.getByText(owner)).first()).toBeVisible({ timeout: 30_000 });
    await shot(bob, '08e-details');
    await closeDialogs(page);
    await checkAnswers(test.info(), alice, bob);
});

test('owner lets editors manage access, and the editor shares on', async () => {
    const page = alice.page;
    await goHome(page);
    const dialog = await openShareDialog(page, folder);
    await setEditorsManageAccess(page, dialog, true);
    await shot(alice, '10a-editors-manage');
    await closeDialogs(page);

    // The editor now has the Share action, and invites a third colleague.
    await sharedWithMe(bob.page);
    await expect(async () => {
        await bob.page.reload();
        await selectItem(bob.page, folder);
        await expect(bob.page.getByTestId('toolbar-share-link')).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 90_000 });
    const shared = await share(bob.page, folder, [carol.email], 'Viewer');
    await expect(shared.getByTestId('share-members').filter({ hasText: carol.email })).toBeVisible({ timeout: 60_000 });
    await shot(bob, '10b-editor-shares');
    await closeDialogs(bob.page);

    await accept(carol.page, folder);
    await openFolder(carol.page, folder);
    await expect(row(carol.page, `renamed-${file}`)).toBeVisible();

    // Turned off again, the editor can no longer manage access.
    const again = await openShareDialog(page, folder);
    await expect(again.getByTestId('share-members').filter({ hasText: carol.email })).toBeVisible({ timeout: 30_000 });
    await setEditorsManageAccess(page, again, false);
    await closeDialogs(page);
    // This run's folder is the editor's newest membership.
    const links = await sharedLinks(bob);
    const members = await api(bob, 'GET', `drive/v2/shares/${links.at(-1)?.ShareID}/members`);
    expect(members.status, JSON.stringify(members.body)).toBe(422);
    await checkAnswers(test.info(), alice, bob, carol);
});

test('owner trashes the shared folder, then restores it', async () => {
    const page = alice.page;
    await goHome(page);
    await selectItem(page, folder);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, folder)).toBeHidden();

    await sharedWithMe(bob.page);
    await expect(row(bob.page, folder)).toBeHidden({ timeout: 30_000 });

    await page.goto('/trash');
    await selectOnly(exactRow(page, folder));
    await page.getByTestId('toolbar-restore').click();
    await expect(exactRow(page, folder)).toBeHidden();

    await sharedWithMe(bob.page);
    await expect(row(bob.page, folder)).toBeVisible({ timeout: 30_000 });
    await openFolder(bob.page, folder);
    await expect(row(bob.page, `renamed-${file}`)).toBeVisible();
    await checkAnswers(test.info(), alice, bob);
});

test('colleague declines an invitation', async () => {
    const page = alice.page;
    await goHome(page);
    await newFolder(page, declined);
    await share(page, declined, [bob.email], 'Viewer');
    await closeDialogs(page);

    await sharedWithMe(bob.page);
    const item = row(bob.page, declined);
    await expect(item).toBeVisible({ timeout: 30_000 });
    await item.getByTestId('share-decline-button').click();
    // The client always asks first. Wait for that question: checking for it right after the
    // click raced the modal, which Firefox and WebKit draw a moment later than Chromium.
    const confirm = bob.page.getByRole('dialog').filter({ hasText: 'Decline invitation?' });
    await expect(confirm)
        .toBeVisible()
        .catch(async (e) => {
            // Say where the click went (Firefox only): the page's address and any dialog shown.
            const dialogs = await bob.page.getByRole('dialog').allInnerTexts().catch(() => []);
            throw new Error(`no "Decline invitation?" at ${bob.page.url()}; dialogs: ${JSON.stringify(dialogs).slice(0, 400)}\n${String(e)}`);
        });
    await confirm.getByRole('button', { name: 'Decline invite' }).click();
    await expect(item).toBeHidden({ timeout: 30_000 });
    await bob.page.reload();
    await expect(row(bob.page, folder)).toBeVisible({ timeout: 60_000 });
    await expect(row(bob.page, declined)).toHaveCount(0);

    const dialog = await openShareDialog(page, declined);
    await expect(dialog.getByTestId('share-owner')).toBeVisible();
    await expect(dialog.getByTestId('share-members').filter({ hasText: bob.email })).toHaveCount(0);
    await closeDialogs(page);
    await checkAnswers(test.info(), alice, bob);
});

test('owner shares a single file, then removes access', async () => {
    const page = alice.page;
    await goHome(page);
    await upload(page, single, `single ${run}\n`);
    const dialog = await share(page, single, [bob.email], 'Viewer');
    await expect(dialog.getByTestId('share-members').filter({ hasText: bob.email })).toBeVisible({ timeout: 60_000 });
    await closeDialogs(page);

    await accept(bob.page, single);
    await selectItem(bob.page, single);
    const download = await readDownload(bob.page, () => bob.page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(`single ${run}\n`);

    const again = await openShareDialog(page, single);
    const member = again.getByTestId('share-members').filter({ hasText: bob.email });
    await member.getByRole('button', { name: /can (view|edit)/i }).click();
    await page.getByRole('button', { name: /Remove access/ }).click();
    await expect(member).toHaveCount(0, { timeout: 30_000 });
    await closeDialogs(page);

    await sharedWithMe(bob.page);
    await expect(row(bob.page, folder)).toBeVisible();
    await expect(row(bob.page, single)).toHaveCount(0);
    await shot(bob, '09-access-removed');
    await checkAnswers(test.info(), alice, bob);
});

test('colleague leaves a share', async () => {
    const page = alice.page;
    await goHome(page);
    await newFolder(page, leaveFolder);
    await share(page, leaveFolder, [bob.email], 'Editor');
    await closeDialogs(page);

    await accept(bob.page, leaveFolder);
    await selectItem(bob.page, leaveFolder);
    await bob.page.getByTestId('toolbar-shared-with-me-leave').click();
    await bob.page.getByRole('dialog').getByRole('button', { name: /Remove|Leave|Confirm/ }).last().click();
    await expect(row(bob.page, leaveFolder)).toHaveCount(0, { timeout: 30_000 });
    await bob.page.reload();
    await expect(row(bob.page, folder)).toBeVisible({ timeout: 60_000 });
    await expect(row(bob.page, leaveFolder)).toHaveCount(0);

    // The owner no longer lists them.
    await goHome(page);
    const dialog = await openShareDialog(page, leaveFolder);
    await expect(dialog.getByTestId('share-owner')).toBeVisible();
    await expect(dialog.getByTestId('share-members').filter({ hasText: bob.email })).toHaveCount(0);
    await closeDialogs(page);
    await checkAnswers(test.info(), alice, bob);
});

test('owner shares with a team', async () => {
    const page = alice.page;
    await goHome(page);
    // The team: a contact group shared with its members. The Contacts panel makes it in the
    // full web app (contacts-teams.spec.ts); the stock Drive client here has no panel, so make
    // it with the same calls the panel sends.
    const label = await api(alice, 'POST', 'core/v4/labels', { Name: team, Color: '#1DA583', Type: 2, Team: 1 });
    expect(label.status, JSON.stringify(label.body)).toBe(200);
    const ids: string[] = [];
    for (const m of [memberName, otherName]) {
        const found = await api(alice, 'GET', `contacts/v4/contacts/emails?Email=${encodeURIComponent(`${m}@${emailDomain}`)}`);
        expect(found.status).toBe(200);
        ids.push(found.body.ContactEmails[0].ID);
    }
    const added = await api(alice, 'PUT', 'contacts/v4/contacts/emails/label', { LabelID: label.body.Label.ID, ContactEmailIDs: ids });
    expect(added.status, JSON.stringify(added.body)).toBe(200);
    await page.reload();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });

    await newFolder(page, teamFolder);
    const dialog = await share(page, teamFolder, [team], 'Viewer');
    await expect(dialog.getByTestId('share-members')).toHaveCount(2, { timeout: 60_000 });
    await shot(alice, '10-team');
    await closeDialogs(page);

    await accept(carol.page, teamFolder);
    await openFolder(carol.page, teamFolder);
    await accept(bob.page, teamFolder);
    await checkAnswers(test.info(), alice, bob, carol);
});

test('owner invites an address with no account yet', async () => {
    const page = alice.page;
    await goHome(page);
    const dialog = await share(page, teamFolder, [newcomerEmail], 'Viewer');
    const member = dialog.getByTestId('share-members').filter({ hasText: newcomerEmail });
    await expect(member).toBeVisible({ timeout: 60_000 });
    await expect(member).toContainText('pending');
    await shot(alice, '11-external');
    await closeDialogs(page);
    // Looking up the keys of an address with no account answers 422 (33102), which the client
    // takes as "not a Proton user".
    alice.failures = alice.failures.filter((f) => !/core\/v4\/keys\/all 422$/.test(f));
    await checkAnswers(test.info(), alice);
});

test('the newcomer gets an account and finds the share', async ({ browser }) => {
    test.skip(!serverBin || !serverData, 'set E2E_VAULTDRIVE_BIN and E2E_DATA to add the newcomer account');
    execFileSync(serverBin, ['user', 'add', '-data', serverData, '-name', newcomer, '-email', newcomerEmail], {
        env: { ...process.env, VAULTDRIVE_PASSWORD: password },
    });
    // The owner's client turns the external invitation into a normal one (the volume events
    // list it as convertible) once it sees the account exists.
    const page = alice.page;
    await goHome(page);
    await expect(async () => {
        const dialog = await openShareDialog(page, teamFolder);
        const member = dialog.getByTestId('share-members').filter({ hasText: newcomerEmail });
        try {
            await expect(member).toContainText(/can view/i, { timeout: 5_000 });
        } finally {
            await closeDialogs(page);
        }
    }).toPass({ timeout: 90_000 });
    await shot(alice, '12-newcomer-converted');

    const person = await signIn(browser, newcomer);
    try {
        await accept(person.page, teamFolder);
        await openFolder(person.page, teamFolder);
        await shot(person, '13-newcomer-in');
        await checkAnswers(test.info(), alice, person);
    } finally {
        await person.context.close();
    }
});
