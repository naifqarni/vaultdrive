/**
 * Two organizations on one server, through the real Drive and Account web clients, each person
 * in their own browser (docs/system-map.md, "Between organizations"):
 *
 *  a. Acme's administrator (E2E_USERNAME, alice) and Globex's (E2E_OUTSIDER, dave) set up their
 *     organizations' keys in the Account app, which makes them real organizations;
 *  b. isolated by default: Acme's member (E2E_SHARE_MEMBER, bob) does not find dave in the share
 *     dialog, the key lookup and a direct invitation answer as if dave had no account, and
 *     sharing with dave's address can only be a guest invitation; dave gets nothing;
 *  c. a member cannot change the sharing policy or links (Account page and API refuse);
 *  d. the policy: with "Linked organizations only" the share dialog refuses the guest invitation;
 *     with public links off bob cannot make a public link and the link he made earlier stops
 *     opening, and opens again once they are back on;
 *  e. a guest: alice shares a folder with an outside address; the invitee signs up from the
 *     emailed invitation (email code from this test's mail sink) and becomes Acme's guest;
 *     alice's client turns the invitation into a direct one, the guest accepts, opens the folder
 *     and reads a file, cannot upload or share, and sees no member directory, no shared drives
 *     and nobody in Globex; alice sees the guest on the Outside sharing page and removes it;
 *  f. linked: alice makes a link code on the Outside sharing page and dave accepts it; bob now
 *     finds dave and shares with him directly, and dave shares back with bob;
 *  g. dave unlinks: each side loses the other's shares, and isolation is back.
 *
 * Server: started by scripts/start-server.sh with mail to this test's sink, then
 * E2E_OUTSIDER=dave scripts/sharing-users.sh (alice, bob, carol in Acme; dave in Globex):
 *
 *   VAULTDRIVE_SMTP_HOST=127.0.0.1 VAULTDRIVE_SMTP_PORT=2588 VAULTDRIVE_SMTP_SECURITY=none \
 *   VAULTDRIVE_SMTP_FROM=drive@vaultdrive.localhost E2E_DATA=/tmp/e2e-guests E2E_PORT=18088 \
 *   scripts/start-server.sh && E2E_DATA=/tmp/e2e-guests E2E_OUTSIDER=dave scripts/sharing-users.sh
 *
 *   API_TARGET=http://127.0.0.1:18088 PORT=4188 E2E_USERNAME=alice E2E_PASSWORD='correct horse battery' \
 *   E2E_SHARE_MEMBER=bob E2E_OUTSIDER=dave E2E_SMTP_PORT=2588 \
 *   npx playwright test tests/guests-orgs.spec.ts --reporter=list
 *
 * Every 5xx answer and every uncaught page error fails the test it happened in; console errors
 * of the Account app's Outside sharing page fail it too. Screenshots go to test-results/guests-orgs/.
 */
import { type Browser, type BrowserContext, type Page, type TestInfo, expect, test } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { type Server as NetServer, createServer } from 'node:net';

import { handleOnboarding, openFolder, row, selectItem, signedIn, skipRecoveryMethod } from './helpers';

const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const password = process.env.E2E_PASSWORD || '';
const adminName = process.env.E2E_USERNAME || '';
const memberName = process.env.E2E_SHARE_MEMBER || '';
const outsiderName = process.env.E2E_OUTSIDER || '';
const smtpPort = Number(process.env.E2E_SMTP_PORT || 0);
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const run = Date.now().toString(36);
const shots = 'test-results/guests-orgs';

test.skip(!adminName || !password || !memberName || !outsiderName, 'set E2E_USERNAME, E2E_PASSWORD, E2E_SHARE_MEMBER and E2E_OUTSIDER');
test.describe.configure({ mode: 'serial' });

const bobFolder = `acme-${run}`;
const bobFile = `acme-note-${run}.txt`;
const guestFolder = `for-guest-${run}`;
const guestFile = `guest-note-${run}.txt`;
const linkedFolder = `linked-${run}`;
const daveFolder = `globex-${run}`;
const guestEmail = `gina-${run}@outside.test`;
const guestPassword = `guest password ${run}`;

interface Person {
    name: string;
    email: string;
    context: BrowserContext;
    page: Page;
    failures: string[];
    errors: string[];
    console: string[];
    uid: string;
}

const people: Person[] = [];
let alice: Person;
let bob: Person;
let dave: Person;

const watch = (person: Person, page: Page) => {
    page.on('request', (request) => {
        const uid = request.headers()['x-pm-uid'];
        if (uid && page === person.page) {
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
};

const newPerson = async (browser: Browser, name: string, email = `${name}@${emailDomain}`): Promise<Person> => {
    const context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const page = await context.newPage();
    const person: Person = { name, email, context, page, failures: [], errors: [], console: [], uid: '' };
    watch(person, page);
    await handleOnboarding(page);
    people.push(person);
    return person;
};

const signInDrive = async (p: Person, login = p.name, pass = password) => {
    await p.page.goto('/login');
    await p.page.locator('#username').fill(login);
    await p.page.locator('#password').fill(pass);
    await p.page.getByRole('button', { name: 'Sign in' }).click();
    await expect(p.page.getByTestId('toolbar-new-folder').or(p.page.getByTestId('drive-explorer-row')).first()).toBeVisible({
        timeout: 60_000,
    });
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

/** Answers the client may get on purpose in these flows. */
const expected = [
    /^GET \/api\/drive\/v2\/shares\/(my-files|photos) 422$/, // a new account has no volume yet
    /^GET \/api\/core\/v4\/keys(\/all)? 422$/, // an address without an account the caller may reach
];

const checkAnswers = async (testInfo: TestInfo, ...who: Person[]) => {
    const lines: string[] = [];
    for (const p of who) {
        for (const f of p.failures.splice(0)) {
            if (!expected.some((e) => e.test(f))) {
                lines.push(`${p.name}: ${f}`);
            }
        }
        for (const e of p.console.splice(0)) {
            console.log(`[${testInfo.title}] ${p.name} console error: ${e}`);
        }
    }
    if (lines.length) {
        console.log(`[${testInfo.title}] answers >= 400:\n  ${lines.join('\n  ')}`);
    }
    expect(lines.filter((l) => / 5\d\d$/.test(l))).toEqual([]);
    const errors = who.flatMap((p) => p.errors.splice(0).map((e) => `${p.name}: ${e}`));
    expect(errors).toEqual([]);
};

const shot = (p: Person, name: string) => p.page.screenshot({ path: `${shots}/${p.name}-${name}.png` }).catch(() => {});

const goHome = async (page: Page) => {
    await page.goto('/');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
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

const closeDialogs = async (page: Page) => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

const openShareDialog = async (page: Page, name: string) => {
    await selectItem(page, name);
    await page.getByTestId('toolbar-share-link').click();
    const dialog = page.getByRole('dialog');
    await expect(dialog.getByText('Who has access').or(dialog.getByPlaceholder(/Add people/)).first()).toBeVisible();
    return dialog;
};

/** Types an address into the share dialog and presses Share. */
const shareWith = async (page: Page, name: string, email: string) => {
    const dialog = await openShareDialog(page, name);
    const input = dialog.getByPlaceholder(/Add people/).first();
    await input.fill(email);
    await input.press('Enter');
    await dialog.getByRole('button', { name: 'Share', exact: true }).click();
    return dialog;
};

const sharedWithMe = async (page: Page) => {
    await page.goto('/shared-with-me');
    await expect(page.getByText('Shared with me').first()).toBeVisible({ timeout: 60_000 });
};

const accept = async (page: Page, name: string) => {
    await expect(async () => {
        await sharedWithMe(page);
        await expect(row(page, name)).toBeVisible({ timeout: 10_000 });
    }).toPass({ timeout: 90_000 });
    const button = row(page, name).getByTestId('share-accept-button');
    if (await button.isVisible().catch(() => false)) {
        await button.click();
        await expect(button).toBeHidden({ timeout: 30_000 });
    }
};

// ---- Account app ----

const reauth = async (page: Page) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: 'Authenticate' });
    if (!(await button.waitFor({ timeout: 6000 }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(password);
    await button.click();
    await button.waitFor({ state: 'detached', timeout: 30_000 });
};

/** Opens the Account app in a second tab of the person's browser, signed in. */
const accountPage = async (p: Person) => {
    const page = await p.context.newPage();
    watch(p, page);
    await page.goto(`${accountURL}/login`);
    // Signed in before in this browser: the Account app goes straight in (on to Drive in the
    // shipped build, web/scripts/minimal.mjs), or lists the account.
    const username = page.locator('#username');
    const listed = page.getByText(p.email).first();
    const inApp = () => /^\/(u\/\d+|apps)(\/|$)/.test(new URL(page.url()).pathname);
    await expect
        .poll(async () => (await username.isVisible()) || inApp() || (await listed.isVisible()), { timeout: 30_000 })
        .toBe(true);
    if (!(await username.isVisible())) {
        if (!inApp()) {
            await page.getByText(p.email).first().click();
        }
        await signedIn(page);
        return page;
    }
    await username.fill(p.name);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await signedIn(page);
    return page;
};

const setUpOrganization = async (page: Page, name: string) => {
    await page.goto(`${accountURL}/u/0/drive/multi-user-support`);
    const enable = page.getByRole('button', { name: /^(Set up organization|Enable multi-user support)$/ });
    const users = page.getByRole('link', { name: /^Users( and addresses)?$/ });
    const setUp = page.getByRole('button', { name: /^Set up organization|^Get started/ });
    // An organization made for the admin, with a name and no key yet, asks for its setup
    // first (web/org-setup); its name is filled in already.
    const gate = page.getByTestId('vd-org-setup:start');
    await expect(enable.or(users).or(setUp).or(gate).first()).toBeVisible({ timeout: 30_000 });
    if (await gate.isVisible()) {
        await gate.click();
        await reauth(page);
        // The admin may still rename it; the steps below look for this run's name.
        await page.locator('#organization-name').fill(name);
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });
    } else if (await enable.isVisible()) {
        await enable.click();
        await reauth(page);
        await page.locator('#organization-name').fill(name);
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await expect(page.getByText('Organization activated').first()).toBeVisible({ timeout: 30_000 });
    }
};

const openOutsideSharing = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/outside-sharing`);
    await expect(page.getByTestId('outside-sharing-policy')).toBeVisible({ timeout: 30_000 });
};

// ---- Mail sink ----

const inbox: string[] = [];
let smtp: NetServer | undefined;

const startSink = () =>
    new Promise<void>((resolve, reject) => {
        smtp = createServer((sock) => {
            let data = false;
            let buf = '';
            sock.write('220 e2e ESMTP\r\n');
            sock.on('data', (chunk) => {
                buf += chunk.toString('utf8');
                for (;;) {
                    if (data) {
                        const end = buf.indexOf('\r\n.\r\n');
                        if (end < 0) {
                            return;
                        }
                        inbox.push(buf.slice(0, end));
                        buf = buf.slice(end + 5);
                        data = false;
                        sock.write('250 OK\r\n');
                        continue;
                    }
                    const nl = buf.indexOf('\r\n');
                    if (nl < 0) {
                        return;
                    }
                    const line = buf.slice(0, nl);
                    buf = buf.slice(nl + 2);
                    const cmd = line.slice(0, 4).toUpperCase();
                    if (cmd === 'EHLO' || cmd === 'HELO') {
                        sock.write('250 e2e\r\n');
                    } else if (cmd === 'DATA') {
                        data = true;
                        sock.write('354 go ahead\r\n');
                    } else if (cmd === 'QUIT') {
                        sock.end('221 bye\r\n');
                    } else {
                        sock.write('250 OK\r\n');
                    }
                }
            });
        });
        smtp.once('error', reject);
        smtp.listen(smtpPort, '127.0.0.1', () => resolve());
    });

/** Waits for a mail to an address whose text matches re, and returns the match. */
const waitForMail = async (to: string, re: RegExp, after = 0) => {
    for (let i = 0; i < 120; i++) {
        for (const mail of inbox.slice(after).reverse()) {
            const text = mail.replace(/=\r\n/g, '').replace(/=3D/g, '=');
            if (text.toLowerCase().includes(to.toLowerCase())) {
                const m = text.match(re);
                if (m) {
                    return m;
                }
            }
        }
        await new Promise((r) => setTimeout(r, 500));
    }
    throw new Error(`no mail to ${to} matching ${re}`);
};

test.beforeAll(async ({ browser }) => {
    mkdirSync(shots, { recursive: true });
    if (smtpPort) {
        await startSink();
    }
    alice = await newPerson(browser, adminName);
    bob = await newPerson(browser, memberName);
    dave = await newPerson(browser, outsiderName);
    await signInDrive(alice);
    await signInDrive(bob);
    await signInDrive(dave);
});

test.afterAll(async () => {
    smtp?.close();
    for (const p of people) {
        await p.context.close().catch(() => {});
    }
});

test('a. both administrators set up their organizations', async () => {
    for (const [p, org] of [
        [alice, `Acme ${run}`],
        [dave, `Globex ${run}`],
    ] as const) {
        const page = await accountPage(p);
        await setUpOrganization(page, org);
        await openOutsideSharing(page);
        await expect(page.getByLabel('Guests and linked organizations')).toBeChecked();
        await page.close();
    }
    // Back on the policy every test starts from.
    for (const p of [alice, dave]) {
        expect((await api(p, 'PUT', 'core/v4/organizations/sharing-policy', { ExternalSharing: 0, PublicLinks: 1 })).status).toBe(200);
    }
    await checkAnswers(test.info(), alice, dave);
});

test('b. a member does not find someone of another organization', async () => {
    const page = bob.page;
    await goHome(page);
    await newFolder(page, bobFolder);
    await openFolder(page, bobFolder);
    await upload(page, bobFile, `acme only ${run}\n`);
    await goHome(page);

    // The key lookup and a direct invitation answer as if dave had no account.
    const keys = await api(bob, 'GET', `core/v4/keys/all?Email=${dave.email}`);
    expect(keys.status).toBe(422);
    expect(keys.body.Code).toBe(33102);
    // Nor does the share dialog suggest him while typing.
    const dialog = await openShareDialog(page, bobFolder);
    const input = dialog.getByPlaceholder(/Add people/).first();
    await input.fill(outsiderName);
    await page.waitForTimeout(1_500);
    await expect(page.getByRole('option').filter({ hasText: dave.email })).toHaveCount(0);
    await expect(page.getByText(dave.email)).toHaveCount(0);
    // A colleague is suggested.
    await input.fill(alice.name);
    await expect(page.getByText(alice.email).first()).toBeVisible({ timeout: 15_000 });
    await shot(bob, 'b-suggestions');
    await input.fill('');
    await closeDialogs(page);

    // Sharing with his address is a guest invitation: dave gets nothing.
    const shared = await shareWith(page, bobFolder, dave.email);
    const member = shared.getByTestId('share-members').filter({ hasText: dave.email });
    await expect(member).toBeVisible({ timeout: 60_000 });
    await expect(member).toContainText('pending');
    await shot(bob, 'b-external');
    await closeDialogs(page);
    const invitations = await api(dave, 'GET', 'drive/v2/shares/invitations');
    expect(invitations.body.Invitations).toEqual([]);
    await sharedWithMe(dave.page);
    await expect(row(dave.page, bobFolder)).toHaveCount(0);
    await checkAnswers(test.info(), bob, dave);
});

test('c. a member cannot change the policy or links', async () => {
    for (const [method, path, body] of [
        ['PUT', 'core/v4/organizations/sharing-policy', { ExternalSharing: 2 }],
        ['PUT', 'core/v4/organizations/sharing-policy', { PublicLinks: 0 }],
        ['GET', 'core/v4/organizations/sharing-policy', undefined],
        ['POST', 'core/v4/organizations/links', undefined],
        ['GET', 'core/v4/organizations/guests', undefined],
    ] as const) {
        const res = await api(bob, method, path, body);
        expect(res.status, `${method} ${path}`).toBe(403);
    }
    const policy = await api(alice, 'GET', 'core/v4/organizations/sharing-policy');
    expect(policy.body).toMatchObject({ ExternalSharing: 0, PublicLinks: 1 });
    // The Account app does not offer the page to a member.
    const page = await accountPage(bob);
    await page.goto(`${accountURL}/u/0/drive/outside-sharing`);
    await page.waitForTimeout(3_000);
    await expect(page.getByTestId('outside-sharing-policy')).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Outside sharing' })).toHaveCount(0);
    await page.close();
    bob.failures = bob.failures.filter((f) => !/organizations\/(sharing-policy|links|guests) 403$/.test(f));
    await checkAnswers(test.info(), bob);
});

/** Turns the public link of the selected item on in the share dialog; returns its path. */
const makePublicLink = async (page: Page, name: string) => {
    await selectItem(page, name);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await section.locator('label:has(input[type="checkbox"])').first().click();
    return section;
};

test('d. the policy: linked organizations only, public links off', async ({ browser }) => {
    const page = bob.page;
    const policyFolder = `policy-${run}`;
    await goHome(page);
    await newFolder(page, policyFolder);

    // Alice chooses "Linked organizations only" on the Outside sharing page.
    const admin = await accountPage(alice);
    await openOutsideSharing(admin);
    await admin.getByText('Linked organizations only', { exact: true }).click();
    // Bob's pending guest invitation (b.) is outside access this policy no longer allows: the
    // page lists what goes and saves once Alice confirms.
    const confirmRemove = admin.getByTestId('outside-sharing-confirm-remove');
    await expect(confirmRemove).toBeVisible({ timeout: 15_000 });
    await shot({ ...alice, page: admin }, 'd-confirm-removal');
    await confirmRemove.click();
    await expect(admin.getByText(/Sharing policy saved/).first()).toBeVisible({ timeout: 15_000 });
    alice.failures = alice.failures.filter((f) => !/organizations\/sharing-policy 409$/.test(f));
    await openOutsideSharing(admin);
    await expect(admin.getByLabel('Linked organizations only')).toBeChecked();
    await shot({ ...alice, page: admin }, 'd-policy');

    // Bob's guest invitation is refused, with the reason.
    await shareWith(page, policyFolder, `someone-${run}@outside.test`);
    await expect(page.getByText('Your organization only allows sharing with linked organizations').first()).toBeVisible({
        timeout: 30_000,
    });
    await shot(bob, 'd-refused');
    await closeDialogs(page);
    const dialog = await openShareDialog(page, policyFolder);
    await expect(dialog.getByTestId('share-members').filter({ hasText: 'outside.test' })).toHaveCount(0);
    await closeDialogs(page);
    bob.failures = bob.failures.filter((f) => !/external-invitations 422$/.test(f));

    // Back to the default on the page.
    await admin.getByText('Guests and linked organizations', { exact: true }).click();
    await expect(admin.getByText('Sharing policy saved').first()).toBeVisible({ timeout: 15_000 });

    // A public link made while links are allowed.
    await goHome(page);
    const section = await makePublicLink(page, bobFolder);
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    const url = new URL(await link.inputValue());
    const publicPath = `${url.pathname}${url.hash}`;
    await closeDialogs(page);

    const visitor = await browser.newContext();
    const open = async () => {
        const v = await visitor.newPage();
        await v.goto(publicPath);
        return v;
    };
    let v = await open();
    await expect(v.getByTestId('name-cell').filter({ hasText: bobFile })).toBeVisible({ timeout: 60_000 });
    await v.close();

    // Public links off (API: the Outside sharing page has no switch for it yet).
    expect((await api(alice, 'PUT', 'core/v4/organizations/sharing-policy', { PublicLinks: 0 })).body).toMatchObject({
        ExternalSharing: 0,
        PublicLinks: 0,
    });
    v = await open();
    await expect(v.getByTestId('name-cell').filter({ hasText: bobFile })).toHaveCount(0);
    await expect(v.getByTestId('vd-public-error').getByRole('heading', { name: 'This link is no longer available' })).toBeVisible({ timeout: 60_000 });
    await v.screenshot({ path: `${shots}/visitor-d-links-off.png` });
    await v.close();
    // Nor can bob make a new one.
    await goHome(page);
    await makePublicLink(page, policyFolder);
    await expect(page.getByText('Your organization does not allow public links').first()).toBeVisible({ timeout: 30_000 });
    await shot(bob, 'd-no-public-link');
    await closeDialogs(page);
    bob.failures = bob.failures.filter((f) => !/\/urls 422$/.test(f));

    // On again: the old link opens.
    await api(alice, 'PUT', 'core/v4/organizations/sharing-policy', { PublicLinks: 1 });
    v = await open();
    await expect(v.getByTestId('name-cell').filter({ hasText: bobFile })).toBeVisible({ timeout: 60_000 });
    await visitor.close();
    await admin.close();
    await checkAnswers(test.info(), alice, bob);
});

let gina: Person;

test('e. a guest gets exactly what was shared, and nothing else', async ({ browser }) => {
    test.skip(!smtpPort, 'set E2E_SMTP_PORT and point the server at the mail sink');
    test.setTimeout(300_000);
    const page = alice.page;
    await goHome(page);
    await newFolder(page, guestFolder);
    await openFolder(page, guestFolder);
    await upload(page, guestFile, `for the guest ${run}\n`);
    await goHome(page);
    const mails = inbox.length;
    const dialog = await shareWith(page, guestFolder, guestEmail);
    await expect(dialog.getByTestId('share-members').filter({ hasText: guestEmail })).toContainText('pending', { timeout: 60_000 });
    await closeDialogs(page);

    // The invitation email names the sign-up page.
    const [, signupPath] = await waitForMail(guestEmail, /https?:\/\/[^\s/]+(\/drive\/signup\?email=[^\s]+)/, mails);
    gina = await newPerson(browser, 'gina', guestEmail);
    const g = gina.page;
    await g.goto(`${accountURL}${signupPath}`);
    await expect(g.getByRole('button', { name: /^(Start using FSS Drive now|Create account)$/ })).toBeVisible({ timeout: 60_000 });
    await g.locator('#password').fill(guestPassword);
    const confirm = g.locator('#password-confirm');
    if (await confirm.isVisible().catch(() => false)) {
        await confirm.fill(guestPassword);
    }
    const codeMails = inbox.length;
    await g.getByRole('button', { name: /^(Start using FSS Drive now|Create account)$/ }).click();
    // The address is proven with a code sent to it.
    const verify = g.getByRole('dialog', { name: 'Human verification' });
    await expect(verify).toBeVisible({ timeout: 60_000 });
    const emailBox = verify.getByRole('textbox', { name: 'Email address' });
    if (!(await emailBox.inputValue())) {
        await emailBox.fill(guestEmail);
    }
    await verify.getByRole('button', { name: 'Get verification code' }).click();
    const [, code] = await waitForMail(guestEmail, /Subject:[^\r\n]*?\b(\d{6})\b/, codeMails);
    await verify.getByRole('textbox', { name: 'Verification code' }).fill(code);
    await verify.getByRole('button', { name: 'Verify' }).click();
    // No recovery phrase step (web/scripts/pqc-default.mjs): the display name, then the account is ready.
    const displayName = g.getByRole('textbox', { name: 'Display name' });
    await expect(displayName).toBeVisible({ timeout: 60_000 });
    await displayName.fill('Gina Guest');
    await g.getByRole('button', { name: 'Continue' }).click();
    await skipRecoveryMethod(g);
    // The Account app hands over to Drive's sign-in page.
    await g.waitForURL(/\/login/, { timeout: 60_000 });
    const created = gina.failures.splice(0).filter((f) => !/payments\/v5\/web-configuration 422$|users\/external 422$/.test(f));
    expect(created).toEqual([]);

    // Gina signs in to Drive with her address.
    await signInDrive(gina, guestEmail, guestPassword);
    const me = await api(gina, 'GET', 'core/v4/users');
    expect(me.body.User).toMatchObject({ Name: guestEmail, MaxSpace: 0 });

    // Alice's client turns the invitation into a direct one, as a viewer.
    await expect(async () => {
        const d = await openShareDialog(page, guestFolder);
        try {
            await expect(d.getByTestId('share-members').filter({ hasText: guestEmail })).toContainText(/can view/i, { timeout: 5_000 });
        } finally {
            await closeDialogs(page);
        }
    }).toPass({ timeout: 120_000 });
    await shot(alice, 'e-guest-converted');

    // Gina accepts, opens the folder and reads the file, and can do nothing else with it.
    await accept(g, guestFolder);
    await openFolder(g, guestFolder);
    await expect(row(g, guestFile)).toBeVisible({ timeout: 30_000 });
    await expect(g.getByTestId('toolbar-upload-file')).toHaveCount(0);
    await shot(gina, 'e-guest-folder');
    const links = (await api(gina, 'GET', 'drive/v2/sharedwithme')).body.Links as { ShareID: string }[];
    expect(links).toHaveLength(1);
    const shareID = links[0].ShareID;
    const invite = await api(gina, 'POST', `drive/v2/shares/${shareID}/invitations`, {
        Invitation: { InviterEmail: guestEmail, InviteeEmail: alice.email, Permissions: 4, KeyPacket: 'a3A=', KeyPacketSignature: 'kps' },
    });
    expect(invite.status).toBe(422);
    const publicLink = await api(gina, 'POST', `drive/shares/${shareID}/urls`, { CreatorEmail: guestEmail, Permissions: 4, Flags: 2 });
    expect(publicLink.status).toBe(422);

    // No member directory, no shared drives, nobody from Globex.
    const contacts = await api(gina, 'GET', 'contacts/v4/contacts/emails?PageSize=100');
    const emails = ((contacts.body.ContactEmails || []) as { Email: string }[]).map((c) => c.Email.toLowerCase());
    expect(emails).not.toContain(alice.email);
    expect(emails).not.toContain(bob.email);
    expect((await api(gina, 'GET', 'contacts/v4/contacts?PageSize=100')).body.Contacts || []).toEqual([]);
    expect((await api(gina, 'GET', 'drive/organization/volumes')).body.Volumes || []).toEqual([]);
    // The members list (an organization of one, as every account has) names nobody else.
    const members = JSON.stringify((await api(gina, 'GET', 'core/v4/members?IncludeAddresses=1')).body);
    for (const who of [alice, bob, dave]) {
        expect(members).not.toContain(who.email);
    }
    expect((await api(gina, 'GET', 'core/v4/organizations/guests')).status).toBeGreaterThanOrEqual(400);
    expect((await api(gina, 'GET', `core/v4/keys/all?Email=${dave.email}`)).body.Code).toBe(33102);
    // Nor is she asked to move files from Nextcloud: she has no storage of her own.
    expect((await api(gina, 'GET', 'drive/v2/migration/nextcloud')).body.Migration).toMatchObject({ Available: false, Prompt: false });
    await goHome(g).catch(() => g.goto('/'));
    await expect(g.getByText('Move from Nextcloud')).toHaveCount(0);
    await expect(g.getByTestId('nextcloud-prompt')).toHaveCount(0);
    await g.goto('/shared-drives');
    await g.waitForTimeout(3_000);
    await expect(g.getByText(/Acme|Globex/)).toHaveCount(0);
    await shot(gina, 'e-guest-shared-drives');
    gina.failures = gina.failures.filter((f) => !/(invitations|urls|members|guests|volumes\/admin) (403|422)$/.test(f));
    // Her own shares verify: none carries the scoped login the server keeps for a guest.
    expect(gina.console.filter((e) => /Failed to verify share/.test(e))).toEqual([]);
    await checkAnswers(test.info(), alice, gina);

    // Alice sees the guest on the Outside sharing page and removes it: Gina's session ends.
    const admin = await accountPage(alice);
    await openOutsideSharing(admin);
    const guests = admin.getByTestId('outside-sharing-guests');
    await expect(guests).toContainText(guestEmail);
    await shot({ ...alice, page: admin }, 'e-guests');
    await guests.locator('tr, li, div').filter({ hasText: guestEmail }).getByRole('button', { name: 'Remove' }).last().click();
    // The page asks before it removes a guest.
    await admin.getByRole('dialog').filter({ hasText: 'Remove guest' }).getByRole('button', { name: 'Remove' }).click();
    await expect(guests.getByText(guestEmail)).toHaveCount(0, { timeout: 15_000 });
    expect((await api(gina, 'GET', 'core/v4/users')).status).toBe(401);
    await admin.close();
    await checkAnswers(test.info(), alice);
});

test('f. linked organizations find each other and share both ways', async () => {
    // Alice asks for a link on the Outside sharing page; Dave enters the code on his.
    const a = await accountPage(alice);
    await openOutsideSharing(a);
    await a.getByTestId('outside-sharing-new-code').click();
    const code = ((await a.getByTestId('outside-sharing-code').textContent()) || '').trim();
    expect(code).toMatch(/^vdlink-/);
    const d = await accountPage(dave);
    await openOutsideSharing(d);
    await d.getByTestId('outside-sharing-accept-code').fill(code);
    await d.getByRole('button', { name: 'Link', exact: true }).click();
    await expect(d.getByText('Organizations linked')).toBeVisible({ timeout: 15_000 });
    await expect(d.getByTestId('outside-sharing-links')).toContainText(/Acme /);
    await openOutsideSharing(a);
    await expect(a.getByTestId('outside-sharing-links')).toContainText(/Globex /);
    await shot({ ...alice, page: a }, 'f-linked');
    await a.close();
    await d.close();

    // Bob now finds Dave and shares with him directly.
    const keys = await api(bob, 'GET', `core/v4/keys/all?Email=${dave.email}`);
    expect(keys.status).toBe(200);
    const page = bob.page;
    await goHome(page);
    await newFolder(page, linkedFolder);
    const dialog = await shareWith(page, linkedFolder, dave.email);
    const member = dialog.getByTestId('share-members').filter({ hasText: dave.email });
    await expect(member).toBeVisible({ timeout: 60_000 });
    await expect(member).not.toContainText('pending');
    await closeDialogs(page);
    await accept(dave.page, linkedFolder);
    await openFolder(dave.page, linkedFolder);
    await shot(dave, 'f-in-acme-folder');

    // And Dave shares back with Bob.
    await goHome(dave.page);
    await newFolder(dave.page, daveFolder);
    const back = await shareWith(dave.page, daveFolder, bob.email);
    await expect(back.getByTestId('share-members').filter({ hasText: bob.email })).toBeVisible({ timeout: 60_000 });
    await closeDialogs(dave.page);
    await accept(page, daveFolder);
    await openFolder(page, daveFolder);
    await shot(bob, 'f-in-globex-folder');
    await checkAnswers(test.info(), alice, bob, dave);
});

test('g. unlinking takes back what the link allowed', async () => {
    const d = await accountPage(dave);
    await openOutsideSharing(d);
    await d.getByTestId('outside-sharing-links').getByRole('button', { name: 'Unlink' }).click();
    await d.getByRole('dialog').getByRole('button', { name: 'Unlink' }).click();
    await expect(d.getByTestId('outside-sharing-links')).toHaveCount(0, { timeout: 15_000 });
    await d.close();

    // Each side lost the other's folder.
    for (const [p, gone] of [
        [dave, linkedFolder],
        [bob, daveFolder],
    ] as const) {
        await expect(async () => {
            await sharedWithMe(p.page);
            await p.page.waitForTimeout(1_000);
            await expect(row(p.page, gone)).toHaveCount(0);
        }).toPass({ timeout: 60_000 });
    }
    expect((await api(dave, 'GET', 'drive/v2/sharedwithme')).body.Links).toEqual([]);
    await shot(bob, 'g-after-unlink');
    // The share dialog no longer lists Dave; isolation is back.
    await goHome(bob.page);
    const dialog = await openShareDialog(bob.page, linkedFolder);
    await expect(dialog.getByTestId('share-members').filter({ hasText: dave.email })).toHaveCount(0);
    await closeDialogs(bob.page);
    expect((await api(bob, 'GET', `core/v4/keys/all?Email=${dave.email}`)).body.Code).toBe(33102);
    // Both audit logs say so.
    for (const p of [alice, dave]) {
        const events = await api(p, 'GET', 'account/organization/events/organization');
        const types = ((events.body.Items || []) as { EventType: string }[]).map((e) => e.EventType);
        expect(types).toContain('organization.link_access_revoked');
    }
    await checkAnswers(test.info(), alice, bob, dave);
});

test('h. the Outside sharing page has no console errors', async () => {
    const page = await accountPage(alice);
    const errors: string[] = [];
    page.on('console', (m) => {
        if (m.type() === 'error' && !/Failed to load resource|proton\.me|telemetry|metrics|FlagProvider|CORS policy/.test(m.text())) {
            errors.push(m.text().slice(0, 300));
        }
    });
    page.on('pageerror', (e) => errors.push(e.message));
    await openOutsideSharing(page);
    await expect(page.getByTestId('outside-sharing-policy')).toBeVisible();
    await page.getByText('Nobody outside the organization', { exact: true }).click();
    await expect(page.getByText('Sharing policy saved')).toBeVisible({ timeout: 15_000 });
    await page.getByText('Guests and linked organizations', { exact: true }).click();
    await expect(page.getByText('Sharing policy saved').first()).toBeVisible({ timeout: 15_000 });
    await page.getByTestId('outside-sharing-new-code').click();
    await expect(page.getByTestId('outside-sharing-links')).toContainText('Waiting for the other administrator');
    await page.getByTestId('outside-sharing-links').getByRole('button').last().click();
    await page.getByRole('dialog').getByRole('button', { name: 'Cancel code' }).click();
    await expect(page.getByTestId('outside-sharing-links')).toHaveCount(0, { timeout: 15_000 });
    await shot({ ...alice, page }, 'h-page');
    await page.close();
    expect(errors).toEqual([]);
    await checkAnswers(test.info(), alice);
});
