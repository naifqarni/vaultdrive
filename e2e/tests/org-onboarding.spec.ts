/**
 * A new organization, from the operator's panel to a member working in a shared drive, in the
 * real Account and Drive web apps:
 *
 *   a. the operator creates the organization (POST /api/organizations on the admin port); its
 *      first administrator gets an email with a link, opens it, and chooses a password;
 *   b. the administrator is asked to set up the organization, which makes its key;
 *   c. the administrator adds a user;
 *   d. the administrator makes a shared drive on the Shared drives page, puts a folder in
 *      it, and shares the drive with the user;
 *   e. the user signs in, accepts, opens the drive from their own Shared drives page, sees
 *      the folder and adds one.
 *
 * Nothing has to exist beforehand: each run makes its own organization. The server needs
 * organizations on, the admin port, a public URL and mail to this test's sink:
 *
 *   VAULTDRIVE_PUBLIC_URL=http://drive.vaultdrive.localhost:4183 \
 *   VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2526 VAULTDRIVE_SMTP_SECURITY=none \
 *   VAULTDRIVE_SMTP_FROM=drive@vaultdrive.localhost \
 *   vaultdrive serve -listen 127.0.0.1:8096 -admin-addr 127.0.0.1:8097 ...
 *
 *   PORT=4183 E2E_BASE_URL=http://127.0.0.1:4183 API_TARGET=http://127.0.0.1:8096 \
 *   E2E_ADMIN_URL=http://127.0.0.1:8097 E2E_ADMIN_TOKEN=<token> E2E_SMTP_PORT=2526 \
 *   npx playwright test tests/org-onboarding.spec.ts --reporter=list
 *
 * E2E_ADMIN_TOKEN is an operator's API token (vdop_...): sign in to the panel as an operator
 * and make one under Operators, Your API tokens (docs/admin.md).
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { type Server as NetServer, createServer } from 'node:net';

import { handleOnboarding, row, signedIn } from './helpers';

const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const driveURL = process.env.E2E_DRIVE_URL || `http://drive.vaultdrive.localhost:${port}`;
const adminURL = process.env.E2E_ADMIN_URL || '';
const adminToken = process.env.E2E_ADMIN_TOKEN || '';
const smtpPort = Number(process.env.E2E_SMTP_PORT || 0);
const mailDomain = process.env.E2E_MEMBER_DOMAIN || 'example.com';

// The flow creates an organization and accounts. Refuse anything but this machine.
if (process.env.E2E_ALLOW_REMOTE !== '1') {
    for (const url of [accountURL, driveURL, adminURL].filter(Boolean)) {
        const host = new URL(url).hostname;
        if (!['127.0.0.1', 'localhost', '[::1]', '::1'].includes(host) && !host.endsWith('.localhost')) {
            throw new Error(`${url} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
        }
    }
}

const run = Date.now().toString(36);
const secret = () => `pw-${run}-${Math.random().toString(36).slice(2)}`;
const org = `Onboard ${run}`;
const admin = { name: `Dana ${run}`, email: `dana-${run}@${mailDomain}`, password: process.env.E2E_PASSWORD || secret() };
// E2E_MEMBER_EMAIL and E2E_MEMBER_PASSWORD name the user, for a run whose accounts are used
// afterwards (the single sign-on flow in scripts/keycloak-account-flow.mjs, say).
const member = {
    name: `Milo ${run}`,
    email: process.env.E2E_MEMBER_EMAIL || `milo-${run}@${mailDomain}`,
    password: process.env.E2E_MEMBER_PASSWORD || secret(),
};
const drive = `Projects ${run}`;
const adminFolder = `plans-${run}`;
const memberFolder = `notes-${run}`;

const inbox: string[] = [];
let smtp: NetServer | undefined;

/** A mail sink: just enough SMTP to take messages from the server, kept in inbox. */
const startSmtp = () =>
    new Promise<void>((resolve, reject) => {
        smtp = createServer((sock) => {
            let buf = '';
            let inData = false;
            sock.write('220 e2e ESMTP\r\n');
            sock.on('data', (chunk) => {
                buf += chunk.toString('utf8');
                for (;;) {
                    if (inData) {
                        const end = buf.indexOf('\r\n.\r\n');
                        if (end < 0) {
                            return;
                        }
                        inbox.push(buf.slice(0, end));
                        buf = buf.slice(end + 5);
                        inData = false;
                        sock.write('250 OK\r\n');
                        continue;
                    }
                    const eol = buf.indexOf('\r\n');
                    if (eol < 0) {
                        return;
                    }
                    const cmd = buf.slice(0, eol).slice(0, 4).toUpperCase();
                    buf = buf.slice(eol + 2);
                    if (cmd === 'DATA') {
                        inData = true;
                        sock.write('354 go ahead\r\n');
                    } else if (cmd === 'QUIT') {
                        sock.end('221 bye\r\n');
                        return;
                    } else {
                        sock.write(cmd === 'EHLO' || cmd === 'HELO' ? '250 e2e\r\n' : '250 OK\r\n');
                    }
                }
            });
            sock.on('error', () => {});
        });
        smtp.once('error', reject);
        smtp.listen(smtpPort, '127.0.0.1', () => resolve());
    });

/** The join link in the newest email to an address. Quoted-printable soft breaks are undone. */
const waitForJoinToken = async (to: string) => {
    for (let i = 0; i < 60; i++) {
        const mail = [...inbox].reverse().find((m) => m.toLowerCase().includes(to.toLowerCase()));
        const token = mail?.replace(/=\r\n/g, '').match(/\/join#token=(?:3D)?([A-Za-z0-9_-]+)/)?.[1];
        if (token) {
            return token;
        }
        await new Promise((r) => setTimeout(r, 500));
    }
    throw new Error(`no invitation email to ${to}`);
};

const operator = async (method: string, path: string, body?: unknown) => {
    const res = await fetch(`${adminURL}${path}`, {
        method,
        headers: { Authorization: `Bearer ${adminToken}`, 'X-Vaultdrive-Admin': '1', 'Content-Type': 'application/json' },
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    const json = await res.json().catch(() => ({}));
    expect(res.status, `${method} ${path}: ${JSON.stringify(json)}`).toBe(200);
    return json;
};

/** Answers the "confirm it's really you" password prompt if it shows up. */
const reauth = async (page: Page, pass: string, timeout = 6000) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: 'Authenticate' });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(pass);
    await button.click();
    await button.waitFor({ state: 'detached', timeout: 30_000 });
};

const signInDrive = async (browser: Browser, email: string, pass: string) => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const page = await context.newPage();
    await handleOnboarding(page);
    await page.goto(`${driveURL}/login`);
    await page.locator('#username').fill(email);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(pass);
    await page.keyboard.press('Enter');
    await expect(page.getByText('My files', { exact: true }).first()).toBeVisible({ timeout: 90_000 });
    return { context, page };
};

const newFolder = async (page: Page, name: string) => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(name);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, name)).toBeVisible({ timeout: 30_000 });
};

const openSharedDrive = async (page: Page) => {
    await page.getByRole('link', { name: 'Shared drives' }).click();
    const entry = page.getByTestId('shared-drives').getByRole('button', { name: drive });
    await expect(entry).toBeVisible({ timeout: 30_000 });
    await entry.click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 30_000 });
};

test.describe.configure({ mode: 'serial' });
test.skip(!adminURL || !adminToken || !smtpPort, 'set E2E_ADMIN_URL, E2E_ADMIN_TOKEN and E2E_SMTP_PORT, and point the server at the mail sink');

let browser: Browser;
let adminContext: BrowserContext;
let adminPage: Page;

test.beforeAll(async ({ browser: b }) => {
    browser = b;
    await startSmtp();
});

test.afterAll(async () => {
    await adminContext?.close();
    smtp?.close();
});

test('a. the operator creates the organization; its administrator joins from the emailed link', async () => {
    const created = await operator('POST', '/api/organizations', { Name: org, AdminEmail: admin.email, AdminName: admin.name, MaxMembers: 10 });
    expect(created.Invited, JSON.stringify(created)).toBe(true);
    expect(created.TemporaryPassword).toBeUndefined();
    // Nothing is emailed at creation: the operator sends the invitation
    // once the organization's setup looks right.
    expect(created.InviteSent).toBe(false);
    await operator('POST', `/api/organizations/${created.ID}/invite`);

    const token = await waitForJoinToken(admin.email);
    adminContext = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    adminPage = await adminContext.newPage();
    await handleOnboarding(adminPage);
    await adminPage.goto(`${accountURL}/join#token=${token}`);
    await expect(adminPage.locator('#username')).toHaveValue(admin.email, { timeout: 60_000 });
    await adminPage.locator('#password').fill(admin.password);
    await adminPage.locator('#password-repeat').fill(admin.password);
    await adminPage.locator('form[name=loginForm] button[type=submit]').click();
    await adminPage.waitForURL((u) => !u.pathname.startsWith('/join'), { timeout: 60_000 });
    // The shipped build goes on to Drive (helpers.ts, signedIn).
    await signedIn(adminPage);

    const orgs = await operator('GET', `/api/organizations?q=${encodeURIComponent(org)}`);
    expect(orgs.Organizations[0]).toMatchObject({ Name: org, Owner: admin.email, OwnerPending: false });
});

test('b. the administrator is asked to set up the organization, and does', async () => {
    // A company the operator created: its administrator cannot skip making the organization's
    // key (web/org-setup), and the name is the one the operator gave it.
    await adminPage.goto(`${accountURL}/u/0/`);
    // Proton's Prompt puts the test id on its header; the dialog is the whole prompt.
    const gate = adminPage.getByRole('dialog').filter({ has: adminPage.getByTestId('vd-org-setup') });
    await expect(gate).toBeVisible({ timeout: 60_000 });
    await expect(gate).toContainText(`You are the administrator of ${org}.`);
    await adminPage.keyboard.press('Escape');
    await expect(gate).toBeVisible();
    await adminPage.getByTestId('vd-org-setup:start').click();
    await reauth(adminPage, admin.password);
    await expect(adminPage.locator('#organization-name')).toHaveValue(org, { timeout: 30_000 });
    await adminPage.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
    await expect(adminPage.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });
    await adminPage.reload();
    await expect(adminPage.getByRole('navigation').first()).toBeVisible({ timeout: 60_000 });
    await expect(gate).toBeHidden({ timeout: 10_000 });
});

test('c. the administrator adds a user', async () => {
    await adminPage.goto(`${accountURL}/u/0/drive/users-addresses`);
    await adminPage.getByRole('button', { name: 'Add user', exact: true }).click();
    const dialog = adminPage.getByRole('dialog').filter({ hasText: 'Add new user' });
    await dialog.locator('#name').fill(member.name);
    await dialog.getByRole('button', { name: 'Create password instead' }).click();
    await dialog.locator('#address').fill(member.email);
    await dialog.locator('#password').fill(member.password);
    await dialog.locator('#password-repeat').fill(member.password);
    await dialog.locator('input[id^=id-]').first().fill('1');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await reauth(adminPage, admin.password);
    await expect(adminPage.getByRole('row').filter({ hasText: member.email })).toBeVisible({ timeout: 60_000 });
});

test('d. the administrator makes a shared drive and shares it with the user', async () => {
    await adminPage.goto(`${driveURL}/`);
    await expect(adminPage.getByText('My files', { exact: true }).first()).toBeVisible({ timeout: 90_000 });
    await adminPage.getByRole('link', { name: 'Shared drives' }).click();
    await expect(adminPage.getByTestId('shared-drives-empty')).toBeVisible({ timeout: 30_000 });
    await adminPage.getByTestId('shared-drive-new').click();
    await adminPage.getByTestId('shared-drive-name').fill(drive);
    await adminPage.getByTestId('shared-drive-size').fill('1');
    await adminPage.getByTestId('shared-drive-create').click();
    const entry = adminPage.getByTestId('shared-drives').getByRole('button', { name: drive });
    await expect(entry).toBeVisible({ timeout: 30_000 });

    // Share the drive itself, with Proton's own dialog.
    await adminPage.getByTestId('shared-drive-share').click();
    // Its title is "Share" with the item's name on a line of its own (web/scripts/ledger-drive.mjs).
    const dialog = adminPage.getByRole('dialog', { name: new RegExp(`^Share\\s*${drive.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`) });
    await expect(dialog).toBeVisible({ timeout: 30_000 });
    await dialog.locator('input').first().fill(member.email);
    await adminPage.keyboard.press('Enter');
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    await expect(dialog.getByText(member.email)).toBeVisible({ timeout: 30_000 });
    await dialog.getByRole('button', { name: 'Close' }).first().click();

    // The drive opens as a folder its holder can write to.
    await entry.click();
    await expect(adminPage.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 30_000 });
    await newFolder(adminPage, adminFolder);
});

test('e. the user opens the shared drive and works in it', async () => {
    const { context, page } = await signInDrive(browser, member.email, member.password);
    try {
        // The invitation waits under "Shared with me".
        await page.goto(`${driveURL}/u/0/shared-with-me`);
        const invitation = row(page, drive);
        await expect(invitation).toBeVisible({ timeout: 60_000 });
        const acceptButton = invitation.getByTestId('share-accept-button');
        if (await acceptButton.isVisible().catch(() => false)) {
            await acceptButton.click();
            await expect(acceptButton).toBeHidden({ timeout: 30_000 });
        }

        // No "New shared drive" for a user who is not an administrator.
        await openSharedDrive(page);
        await expect(row(page, adminFolder)).toBeVisible({ timeout: 30_000 });
        await newFolder(page, memberFolder);
    } finally {
        await context.close();
    }

    // The administrator sees what the user added.
    await adminPage.reload();
    await expect(row(adminPage, memberFolder)).toBeVisible({ timeout: 60_000 });
});
