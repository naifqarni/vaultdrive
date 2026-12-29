import { type Locator, type Page, type Response, type TestInfo, expect } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

export interface ApiCall {
    method: string;
    path: string;
    status: number;
}

// Proton ids are long base64url strings; collapse them so calls group by endpoint.
const normalizePath = (pathname: string) =>
    pathname
        .replace(/^\/(internal-)?api/, '')
        .split('/')
        .map((segment) => (/^[A-Za-z0-9_\-=]{16,}$/.test(segment) || /^\d+$/.test(segment) ? '{id}' : segment))
        .join('/');

/** Records every API call a page makes, so the report can list what each flow exercised. */
export class ApiRecorder {
    private calls: ApiCall[] = [];

    watch(page: Page) {
        page.on('response', (response: Response) => {
            const url = new URL(response.url());
            if (!/^\/(internal-)?api(\/|$)/.test(url.pathname)) {
                return;
            }
            this.calls.push({
                method: response.request().method(),
                path: normalizePath(url.pathname),
                status: response.status(),
            });
        });
    }

    reset() {
        this.calls = [];
    }

    /** The calls with this method whose path contains part. */
    find(method: string, part: string): ApiCall[] {
        return this.calls.filter((c) => c.method === method && c.path.includes(part));
    }

    async attach(testInfo: TestInfo) {
        const unique = new Map<string, ApiCall & { count: number }>();
        for (const call of this.calls) {
            const key = `${call.method} ${call.path} ${call.status}`;
            const entry = unique.get(key);
            if (entry) {
                entry.count++;
            } else {
                unique.set(key, { ...call, count: 1 });
            }
        }
        await testInfo.attach('api-calls', {
            body: JSON.stringify([...unique.values()]),
            contentType: 'application/json',
        });
    }
}

export const row = (page: Page, name: string): Locator =>
    page.getByTestId('drive-explorer-row').filter({ hasText: name });

// A plain click on a row opens it (web/scripts/ledger-drive.mjs, section 7); the checkbox selects.
// selectOnly leaves this row the only one selected, as a plain click used to.
export const selectOnly = async (item: Locator) => {
    const page = item.page();
    await expect(item).toBeVisible();
    const box = (r: Locator) => r.locator('label:has(input[type="checkbox"])').first();
    const target = await item.getAttribute('data-drive-explorer-item-uid');
    const checked = page
        .getByTestId('drive-explorer-row')
        .filter({ has: page.locator('input[type="checkbox"]:checked') });
    for (let i = (await checked.count()) - 1; i >= 0; i--) {
        const r = checked.nth(i);
        if ((await r.getAttribute('data-drive-explorer-item-uid')) !== target) {
            await box(r).click();
        }
    }
    if (!(await item.locator('input[type="checkbox"]').first().isChecked())) {
        await box(item).click();
    }
};

export const selectItem = async (page: Page, name: string) => {
    await selectOnly(row(page, name));
};

export const openFolder = async (page: Page, name: string) => {
    const item = row(page, name);
    await expect(item).toBeVisible();
    const before = page.url();
    // One click opens (web/scripts/ledger-drive.mjs, section 7): on the row's name side, since its
    // middle and end hold the sharing and action buttons. (A double click's second click can land
    // on a row of the folder it just opened.)
    const box = await item.first().boundingBox();
    await item.first().click(box ? { position: { x: Math.round(box.width * 0.25), y: Math.round(box.height / 2) } } : {});
    // The address names the folder. (Waiting for the row to go is not enough: row() matches
    // any text in a row, so a child row's "Today" still matches a folder named "a".)
    await expect(page).not.toHaveURL(before);
};

// The welcome dialog's buttons that step through it without installing or inviting anyone, in
// English and in the other languages the specs switch to (the build's own translations: Escape
// closes the dialog without marking it seen, so it comes back on the next load).
const onboardingSteps = ['Get started', 'Next', 'Select theme', 'Skip', 'Install later', 'Continue', 'Done', 'Close', 'Maybe later', 'Not now'];
let onboardingPattern: RegExp | undefined;
const onboardingButtons = () => {
    if (!onboardingPattern) {
        const here = dirname(fileURLToPath(import.meta.url));
        const dist = process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist');
        const labels = new Set(onboardingSteps);
        for (const locale of ['ar_SA']) {
            const file = join(dist, '..', 'locales', `${locale}.json`);
            if (!existsSync(file)) {
                continue;
            }
            const contexts: Record<string, Record<string, string[]>> = JSON.parse(readFileSync(file, 'utf8')).contexts ?? {};
            for (const msgid of onboardingSteps) {
                for (const ctx of ['Onboarding Action', 'Action']) {
                    const t = contexts[ctx]?.[msgid]?.[0];
                    if (t) {
                        labels.add(t);
                    }
                }
            }
        }
        const quoted = [...labels].map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
        onboardingPattern = new RegExp(`^(${quoted.join('|')})$`, 'i');
    }
    return onboardingPattern;
};

/**
 * New accounts get a welcome dialog (several steps) over the file list. Playwright calls this
 * handler whenever the dialog shows up in front of an action, and it steps through to the end
 * without installing anything.
 */
export const handleOnboarding = async (page: Page, { keepNextcloudPrompt = false } = {}) => {
    // With a Nextcloud server configured, a new account is asked whether to move its files
    // (web/nextcloud): flows other than that one answer "Not now".
    if (!keepNextcloudPrompt) {
        const nextcloud = page.getByTestId('nextcloud-prompt');
        await page.addLocatorHandler(nextcloud, async () => {
            // "Not now" (or "Later", when it offers to finish a move) is the footer's one button
            // without a test id. Found that way, not by its English name, it works in Arabic too.
            // (Escape is no good: it goes to whichever dialog or preview is on top.)
            await nextcloud.locator('.modal-two-footer button:not([data-testid])').first().click();
        });
    }
    // The guided first use (web/first-use) in place of Proton's dialog: its first step has
    // "Skip the tour", which marks it seen.
    const firstUse = page.getByTestId('vd-first-use');
    const skipFirstUse = async () => {
        const skip = firstUse.getByTestId('vd-first-use-skip');
        if (await skip.isVisible().catch(() => false)) {
            await skip.click();
        } else {
            await page.keyboard.press('Escape');
        }
        await firstUse.waitFor({ state: 'hidden', timeout: 10_000 }).catch(() => {});
    };
    // An organization's admin who has not made its key yet is reminded in Drive
    // (web/org-setup); Drive's flows put it off. A new admin gets the first use too, and its
    // dialog opens over this one: skip it first, or it takes the click on "Later".
    const orgSetup = page.getByTestId('vd-org-setup-notice:later');
    // (The first use can also open just after the check, so a click that it takes is tried again.)
    await page.addLocatorHandler(orgSetup, async () => {
        for (let i = 0; i < 5; i++) {
            if (await firstUse.isVisible().catch(() => false)) {
                await skipFirstUse();
            }
            if (await orgSetup.click({ timeout: 5_000 }).then(() => true, () => false)) {
                return;
            }
        }
        await orgSetup.click();
    });
    await page.addLocatorHandler(firstUse, skipFirstUse);
    const modal = page.getByTestId('drive-onboarding-v2');
    const steps = onboardingButtons();
    await page.addLocatorHandler(modal, async () => {
        for (let i = 0; i < 10 && (await modal.isVisible().catch(() => false)); i++) {
            const button = modal.getByRole('button', { name: steps }).last();
            if (await button.isVisible().catch(() => false)) {
                await button.click();
            } else {
                await page.keyboard.press('Escape');
            }
            await page.waitForTimeout(300);
        }
        if (!(await modal.isVisible().catch(() => false))) {
            return;
        }
        // Still there after its last step. Proton's dialogs leave the page only when their closing
        // animation ends, and a window that is not in front may not play it: bring it forward.
        await page.bringToFront();
        if (await modal.waitFor({ state: 'hidden', timeout: 10_000 }).then(() => true, () => false)) {
            return;
        }
        // Say what it shows, so the CI log has it, then load the page again: it was marked seen
        // when its last step was pressed, so it does not come back.
        const text = (await modal.innerText().catch(() => '')).replace(/\s+/g, ' ').slice(0, 300);
        console.warn(`welcome dialog still shown after its last step on ${page.url()}: ${text}`);
        await page.reload();
    });
};

/**
 * Sign-up's last step asks for a recovery email (and a phone where text-message reset is on) now that it
 * makes no recovery phrase (web/scripts/pqc-default.mjs): the flows put it off, as a person may,
 * with "Maybe later" and the warning's "Confirm".
 */
export const skipRecoveryMethod = async (page: Page) => {
    // "Add a recovery email", or "Set up a recovery method" where text-message reset is on
    // (web/scripts/ledger-auth.mjs).
    const step = page.getByRole('heading', { name: /^(Add a recovery email|Set up a recovery method)$/ });
    await expect(step).toBeVisible({ timeout: 60_000 });
    await page.getByRole('button', { name: 'Maybe later', exact: true }).click();
    const warning = page.getByRole('dialog').filter({ hasText: /Continue without one\?|Proceed without recovery method\?/ });
    await warning.getByRole('button', { name: 'Confirm', exact: true }).click();
    await expect(step).toBeHidden({ timeout: 30_000 });
};

/**
 * Permanently deletes the named items from the root of My files: moves each to the trash,
 * then deletes only those items from the trash (never "Empty trash", which would take the
 * account owner's own trashed files too). Names must match exactly.
 */
export const deleteForever = async (page: Page, names: string[]) => {
    const exact = (name: string) =>
        page.getByTestId('drive-explorer-row').filter({ has: page.getByText(name, { exact: true }) });
    // The list loads after navigation; wait until one of the items shows up (or give up:
    // none of them is there).
    const waitForAny = () =>
        names
            .map(exact)
            .reduce((a, b) => a.or(b))
            .first()
            .waitFor({ timeout: 15_000 })
            .catch(() => {});

    // Close whatever a failed flow left open (a modal blocks the navigation).
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
    await page.goto('/');
    await waitForAny();
    for (const name of names) {
        const item = exact(name);
        if (!(await item.count())) {
            continue;
        }
        await selectOnly(item.first());
        await page.getByTestId('toolbar-trash').click();
        await expect(item).toHaveCount(0);
    }

    await page.goto('/trash');
    await waitForAny();
    for (const name of names) {
        const item = exact(name);
        if (!(await item.count())) {
            continue;
        }
        await item.first().click();
        await page.getByTestId('toolbar-delete').click();
        await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently', exact: true }).click();
        await expect(item).toHaveCount(0);
    }
};

export const readDownload = async (page: Page, trigger: () => Promise<void>) => {
    const [download] = await Promise.all([page.waitForEvent('download'), trigger()]);
    const path = await download.path();
    return { name: download.suggestedFilename(), path };
};

/**
 * A mail sink on 127.0.0.1:port: just enough SMTP to take the server's messages. waitFor
 * returns the newest message to an address, waiting up to 30 seconds for one.
 */
export const startMailSink = async (port: number) => {
    const { createServer } = await import('node:net');
    const messages: string[] = [];
    const server = createServer((sock) => {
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
                    messages.push(buf.slice(0, end));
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
    await new Promise<void>((resolve, reject) => {
        server.once('error', reject);
        server.listen(port, '127.0.0.1', () => resolve());
    });
    const waitFor = async (to: string) => {
        for (let i = 0; i < 60; i++) {
            const found = [...messages].reverse().find((m) => m.toLowerCase().includes(to.toLowerCase()));
            if (found) {
                return found;
            }
            await new Promise((r) => setTimeout(r, 500));
        }
        throw new Error(`no email to ${to}`);
    };
    return { messages, waitFor, close: () => server.close() };
};

/**
 * In the Account app, an organization's admin whose organization has a name and no key yet
 * must set it up first (web/org-setup). For flows that are about something else: when the
 * prompt shows, go through it as the admin would (the password, then Proton's setup dialog,
 * with the organization's name filled in).
 */
export const handleOrgSetup = async (page: Page, password: string) => {
    const start = page.getByTestId('vd-org-setup:start');
    await page.addLocatorHandler(start, async () => {
        await start.click();
        const auth = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
        const button = auth.getByRole('button', { name: 'Authenticate' });
        if (await button.waitFor({ timeout: 10_000 }).then(() => true, () => false)) {
            await auth.getByPlaceholder('Password').fill(password);
            await button.click();
        }
        await page.getByRole('dialog').getByRole('button', { name: 'Submit' }).click();
        await page.getByText('Organization activated').first().waitFor({ timeout: 30_000 });
    });
};

// ---- An authenticator app: TOTP codes (RFC 6238: SHA-1, 30-second steps, 6 digits) ----

const base32Decode = (s: string) => {
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
    let bits = '';
    for (const ch of s.replace(/=+$/, '').toUpperCase().replace(/\s/g, '')) {
        const v = alphabet.indexOf(ch);
        if (v < 0) {
            throw new Error(`not base32: ${ch}`);
        }
        bits += v.toString(2).padStart(5, '0');
    }
    const out: number[] = [];
    for (let i = 0; i + 8 <= bits.length; i += 8) {
        out.push(parseInt(bits.slice(i, i + 8), 2));
    }
    return Buffer.from(out);
};

export const totpAt = async (secret: string, step: number) => {
    const { createHmac } = await import('node:crypto');
    const counter = Buffer.alloc(8);
    counter.writeBigUInt64BE(BigInt(step));
    const mac = createHmac('sha1', base32Decode(secret)).update(counter).digest();
    const offset = mac[mac.length - 1] & 0xf;
    return ((mac.readUInt32BE(offset) & 0x7fffffff) % 1_000_000).toString().padStart(6, '0');
};

/**
 * An authenticator app for one secret. The server takes each step's code once, so next() gives
 * the code of the first step after the last one used, which the server accepts up to one step
 * ahead of now, and waits when even that one is used.
 */
export const authenticator = (secret: string) => {
    let lastStep = 0;
    return {
        next: async () => {
            for (;;) {
                const now = Math.floor(Date.now() / 1000 / 30);
                const step = Math.max(now, lastStep + 1);
                if (step <= now + 1 && (step === now || Date.now() / 1000 - now * 30 < 25)) {
                    lastStep = step;
                    return totpAt(secret, step);
                }
                await new Promise((r) => setTimeout(r, 1000));
            }
        },
    };
};

/**
 * After the Account app's sign-in form is sent: waits until the sign-in has landed and stays put.
 * The shipped build sends a sign-in on to Drive (web/scripts/minimal.mjs, "sign-in goes to
 * Drive, not the app list"), through redirects: Drive without a session asks account/authorize,
 * which hands it a forked session at drive/login#selector=..., and Drive opens /u/<n>/. Going to
 * another page while those are under way is "interrupted by another navigation", or lands on a
 * page that one of them then replaces. Settled is a page on /u/<n> or /apps whose address has not
 * changed once the network is quiet.
 */
export const signedIn = async (page: Page, timeout = 60_000) => {
    const deadline = Date.now() + timeout;
    const landed = (u: URL) => /^\/(u\/\d+|apps)(\/|$)/.test(u.pathname) && !u.hash.includes('selector=');
    for (;;) {
        const left = Math.max(1_000, deadline - Date.now());
        await page.waitForURL(landed, { timeout: left });
        const at = page.url();
        await page.waitForLoadState('networkidle', { timeout: Math.min(15_000, left) }).catch(() => {});
        await page.waitForTimeout(1_500);
        if (page.url() === at && landed(new URL(at))) {
            return;
        }
        if (Date.now() > deadline) {
            throw new Error(`signedIn: still moving after ${timeout} ms (last at ${page.url()})`);
        }
    }
};

/**
 * Runs one SQL statement on the test server's database, for the specs that set up what only an
 * email or a long flow would otherwise make. target is the server's postgres:// address on
 * this machine (scripts/ci-run.sh, E2E_SQL_DB): a database elsewhere is refused. ? marks the
 * parameters. Returns the first column of the first row, or '' when there is none. The password
 * goes to psql in its environment, so it is in no error message or process list.
 */
export const sqlRun = (target: string, sql: string, params: (string | number | Buffer)[] = []): string => {
    let url: URL;
    try {
        url = new URL(target);
    } catch {
        throw new Error('sqlRun: no database (E2E_SQL_DB, a postgres:// address)');
    }
    if (!/^postgres(ql)?:$/.test(url.protocol) || !['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname)) {
        throw new Error('sqlRun: E2E_SQL_DB must be a postgres:// address on 127.0.0.1 or localhost');
    }
    const env = { ...process.env, PGPASSWORD: decodeURIComponent(url.password) };
    url.password = '';
    const lit = (v: string | number | Buffer) =>
        Buffer.isBuffer(v) ? `'\\x${v.toString('hex')}'::bytea` : typeof v === 'number' ? String(v) : `'${v.replace(/'/g, "''")}'`;
    let i = 0;
    const q = sql.replace(/\?/g, () => lit(params[i++]));
    try {
        return execFileSync('psql', ['-X', '-q', '-At', '-v', 'ON_ERROR_STOP=1', '-d', url.toString(), '-c', q], { encoding: 'utf8', env }).trim().split('\n')[0] ?? '';
    } catch (e) {
        const err = e as { stderr?: string };
        throw new Error(`sqlRun failed: ${String(err.stderr ?? '').trim()}`);
    }
};
