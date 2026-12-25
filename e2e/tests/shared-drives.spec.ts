/**
 * An organization's shared drives (internal/server/org_volumes.go, web/shared-drives), through
 * the real Drive web client, with each person in their own browser context:
 *
 *  - the organization's administrator (E2E_USERNAME) makes a shared drive on the Shared drives
 *    page and adds two colleagues to it: E2E_SHARE_MEMBER (default bob) as an editor and
 *    E2E_SHARE_OTHER (default carol) as a viewer;
 *  - both accept and find the drive on their Shared drives page; the editor uploads a file,
 *    makes a folder, renames, trashes and restores (Undo) inside it, and the administrator sees
 *    it all, restores what was trashed from the drive's own Deleted files and deletes it for good;
 *  - the viewer can open and read it, but the UI offers no way to change it and the server
 *    refuses a client that skips the UI;
 *  - what happens in the drive shows on the Activity page, with decrypted names;
 *  - someone from another organization (E2E_OUTSIDER, default dave) sees none of it, neither on
 *    the page nor through the API; a member who is not an administrator cannot make drives;
 *  - removing the viewer from the drive ends their access;
 *  - the administrator renames the drive, then deletes it, and it is gone for everyone.
 *
 * The four accounts share E2E_PASSWORD: E2E_OUTSIDER=dave scripts/sharing-users.sh makes them,
 * alice, bob and carol in one organization (alice its administrator) and dave in another one.
 * Skipped unless E2E_SHARE_MEMBER is set. Every 5xx the client gets fails the test it happened
 * in; 4xx answers and console errors are printed. Screenshots go to test-results/shared-drives/.
 */
import { type Browser, type BrowserContext, type Page, type TestInfo, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const admin = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const editorName = process.env.E2E_SHARE_MEMBER || '';
const viewerName = process.env.E2E_SHARE_OTHER || 'carol';
const outsiderName = process.env.E2E_OUTSIDER || 'dave';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const run = Date.now().toString(36);
const shots = 'test-results/shared-drives';

test.skip(!admin || !password || !editorName, 'set E2E_USERNAME, E2E_PASSWORD and E2E_SHARE_MEMBER');
test.describe.configure({ mode: 'serial' });

const driveName = `Projects ${run}`;
const renamedDrive = `Plans ${run}`;
const file = `brief-${run}.txt`;
const fileBody = `shared drive ${run}\n`;
const renamedFile = `final-${file}`;
const folder = `minutes-${run}`;
const scratch = `scratch-${run}.txt`;

interface Person {
    name: string;
    email: string;
    context: BrowserContext;
    page: Page;
    failures: string[]; // API answers of 400 and up
    errors: string[]; // uncaught page errors
    console: string[]; // console errors
    uid: string; // the session's UID, for calls made outside the client
}

let alice: Person;
let bob: Person;
let carol: Person;
let dave: Person;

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

type Drive = { VolumeID: string; ShareID?: string; LinkID?: string; Name: string; Holder?: boolean };

/** The shared drives a person can open (GET /drive/organization/volumes). */
const drivesOf = async (p: Person) => {
    const { status, body } = await api(p, 'GET', 'drive/organization/volumes');
    expect(status).toBe(200);
    return body.Volumes as Drive[];
};

// The IDs of this run's drive, read from the administrator's list.
let drive: Drive;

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

const closeDialogs = async (page: Page) => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

/** Opens the Shared drives page from the sidebar. */
const sharedDrives = async (page: Page) => {
    await page.goto('/');
    await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Shared drives' }).click();
    await expect(page).toHaveURL(/\/shared-drives/);
    // Loaded: a drive, or the note that there is none.
    await expect(page.getByTestId('shared-drives').locator('li').first().or(page.getByTestId('shared-drives-empty'))).toBeVisible({
        timeout: 30_000,
    });
};

const driveRow = (page: Page, name: string) => page.getByTestId('shared-drives').locator('li').filter({ hasText: name });

/** Opens a drive from the Shared drives page: Drive's own folder view of its root. */
const openDrive = async (page: Page, name: string) => {
    await sharedDrives(page);
    await driveRow(page, name).getByRole('button', { name }).click();
    await expect(page).toHaveURL(/\/folder\//, { timeout: 30_000 });
};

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

/** Invites people to the drive from its Share button, with a role. */
const addMember = async (page: Page, email: string, role: 'Viewer' | 'Editor') => {
    await sharedDrives(page);
    await driveRow(page, driveName).getByTestId('shared-drive-share').click();
    const dialog = page.getByRole('dialog');
    const input = dialog.getByPlaceholder(/Add people/).first();
    await expect(input).toBeVisible({ timeout: 30_000 });
    await input.fill(email);
    await input.press('Enter');
    const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
    if (!(await roleButton.textContent())?.includes(role === 'Viewer' ? 'view' : 'edit')) {
        await roleButton.click();
        await page.getByRole('button', { name: new RegExp(`^${role}`) }).click();
    }
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    const member = dialog.getByTestId('share-members').filter({ hasText: email });
    await expect(member).toBeVisible({ timeout: 60_000 });
    await expect(member).toContainText(role === 'Viewer' ? /can view/i : /can edit/i);
    return dialog;
};

/** Accepts a pending invitation to the drive in "Shared with me". */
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

test.beforeAll(async ({ browser }) => {
    alice = await signIn(browser, admin);
    bob = await signIn(browser, editorName);
    carol = await signIn(browser, viewerName);
    dave = await signIn(browser, outsiderName);
});

test.afterEach(async ({}, testInfo) => {
    if (testInfo.status !== testInfo.expectedStatus) {
        await checkAnswers(testInfo, ...[alice, bob, carol, dave].filter(Boolean)).catch(() => {});
    }
});

test.afterAll(async () => {
    // A failed run leaves its drive behind: delete it (E2E_KEEP=1 keeps it).
    if (alice && drive && process.env.E2E_KEEP !== '1') {
        await api(alice, 'DELETE', `drive/organization/volumes/${drive.VolumeID}`).catch(() => {});
    }
    for (const p of [alice, bob, carol, dave]) {
        if (p?.errors.length) {
            console.log(`${p.name} page errors:\n  ${p.errors.join('\n  ')}`);
        }
        await p?.context.close();
    }
});

test('administrator makes a shared drive', async () => {
    const page = alice.page;
    await sharedDrives(page);
    await page.getByTestId('shared-drive-new').click();
    await page.getByTestId('shared-drive-name').fill(driveName);
    await page.getByTestId('shared-drive-size').fill('1');
    await page.getByTestId('shared-drive-create').click();
    await expect(page.getByText('Shared drive created').first()).toBeVisible({ timeout: 30_000 });
    await expect(driveRow(page, driveName)).toBeVisible();
    await expect(driveRow(page, driveName).getByTestId('shared-drive-share')).toBeVisible();
    await shot(alice, '01-created');

    const mine = await drivesOf(alice);
    drive = mine.find((d) => d.Name === driveName)!;
    expect(drive?.Holder).toBe(true);
    // It is not the administrator's "My files".
    await page.goto('/');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await expect(row(page, driveName)).toHaveCount(0);

    // Inside it, the administrator can work like in any folder.
    await openDrive(page, driveName);
    await expect(page.getByTestId('toolbar-upload-file')).toBeVisible({ timeout: 30_000 });
    await upload(page, file, fileBody);
    await checkAnswers(test.info(), alice);
});

test('administrator adds an editor and a viewer', async () => {
    const page = alice.page;
    await addMember(page, bob.email, 'Editor');
    await closeDialogs(page);
    const dialog = await addMember(page, carol.email, 'Viewer');
    await shot(alice, '02-members');
    await expect(dialog.getByTestId('share-members').filter({ hasText: bob.email })).toContainText(/can edit/i);
    await closeDialogs(page);
    await checkAnswers(test.info(), alice);
});

test('members accept and find the drive on their Shared drives page', async () => {
    for (const p of [bob, carol]) {
        await accept(p.page, driveName);
        await sharedDrives(p.page);
        await expect(driveRow(p.page, driveName)).toBeVisible({ timeout: 30_000 });
        // Members are not administrators of the organization: they cannot make drives, nor share this one.
        await expect(p.page.getByTestId('shared-drive-new')).toHaveCount(0);
        await expect(driveRow(p.page, driveName).getByTestId('shared-drive-share')).toHaveCount(0);
        await shot(p, '03-shared-drives');
        const theirs = await drivesOf(p);
        expect(theirs.find((d) => d.VolumeID === drive.VolumeID)).toMatchObject({ ShareID: drive.ShareID, Holder: false });
        // Making one through the API is refused too.
        const made = await api(p, 'POST', 'drive/organization/volumes', { VolumeName: 'nope', MaxSpace: 1 });
        expect(made.status).toBe(403);
        p.failures.splice(0);
    }
    await checkAnswers(test.info(), bob, carol);
});

test('editor uploads, makes a folder, renames, trashes and restores', async () => {
    const page = bob.page;
    await openDrive(page, driveName);
    await expect(row(page, file)).toBeVisible({ timeout: 30_000 });
    await expect(page.getByTestId('toolbar-upload-file')).toBeVisible({ timeout: 30_000 });
    await upload(page, scratch, `scratch ${run}\n`);
    await newFolder(page, folder);
    await selectItem(page, file);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(fileBody);
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(renamedFile);
    await page.getByRole('dialog').getByRole('button', { name: 'Rename', exact: true }).click();
    await expect(row(page, renamedFile)).toBeVisible();

    // Trash, then take it back with the notification's Undo.
    await selectItem(page, scratch);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, scratch)).toHaveCount(0);
    await page.getByRole('button', { name: 'Undo' }).first().click();
    await expect(row(page, scratch)).toBeVisible({ timeout: 30_000 });
    await shot(bob, '04-editor');

    // And trash it for good this time.
    await selectItem(page, scratch);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, scratch)).toHaveCount(0);
    await checkAnswers(test.info(), bob);
});

test('administrator sees the editor changes', async () => {
    const page = alice.page;
    await openDrive(page, driveName);
    await expect(row(page, renamedFile)).toBeVisible({ timeout: 30_000 });
    await expect(row(page, folder)).toBeVisible();
    await expect(row(page, scratch)).toHaveCount(0);
    await shot(alice, '05-sees-changes');

    // The drive's deleted files: the editor's trashed file is there, and comes back.
    const trash = async () => {
        await sharedDrives(page);
        await driveRow(page, driveName).getByTestId('shared-drive-trash').click();
        const dialog = page.getByRole('dialog');
        await expect(dialog.getByTestId('shared-drive-trash-item').or(dialog.getByTestId('shared-drive-trash-empty'))).toBeVisible({
            timeout: 30_000,
        });
        return dialog;
    };
    let dialog = await trash();
    const trashed = dialog.getByTestId('shared-drive-trash-item').filter({ hasText: scratch });
    await expect(trashed).toBeVisible();
    await shot(alice, '05b-drive-trash');
    await trashed.getByRole('button', { name: 'Restore' }).click();
    await expect(dialog.getByTestId('shared-drive-trash-empty')).toBeVisible({ timeout: 30_000 });
    await closeDialogs(page);
    await openDrive(page, driveName);
    await expect(row(page, scratch)).toBeVisible({ timeout: 30_000 });

    // Trashed again, then deleted for good from there.
    await selectItem(page, scratch);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, scratch)).toHaveCount(0);
    dialog = await trash();
    await dialog.getByTestId('shared-drive-trash-item').filter({ hasText: scratch }).getByRole('button', { name: 'Delete permanently' }).click();
    await expect(dialog.getByTestId('shared-drive-trash-empty')).toBeVisible({ timeout: 30_000 });
    await closeDialogs(page);
    await checkAnswers(test.info(), alice);
});

test('viewer reads the drive but cannot change it', async () => {
    const page = carol.page;
    await openDrive(page, driveName);
    await expect(row(page, renamedFile)).toBeVisible({ timeout: 30_000 });
    await expect(page.getByTestId('toolbar-upload-file')).toHaveCount(0);
    await expect(page.getByTestId('toolbar-new-folder')).toHaveCount(0);
    await selectItem(page, renamedFile);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(readFileSync(download.path, 'utf8')).toBe(fileBody);
    await expect(page.getByTestId('toolbar-rename')).toHaveCount(0);
    await expect(page.getByTestId('toolbar-trash')).toHaveCount(0);
    await shot(carol, '06-viewer');

    // The server refuses a client that skips the UI.
    const base = `drive/v2/volumes/${drive.VolumeID}`;
    const children = await api(carol, 'GET', `${base}/folders/${drive.LinkID}/children`);
    expect(children.status).toBe(200);
    const anyChild = (children.body.LinkIDs as string[])[0];
    const refusals = [
        await api(carol, 'POST', `${base}/folders`, {
            ParentLinkID: drive.LinkID, Name: 'x', Hash: 'h', NodeKey: 'k', NodePassphrase: 'p', NodePassphraseSignature: 's',
            NodeHashKey: 'hk', SignatureEmail: carol.email,
        }),
        await api(carol, 'POST', `drive/v2/volumes/${drive.VolumeID}/files`, {
            ParentLinkID: drive.LinkID, Name: 'x', Hash: 'h', NodeKey: 'k', NodePassphrase: 'p', NodePassphraseSignature: 's',
            ContentKeyPacket: 'c', MIMEType: 'text/plain', SignatureEmail: carol.email,
        }),
        await api(carol, 'PUT', `${base}/links/${anyChild}/rename`, { Name: 'x', Hash: 'h', OriginalHash: 'h', NameSignatureEmail: carol.email }),
        await api(carol, 'POST', `${base}/trash_multiple`, { LinkIDs: [anyChild] }),
        await api(carol, 'PUT', `drive/organization/volumes/${drive.VolumeID}`, { VolumeName: 'mine now' }),
        await api(carol, 'DELETE', `drive/organization/volumes/${drive.VolumeID}`),
    ];
    for (const r of refusals) {
        // trash_multiple answers 200 with a per-item error.
        if (r.status === 200) {
            expect(JSON.stringify(r.body)).toMatch(/"Code":(?!1000\b)\d+/);
            for (const res of r.body.Responses || []) {
                expect(res.Response?.Code, JSON.stringify(r.body)).not.toBe(1000);
            }
            continue;
        }
        expect(r.status, JSON.stringify(r.body)).toBeGreaterThanOrEqual(400);
        expect(r.status).toBeLessThan(500);
    }
    carol.failures.splice(0);
    await page.reload();
    await expect(row(page, renamedFile)).toBeVisible({ timeout: 60_000 });
    await checkAnswers(test.info(), carol);
});

test('what happens in the drive shows on the Activity page', async () => {
    for (const p of [alice, carol]) {
        const page = p.page;
        await page.goto('/');
        await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Activity' }).first().click();
        const entries = page.getByTestId('activity-entry');
        await expect(entries.first()).toBeVisible({ timeout: 30_000 });
        await expect(entries.filter({ hasText: `${bob.name} created ${folder}` }).first()).toBeVisible({ timeout: 30_000 });
        await expect(entries.filter({ hasText: `${bob.name} renamed ${renamedFile}` }).first()).toBeVisible();
        // The file bob trashed was deleted for good since: it has no name any more.
        await expect(entries.filter({ hasText: `${bob.name} moved a deleted file to the trash` }).first()).toBeVisible();
        await expect(entries.filter({ hasText: `${admin} restored a deleted file from the trash` }).first().or(
            entries.filter({ hasText: 'You restored a deleted file from the trash' }).first()
        )).toBeVisible();
        await expect(entries.filter({ hasText: 'deleted a deleted file permanently' }).first()).toBeVisible();
        await shot(p, '07-activity');
        // Asking the photos API about anything in the drive is a client bug (422).
        expect(p.failures.filter((f) => f.includes('/drive/photos/volumes/'))).toEqual([]);
    }
    await checkAnswers(test.info(), alice, carol);
});

test('someone from another organization sees none of it', async () => {
    const page = dave.page;
    await sharedDrives(page);
    await expect(driveRow(page, driveName)).toHaveCount(0);
    // An administrator of another organization: may make drives of their own, never see this one.
    await expect(page.getByTestId('shared-drive-new')).toBeVisible();
    await shot(dave, '08-outsider');
    expect((await drivesOf(dave)).map((d) => d.VolumeID)).not.toContain(drive.VolumeID);
    const all = await api(dave, 'GET', 'drive/organization/volumes/admin');
    expect(all.status).toBe(200);
    expect((all.body.Volumes as Drive[]).map((d) => d.VolumeID)).not.toContain(drive.VolumeID);
    for (const [method, path, data] of [
        ['GET', `drive/volumes/${drive.VolumeID}`],
        ['GET', `drive/shares/${drive.ShareID}`],
        ['GET', `drive/v2/volumes/${drive.VolumeID}/folders/${drive.LinkID}/children`],
        ['POST', `drive/v2/volumes/${drive.VolumeID}/links`, { LinkIDs: [drive.LinkID] }],
        ['PUT', `drive/organization/volumes/${drive.VolumeID}`, { VolumeName: 'taken over' }],
        ['DELETE', `drive/organization/volumes/${drive.VolumeID}`],
    ] as [string, string, unknown?][]) {
        const r = await api(dave, method, path, data);
        if (r.status === 200) {
            // The links route answers with what the caller may see: nothing.
            expect(r.body.Links ?? null, `${method} ${path}: ${JSON.stringify(r.body)}`).toEqual([]);
            continue;
        }
        expect(r.status, `${method} ${path}: ${JSON.stringify(r.body)}`).toBeGreaterThanOrEqual(400);
        expect(r.status).toBeLessThan(500);
    }
    // Nor can they invite themselves.
    const invite = await api(dave, 'POST', `drive/v2/shares/${drive.ShareID}/invitations`, {
        Invitation: { InviterEmail: dave.email, InviteeEmail: dave.email, Permissions: 22, KeyPacket: 'a3A=', KeyPacketSignature: 'kps' },
    });
    expect(invite.status).toBeGreaterThanOrEqual(400);
    expect(invite.status).toBeLessThan(500);
    dave.failures.splice(0);
    await checkAnswers(test.info(), dave);
});

test('removing the viewer ends their access', async () => {
    const page = alice.page;
    await sharedDrives(page);
    await driveRow(page, driveName).getByTestId('shared-drive-share').click();
    const dialog = page.getByRole('dialog');
    const member = dialog.getByTestId('share-members').filter({ hasText: carol.email });
    await expect(member).toBeVisible({ timeout: 30_000 });
    await member.getByRole('button', { name: /can (view|edit)/i }).click();
    await page.getByRole('button', { name: /Remove access/ }).click();
    await expect(member).toHaveCount(0, { timeout: 30_000 });
    await closeDialogs(page);

    await sharedDrives(carol.page);
    await expect(driveRow(carol.page, driveName)).toHaveCount(0);
    await shot(carol, '09-removed');
    expect((await drivesOf(carol)).map((d) => d.VolumeID)).not.toContain(drive.VolumeID);
    const children = await api(carol, 'GET', `drive/v2/volumes/${drive.VolumeID}/folders/${drive.LinkID}/children`);
    expect(children.status).toBeGreaterThanOrEqual(400);
    expect(children.status).toBeLessThan(500);
    carol.failures.splice(0);
    await checkAnswers(test.info(), alice, carol);
});

test('administrator renames the drive', async () => {
    const page = alice.page;
    await sharedDrives(page);
    await driveRow(page, driveName).getByTestId('shared-drive-rename').click();
    await page.getByTestId('shared-drive-rename-name').fill(renamedDrive);
    await page.getByTestId('shared-drive-rename-save').click();
    await expect(page.getByText('Shared drive renamed').first()).toBeVisible({ timeout: 30_000 });
    await expect(driveRow(page, renamedDrive)).toBeVisible();
    await expect(driveRow(page, driveName)).toHaveCount(0);
    await shot(alice, '10-renamed');

    // The editor sees the new name, on the page and inside the drive (its root folder's name,
    // encrypted in the administrator's browser).
    await sharedDrives(bob.page);
    await expect(driveRow(bob.page, renamedDrive)).toBeVisible({ timeout: 30_000 });
    await openDrive(bob.page, renamedDrive);
    await expect(row(bob.page, renamedFile)).toBeVisible({ timeout: 30_000 });
    await bob.page.reload();
    await expect(bob.page.getByRole('main').getByText(renamedDrive).first()).toBeVisible({ timeout: 60_000 });
    await shot(bob, '11-renamed-inside');
    await checkAnswers(test.info(), alice, bob);
});

test('administrator deletes the drive', async () => {
    const page = alice.page;
    await sharedDrives(page);
    await driveRow(page, renamedDrive).getByTestId('shared-drive-delete').click();
    await page.getByTestId('shared-drive-delete-confirm').click();
    await expect(page.getByText('Shared drive deleted').first()).toBeVisible({ timeout: 30_000 });
    await expect(driveRow(page, renamedDrive)).toHaveCount(0);
    await shot(alice, '12-deleted');

    await sharedDrives(bob.page);
    await expect(driveRow(bob.page, renamedDrive)).toHaveCount(0);
    expect((await drivesOf(bob)).map((d) => d.VolumeID)).not.toContain(drive.VolumeID);
    const gone = await api(bob, 'GET', `drive/volumes/${drive.VolumeID}`);
    expect(gone.status).toBe(422);
    bob.failures.splice(0);
    drive = undefined as unknown as Drive;
    await checkAnswers(test.info(), alice, bob);
});
