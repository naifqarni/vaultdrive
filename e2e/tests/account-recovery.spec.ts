/**
 * Getting back in: a member of a customer's organization forgets their password, or loses the
 * phone with their authenticator app, and recovers through Proton's Account and Drive apps the
 * way they would on their own, with what they saved when they set up recovery.
 *
 *   1. bob turns on an authenticator app, saves a recovery phrase (Account > Recovery >
 *      Recovery phrase), uploads a file in Drive and leaves Drive open;
 *   2. bob forgot his password and lost his phone: "Forgot password?" on the sign-in page, the
 *      recovery phrase, a new password. He is signed in; the Drive he left open is signed out;
 *      his next sign-in asks for no code (the reset turned two-factor authentication off, as the
 *      app said it would); his file opens and downloads byte for byte (the keys survived); the
 *      old password no longer works;
 *   3. the recovery file the Account app offers downloads (only a reset that makes new keys uses
 *      it, which this server does not offer: docs/two-factor-and-recovery.md);
 *   4. carol lost the phone with her authenticator app: she signs in with one of the single-use
 *      recovery codes she saved; the same code is refused the second time, another one works;
 *   5. carol, who has no recovery phrase, forgets her password: the app tells her the account
 *      cannot be recovered that way, and her administrator's user list offers no password
 *      change for an account whose keys only she holds (the organization's managed members get
 *      one: org-admin.spec.ts, step f2);
 *   6. in Arabic: an outdated recovery phrase is refused, with the server's message (in English:
 *      the server has no Arabic); after ten wrong ones from the same address even the right
 *      phrase is refused for a while, while his password still signs him in (the two are
 *      counted apart).
 *
 * bob and carol are members of alice's organization with keys of their own ("private"), as
 * scripts/sharing-users.sh makes them; `e2e/scripts/ci-run.sh account-recovery` sets it up.
 * Needs the Account app and Drive built in SSO mode. Screenshots go to
 * test-results/account-recovery/.
 */
import { type Browser, type BrowserContext, type Page, expect, test } from '@playwright/test';
import { existsSync, mkdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { runInNewContext } from 'node:vm';

import { ApiRecorder, authenticator, handleOnboarding, handleOrgSetup, readDownload, row, selectOnly } from './helpers';

const admin = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const bob = process.env.E2E_RECOVERY_MEMBER || '';
const carol = process.env.E2E_TOTP_MEMBER || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const driveURL = process.env.E2E_DRIVE_URL || `http://drive.vaultdrive.localhost:${port}`;
const here = dirname(fileURLToPath(import.meta.url));
const shotsDir = join(here, '..', 'test-results', 'account-recovery');

// The Account app's own Arabic, for step 6: its ar_SA.json, or the copy in the build (CI keeps
// only dist/), where webpack wrapped it in JSON.parse('...').
const accountDist = process.env.ACCOUNT_DIST || join(here, '..', '.cache/WebClients/applications/account/dist');
const loadArabic = (): Record<string, Record<string, string[]>> => {
    const json = join(accountDist, '..', 'locales', 'ar_SA.json');
    if (existsSync(json)) {
        return JSON.parse(readFileSync(json, 'utf8')).contexts;
    }
    const chunk = join(accountDist, 'assets', 'static', 'locales', 'ar_SA.chunk.js');
    const literal = existsSync(chunk) ? readFileSync(chunk, 'utf8').match(/JSON\.parse\(('(?:[^'\\]|\\.)*')\)/)?.[1] : undefined;
    return literal ? JSON.parse(runInNewContext(literal)).contexts : {};
};
const arabic = loadArabic();
const ar = (context: string, msgid: string) => arabic[context]?.[msgid]?.[0] ?? msgid;

const run = Date.now().toString(36);
const fileName = `contract-${run}.txt`;
const fileBody = Buffer.from(`signed contract ${run}\n${'0123456789abcdef'.repeat(512)}\n`);
const bobNewPassword = `bob-new-${run}-${Math.random().toString(36).slice(2)}`;

test.describe.configure({ mode: 'serial' });
test.skip(!admin || !password || !bob || !carol, 'set E2E_USERNAME, E2E_PASSWORD, E2E_RECOVERY_MEMBER and E2E_TOTP_MEMBER (ci-run.sh account-recovery)');

let browser: Browser;
const contexts: BrowserContext[] = [];
const recorder = new ApiRecorder();
const failures: string[] = [];

const newPage = async () => {
    const ctx = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    contexts.push(ctx);
    const p = await ctx.newPage();
    recorder.watch(p);
    p.on('response', (r) => {
        if (r.status() >= 500 && new URL(r.url()).pathname.startsWith('/api/')) {
            failures.push(`${r.request().method()} ${new URL(r.url()).pathname} ${r.status()}`);
        }
    });
    await handleOnboarding(p);
    return p;
};

const shot = (p: Page, name: string) => p.screenshot({ path: join(shotsDir, `${name}.png`), fullPage: true }).catch(() => {});

type Authenticator = ReturnType<typeof authenticator>;

/** Username, password and, when the account asks for one, the code from the authenticator app. */
const fillSignIn = async (page: Page, user: string, pass: string, app?: Authenticator) => {
    await page.locator('#username').fill(user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(pass);
    await page.keyboard.press('Enter');
    if (app) {
        await page.locator('#totp').fill(await app.next());
        await page.keyboard.press('Enter');
    }
};

const signInAccount = async (page: Page, user: string, pass: string, app?: Authenticator) => {
    await page.goto(`${accountURL}/login`);
    await fillSignIn(page, user, pass, app);
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
};

const signInDrive = async (page: Page, user: string, pass: string, app?: Authenticator) => {
    await page.goto(`${driveURL}/login`);
    await fillSignIn(page, user, pass, app);
    await expect(page.getByText(/^(My files|All files)$/).first()).toBeVisible({ timeout: 60_000 });
};

/**
 * The Account app's password prompt before a sensitive change, if it shows: a password given a
 * few minutes before still counts, and then the app asks for nothing.
 */
const confirmPassword = async (page: Page, pass: string, app?: Authenticator) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const field = prompt.getByPlaceholder('Password');
    if (!(await field.waitFor({ timeout: 6000 }).then(() => true, () => false))) {
        return;
    }
    await field.fill(pass);
    await prompt.getByRole('button', { name: /^(Authenticate|Continue)$/ }).click();
    if (app) {
        const code = page.getByRole('dialog').locator('#totp');
        await code.fill(await app.next());
        await page
            .getByRole('dialog')
            .getByRole('button', { name: /^(Authenticate|Continue|Submit)$/ })
            .click({ timeout: 2000 })
            .catch(() => {});
    }
    await expect(prompt).toBeHidden({ timeout: 30_000 });
};

/** Account > Account and password: turns on an authenticator app; returns it and its recovery codes. */
const enableAuthenticator = async (page: Page, pass: string) => {
    await page.goto(`${accountURL}/u/0/drive/account-password`);
    await page.locator('label[for=twoFactorToggle]').first().click();
    await confirmPassword(page, pass);
    const dialog = page.getByRole('dialog').filter({ hasText: 'Set up authenticator app' });
    await dialog.getByTestId('totp:manual-button').click();
    const secret = (await dialog.getByTestId('totp:secret-key').innerText()).replace(/\s/g, '');
    expect(secret).toMatch(/^[A-Z2-7]{16,}$/);
    const app = authenticator(secret);
    await dialog.getByRole('button', { name: 'Next' }).click();
    await dialog.locator('#totp').fill(await app.next());
    await dialog.getByRole('button', { name: 'Submit' }).click();
    await expect(dialog.getByTestId('totp:recovery-code').first()).toBeVisible({ timeout: 30_000 });
    const codes = (await dialog.getByTestId('totp:recovery-code').allInnerTexts()).map((t) => t.trim());
    expect(codes.length).toBeGreaterThanOrEqual(8);
    await dialog.getByRole('button', { name: 'Close', exact: true }).last().click();
    await expect(page.locator('#twoFactorToggle')).toBeChecked({ timeout: 30_000 });
    return { app, codes };
};

/** Account > Recovery > Recovery phrase: makes a new phrase (replacing the one there is) and returns it. */
const createPhrase = async (page: Page, pass: string, app?: Authenticator) => {
    await page.goto(`${accountURL}/u/0/drive/recovery/phrase`);
    await page.getByRole('button', { name: /^(Create recovery phrase|Generate new recovery phrase)$/ }).click();
    await page
        .getByRole('dialog')
        .filter({ hasText: 'Deactivate current phrase?' })
        .getByRole('button', { name: 'Continue', exact: true })
        .click({ timeout: 3000 })
        .catch(() => {});
    const dialog = page.getByRole('dialog').filter({ hasText: 'Download your recovery phrase' });
    // Where the browser can save the PDF kit, the dialog offers it first, and the phrase as
    // text behind "Or copy recovery phrase as text" (as in org-admin.spec.ts).
    const toText = dialog.getByTestId('switch-to-copy');
    await expect(dialog.getByTestId('copy-recovery-phrase').or(toText).first()).toBeVisible({ timeout: 30_000 });
    if (await toText.isVisible()) {
        await toText.click();
    }
    await dialog.getByTestId('copy-recovery-phrase').click();
    await confirmPassword(page, pass, app);
    const shown = dialog.getByTestId('account:recovery:generatedRecoveryPhrase');
    await expect(shown).toBeVisible({ timeout: 30_000 });
    const phrase = (await shown.innerText()).trim().replace(/\s+/g, ' ');
    expect(phrase.split(' ')).toHaveLength(12);
    await dialog.getByRole('button', { name: 'Done', exact: true }).click();
    await expect(dialog).toBeHidden();
    return phrase;
};

/** The sign-in page's "Trouble signing in?" > "Forgot password?", then the username. */
const forgotPassword = async (page: Page, user: string, locale = '') => {
    await page.goto(`${accountURL}${locale ? `/${locale}` : ''}/login`);
    await page.getByRole('button', { name: ar('Link', 'Trouble signing in?') }).or(page.getByRole('button', { name: 'Trouble signing in?' })).click();
    await page.getByRole('link', { name: ar('Link', 'Forgot password?') }).or(page.getByRole('link', { name: 'Forgot password?' })).click();
    await expect(page).toHaveURL(/\/reset-password/);
    await page.locator('#username').fill(user);
    await page.keyboard.press('Enter');
};

const phraseField = (page: Page) => page.locator('textarea').first();

/** True once the page has been sent back to a sign-in form. */
const isSignedOut = async (page: Page, url: string) => {
    await page.goto(url);
    return page
        .locator('#username')
        .waitFor({ timeout: 30_000 })
        .then(() => true, () => false);
};

let bobDrive: Page;
let bobApp: Authenticator;
let phrase = '';
let outdatedPhrase = '';
let carolApp: Authenticator;
let carolCodes: string[] = [];

test.beforeAll(async ({ browser: b }) => {
    browser = b;
    mkdirSync(shotsDir, { recursive: true });
});

test.beforeEach(() => {
    recorder.reset();
    failures.length = 0;
});

test.afterEach(async ({}, testInfo) => {
    await recorder.attach(testInfo);
    expect(failures, 'no 5xx from the server').toEqual([]);
});

test.afterAll(async () => {
    for (const c of contexts) {
        await c.close().catch(() => {});
    }
});

test('1. a member turns on an authenticator app, saves a recovery phrase and uploads a file', async () => {
    test.setTimeout(240_000);
    const account = await newPage();
    await signInAccount(account, bob, password);
    bobApp = (await enableAuthenticator(account, password)).app;
    // A first phrase, then a new one: the first is step 6's outdated phrase.
    outdatedPhrase = await createPhrase(account, password, bobApp);
    phrase = await createPhrase(account, password, bobApp);
    expect(phrase).not.toBe(outdatedPhrase);
    await account.goto(`${accountURL}/u/0/drive/recovery`);
    await expect(account.getByRole('link', { name: /Recovery phrase\s*On/ })).toBeVisible({ timeout: 30_000 });
    await shot(account, '01-recovery-phrase-on');

    // On another device, Drive: he signs in with a code and uploads a file.
    bobDrive = await newPage();
    await signInDrive(bobDrive, bob, password, bobApp);
    const [chooser] = await Promise.all([bobDrive.waitForEvent('filechooser'), bobDrive.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: fileBody });
    await expect(row(bobDrive, fileName)).toBeVisible({ timeout: 60_000 });
});

test('2. the member forgot the password and lost the phone: the recovery phrase resets it and the files still open', async () => {
    test.setTimeout(240_000);
    const page = await newPage();
    await forgotPassword(page, bob);
    await expect(page.getByText('Enter the 12-word recovery phrase associated with your account.')).toBeVisible({ timeout: 30_000 });
    await phraseField(page).fill(phrase);
    await page.getByRole('button', { name: 'Reset password', exact: true }).click();
    // What the reset does, before it does it.
    await expect(page.getByText('This will sign you out of any active sessions and disable 2-factor authentication.')).toBeVisible({ timeout: 30_000 });
    await expect(page.getByText('Data recoverable with recovery phrase')).toBeVisible();
    await shot(page, '02-reset-confirm');
    await page.getByRole('button', { name: 'Continue', exact: true }).click();
    await page.getByLabel('New password', { exact: true }).fill(bobNewPassword);
    await page.getByLabel('Confirm password', { exact: true }).fill(bobNewPassword);
    const reset = page.waitForResponse((r) => r.url().includes('/core/v4/settings/mnemonic/reset') && r.request().method() === 'POST');
    await page.getByRole('button', { name: 'Continue', exact: true }).click();
    expect((await reset).status()).toBe(200);
    // Signed in with the new password, in the apps.
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
    await shot(page, '02-signed-in-after-reset');
    // A phrase sign-in that kept refreshing a session the server did not know (fixed): the
    // reset finishes in a handful of calls.
    expect(recorder.find('GET', '/core/v4/settings/mnemonic/reset').length).toBeLessThan(5);

    // The Drive he left open on the other device is signed out.
    expect(await isSignedOut(bobDrive, `${driveURL}/`)).toBe(true);

    // The old password is refused.
    const fresh = await newPage();
    await fresh.goto(`${driveURL}/login`);
    const refused = fresh.waitForResponse((r) => /\/api\/(core|auth)\/v4\/auth$/.test(new URL(r.url()).pathname));
    await fillSignIn(fresh, bob, password);
    expect((await refused).status()).toBeGreaterThanOrEqual(400);

    // The new one signs in with no code, and the file decrypts with the keys he had.
    const drive = await newPage();
    await signInDrive(drive, bob, bobNewPassword);
    // A plain click opens the row; its checkbox selects it (helpers.ts, selectOnly).
    await selectOnly(row(drive, fileName));
    const download = await readDownload(drive, () => drive.getByTestId('toolbar-download').click());
    expect(download.name).toBe(fileName);
    expect(readFileSync(download.path!).equals(fileBody)).toBe(true);
    const account = await newPage();
    await signInAccount(account, bob, bobNewPassword);
    await account.goto(`${accountURL}/u/0/drive/account-password`);
    await expect(account.locator('#twoFactorToggle')).not.toBeChecked({ timeout: 30_000 });
});

test('3. the member downloads the recovery file the Account app offers', async () => {
    const page = await newPage();
    await signInAccount(page, bob, bobNewPassword);
    await page.goto(`${accountURL}/u/0/drive/recovery/backup-file`);
    await expect(page.getByText('Your recovery file', { exact: true })).toBeVisible({ timeout: 30_000 });
    await shot(page, '03-recovery-file');
    const file = await readDownload(page, () => page.getByRole('button', { name: 'Download', exact: true }).click());
    expect(file.name).toMatch(/\.asc$/);
    expect(readFileSync(file.path!, 'utf8')).toContain('-----BEGIN PGP MESSAGE-----');
    // The server keeps the file's secret, signed by the account key, so the app knows it is saved.
    await page.goto(`${accountURL}/u/0/drive/recovery`);
    await expect(page.getByRole('link', { name: /Recovery file\s*(Downloaded|Saved|On)/ })).toBeVisible({ timeout: 30_000 });
});

test('4. a member who lost the phone signs in with a recovery code, which works only once', async () => {
    test.setTimeout(240_000);
    const account = await newPage();
    await signInAccount(account, carol, password);
    ({ app: carolApp, codes: carolCodes } = await enableAuthenticator(account, password));

    const useCode = async (code: string) => {
        const page = await newPage();
        await page.goto(`${accountURL}/login`);
        await fillSignIn(page, carol, password);
        await page.getByRole('button', { name: /I don.t have my 2FA device/ }).click();
        await expect(page.getByText('Use backup recovery code').first()).toBeVisible({ timeout: 30_000 });
        await page.locator('input:visible').first().fill(code);
        const answer = page.waitForResponse((r) => /\/api\/(core|auth)\/v4\/(auth\/)?2fa$/.test(new URL(r.url()).pathname));
        await page.getByRole('button', { name: 'Authenticate', exact: true }).click();
        return { page, status: (await answer).status() };
    };

    const first = await useCode(carolCodes[0]);
    expect(first.status).toBe(200);
    await first.page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });

    const again = await useCode(carolCodes[0]);
    expect(again.status).toBeGreaterThanOrEqual(400);
    await expect(again.page).not.toHaveURL(/\/u\/\d|\/apps/);
    await shot(again.page, '04-recovery-code-used-twice');

    const another = await useCode(carolCodes[1]);
    expect(another.status).toBe(200);
});

test('5. a member with no recovery phrase who forgot the password is told it cannot be reset, and the admin cannot reset it either', async () => {
    test.setTimeout(240_000);
    const page = await newPage();
    await forgotPassword(page, carol);
    // With no phrase, the one way left is a browser where she is still signed in (a signed-in
    // reset, after a grace period). She has none: the app says it cannot recover the account,
    // rather than sending a code that never comes.
    // The product name is the build's BRAND_NAME (FSS in CI, web/scripts/fss-parts.mjs; Proton unpatched).
    await expect(page.getByText(/^Are you already signed in to .+ in a browser\?$/)).toBeVisible({ timeout: 30_000 });
    await page.getByRole('button', { name: 'No', exact: true }).click();
    await expect(page.getByText('Couldn’t recover your account')).toBeVisible({ timeout: 30_000 });
    await shot(page, '05-no-recovery-method');

    // Her administrator cannot set a new password for an account whose keys only she holds.
    const admins = await newPage();
    await handleOrgSetup(admins, password);
    await signInAccount(admins, admin, password);
    const carolRow = admins.getByRole('row').filter({ hasText: `${carol}@` });
    // Setting up the organization (the first time the admin opens the app) ends on the dashboard.
    await expect(async () => {
        if (!(await carolRow.isVisible())) {
            await admins.goto(`${accountURL}/u/0/drive/users-addresses`);
        }
        await expect(carolRow).toBeVisible({ timeout: 15_000 });
    }).toPass({ timeout: 120_000 });
    await carolRow.getByRole('button', { name: /actions/i }).click();
    await shot(admins, '05-admin-member-actions');
    await expect(admins.getByRole('button', { name: /^Change password$/ })).toHaveCount(0);
});

test('6. in Arabic, a member who types an outdated recovery phrase is refused, and after ten tries is locked out of phrase sign-in but not the password', async () => {
    test.setTimeout(300_000);
    test.skip(!Object.keys(arabic).length, `no Arabic translation in ${accountDist}`);
    const page = await newPage();
    await forgotPassword(page, bob, 'ar');
    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
    await expect(page.getByRole('heading', { name: ar('Title', 'Verify it’s you') })).toBeVisible({ timeout: 30_000 });
    const submit = page.getByRole('button', { name: ar('Action', 'Reset password'), exact: true });
    const attempt = async (words: string) => {
        await phraseField(page).fill(words);
        const answer = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/auth/v4/mnemonic'));
        await submit.click();
        return (await answer).json() as Promise<{ Code: number; Error?: string }>;
    };
    // The phrase he wrote down first, before he made a new one.
    const first = await attempt(outdatedPhrase);
    expect(first.Code).toBe(8002);
    // The app shows the server's message in a notification. The server has no Arabic, so it
    // is the English one ("Incorrect recovery phrase. Please try again").
    await expect(page.getByText(first.Error || 'Incorrect recovery phrase').first()).toBeVisible({ timeout: 30_000 });
    await shot(page, '06-wrong-phrase-ar');
    // NIST SP 800-63B 5.2.2: a limit on failed attempts. The server allows ten per account and
    // address in 15 minutes (100 per account from everywhere).
    for (let i = 2; i <= 10; i++) {
        expect((await attempt(outdatedPhrase)).Code).toBe(8002);
    }
    const locked = await attempt(phrase);
    expect(locked.Code).toBe(2028);
    await expect(page.getByText(locked.Error || 'Too many').first()).toBeVisible({ timeout: 30_000 });
    await shot(page, '06-locked-ar');

    // The password is counted apart: he still signs in.
    const drive = await newPage();
    await signInDrive(drive, bob, bobNewPassword);
});
