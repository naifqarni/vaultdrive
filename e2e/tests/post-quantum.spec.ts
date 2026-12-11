/**
 * Post-quantum keys (docs/crypto.md, section 10), end to end:
 *  - a new account's first Drive sign-in gives it post-quantum keys without any prompt
 *    (web/scripts/pqc-default.mjs): SupportPgpV6Keys, a v6 user key, the address key tokens
 *    re-encrypted to it and a v6 address key, listed first next to the v4 one;
 *  - the Account app's Encryption and keys page says post-quantum protection is on;
 *  - Drive creates a folder, uploads a file and downloads it intact.
 *
 *  - every key Drive makes on the way (share, folder and file keys) is a v6 key of the server's
 *    crypto profile (docs/crypto-cnsa.md): E2E_CRYPTO_PROFILE, standard (default) or cnsa, must
 *    match the server's VAULTDRIVE_CRYPTO_PROFILE.
 *
 * It needs an account without post-quantum keys: E2E_PQ_USERNAME and E2E_PQ_PASSWORD, a fresh
 * user (scripts/pq-user.sh makes one). Without them it is skipped.
 * Screenshots: results/post-quantum-*.png. The Account app part needs E2E_BUILD_ACCOUNT=1.
 */
import { type Page, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

import { ApiRecorder, handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

const username = process.env.E2E_PQ_USERNAME || '';
const password = process.env.E2E_PQ_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;

const profile = process.env.E2E_CRYPTO_PROFILE || 'standard';
// The primary (signing) key algorithm of each profile: ML-DSA-65 + Ed25519, or ML-DSA-87 + P-521.
const signingAlgorithm = profile === 'cnsa' ? 42 : 30;

const run = Date.now().toString(36);
const folderName = `e2e-pq-${run}`;
const fileName = `pq-${run}.txt`;
const fileContent = `post-quantum ${run}\n`.repeat(2000);

test.describe.configure({ mode: 'serial' });

/** The OpenPGP version of the first key in an armored key block. */
const armoredKeyVersion = (armored: string): number => {
    const body = armored
        .split('\n')
        .filter((line) => line && !line.startsWith('-----') && !line.startsWith('=') && !line.includes(':'))
        .join('');
    const data = Buffer.from(body, 'base64');
    // A new-format packet header: tag byte, then a 1, 2 or 5 byte length.
    const first = data[1];
    const lengthBytes = first < 192 ? 1 : first < 224 ? 2 : 5;
    return data[1 + lengthBytes];
};

/** The OpenPGP version and public key algorithm of the first key in an armored key block. */
const armoredKeyAlgorithm = (armored: string): { version: number; algorithm: number } => {
    const body = armored
        .split('\n')
        .filter((line) => line && !line.startsWith('-----') && !line.startsWith('=') && !line.includes(':'))
        .join('');
    const data = Buffer.from(body, 'base64');
    const first = data[1];
    const lengthBytes = first < 192 ? 1 : first < 224 ? 2 : 5;
    const at = 1 + lengthBytes;
    // Version, then a four-byte creation time, then the algorithm (v4 and v6 alike).
    return { version: data[at], algorithm: data[at + 5] };
};

/** Every armored private key in a JSON answer, by the name of the field that holds it. */
const privateKeysIn = (value: unknown, field = '', out: { field: string; armored: string }[] = []) => {
    if (typeof value === 'string') {
        if (value.includes('BEGIN PGP PRIVATE KEY BLOCK')) {
            out.push({ field, armored: value });
        }
    } else if (Array.isArray(value)) {
        value.forEach((v) => privateKeysIn(v, field, out));
    } else if (value && typeof value === 'object') {
        Object.entries(value).forEach(([k, v]) => privateKeysIn(v, k, out));
    }
    return out;
};

type MadeKey = { path: string; field: string; armored: string };

/** The keys Drive makes go up in the bodies of the calls that create volumes, shares, folders and files. */
const watchMadeKeys = (page: Page): MadeKey[] => {
    const made: MadeKey[] = [];
    page.on('request', (r) => {
        if (r.method() !== 'POST' || !r.url().includes('/drive/')) {
            return;
        }
        let body: unknown;
        try {
            body = r.postDataJSON();
        } catch {
            return; // not JSON
        }
        for (const key of privateKeysIn(body)) {
            made.push({ path: new URL(r.url()).pathname, ...key });
        }
    });
    return made;
};

const expectProfileKeys = (made: MadeKey[], wantField: string) => {
    const fields = new Set(made.map((k) => k.field));
    expect(fields.has(wantField), `keys sent: ${[...fields].join(', ')}`).toBe(true);
    for (const key of made) {
        expect(armoredKeyAlgorithm(key.armored), `${key.field} in ${key.path}`).toEqual({
            version: 6,
            algorithm: signingAlgorithm,
        });
    }
};

const signIn = async (page: Page, url: string) => {
    await page.goto(url);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
};

test.beforeEach(() => {
    test.skip(!username || !password, 'Set E2E_PQ_USERNAME and E2E_PQ_PASSWORD (a fresh user: scripts/pq-user.sh).');
});

test('Drive gives a new account post-quantum keys at its first sign-in', async ({ page }) => {
    const recorder = new ApiRecorder();
    recorder.watch(page);
    const madeKeys = watchMadeKeys(page);
    try {
        await handleOnboarding(page);
        // Every addresses answer; the last one is read once the upgrade's calls are done.
        const addressAnswers: Promise<any>[] = [];
        page.on('response', (r) => {
            if (r.url().includes('/core/v4/addresses') && r.request().method() === 'GET' && r.ok()) {
                addressAnswers.push(r.json().catch(() => undefined));
            }
        });
        await signIn(page, '/login');
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 90_000 });

        // No prompt: the server takes the first post-quantum keys right after a sign-in.
        for (const [method, path] of [
            ['PUT', '/core/v4/settings/flags'],
            ['POST', '/core/v4/keys/user'],
            ['PUT', '/core/v4/keys/tokens'],
            ['POST', '/core/v4/keys/address'],
        ]) {
            const calls = recorder.find(method, path);
            expect(calls.length, `${method} ${path} called`).toBeGreaterThan(0);
            expect(calls.every((c) => c.status === 200), `${method} ${path} answered 200`).toBe(true);
        }
        expect(recorder.find('PUT', '/core/v4/users/password')).toHaveLength(0);

        // The address has a v6 primary key, listed first, and keeps its v4 primary key.
        const answers = (await Promise.all(addressAnswers)).filter(Boolean);
        const keys = answers[answers.length - 1].Addresses[0].Keys as { Primary: number; PublicKey: string }[];
        expect(keys.map((k) => armoredKeyVersion(k.PublicKey))).toEqual([6, 4]);
        expect(keys.map((k) => k.Primary)).toEqual([1, 1]);
        expect(armoredKeyAlgorithm(keys[0].PublicKey).algorithm, `address key of the ${profile} profile`).toBe(
            signingAlgorithm
        );
        // The first volume's share and root folder keys are of the profile too.
        expectProfileKeys(madeKeys, 'ShareKey');
    } finally {
        await recorder.attach(test.info());
    }
});

test('the Account app shows post-quantum protection on', async ({ page }) => {
    await signIn(page, `${accountURL}/login`);
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
    await page.goto(`${accountURL}/u/0/mail/encryption-keys`);
    await expect(page.getByText('Support for post-quantum keys is enabled for your account.')).toBeVisible({ timeout: 60_000 });
    await expect(page.getByTestId('postQuantumResumeKeyGeneration')).toHaveCount(0);
    await page.screenshot({ path: 'results/post-quantum-settings.png' });
});

test('Drive works with post-quantum keys', async ({ page }) => {
    const recorder = new ApiRecorder();
    recorder.watch(page);
    const madeKeys = watchMadeKeys(page);
    try {
        await handleOnboarding(page);
        await signIn(page, '/login');
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 90_000 });

        await page.getByTestId('toolbar-new-folder').click();
        await page.getByTestId('input-new-folder-name').fill(folderName);
        await page.getByRole('button', { name: 'Create', exact: true }).click();
        await expect(row(page, folderName)).toBeVisible();
        await openFolder(page, folderName);

        const [chooser] = await Promise.all([
            page.waitForEvent('filechooser'),
            page.getByTestId('toolbar-upload-file').click(),
        ]);
        await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from(fileContent) });
        await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });

        await selectItem(page, fileName);
        const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
        expect(download.name).toBe(fileName);
        expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
        await page.screenshot({ path: 'results/post-quantum-drive.png' });

        // The new folder and file came with node keys of the server's profile.
        expectProfileKeys(madeKeys, 'NodeKey');
    } finally {
        await recorder.attach(test.info());
    }
});
