/**
 * Accessibility (WCAG 2.2 AA, which the Saudi DGA web accessibility rules build on), in the real
 * web apps, in English and in Arabic:
 *
 *   1. axe-core scans of the pages a customer uses: sign-in and sign-up (Account app), Drive's
 *      file list, an upload in progress, the share dialog, a public link opened logged out (also
 *      with its password prompt), the Account settings pages (password, two-factor
 *      authentication, recovery, organization users), Calendar's week view and event editor,
 *      and the Docs home.
 *   2. A keyboard-only journey, no mouse: sign in, the skip link, through the sidebar, make a
 *      folder, open it, upload through the file input, the row's menu, rename, the share dialog,
 *      a public link, copy it, Escape, and focus back where it was. Focus must always be on a
 *      visible element and never trapped.
 *   3. What a screen reader gets: landmarks, headings, named buttons, file rows announced with
 *      their name and type, upload progress in a live region, dialogs that are modal and named,
 *      and lang/dir in Arabic.
 *
 * Baseline: the spec fails on a serious or critical violation of a WCAG rule that
 * tests/fixtures/accessibility-baseline.json does not list for that page (a new one), and on
 * any break in the keyboard journey or the semantics checks. color-contrast is reported, never
 * failed: the interface is being redesigned. Everything axe finds goes to
 * results/accessibility.md (and .json, with every node); results/accessibility-baseline.json is
 * what the baseline would be now, to copy over once a page is fixed.
 *
 *   API_TARGET=http://127.0.0.1:8080 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/accessibility.spec.ts
 *
 * Needs the Account app (E2E_BUILD_ACCOUNT=1); Calendar is scanned when it is served. The
 * organization users page needs alice to be an organization's admin (ci-run.sh sets that up).
 */
import AxeBuilder from '@axe-core/playwright';
import { type Browser, type BrowserContext, type Locator, type Page, expect, test } from '@playwright/test';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { deleteForever, handleOnboarding, handleOrgSetup, row, selectOnly, signedIn } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const domain = 'vaultdrive.localhost';
const port = process.env.E2E_BASE_URL ? new URL(process.env.E2E_BASE_URL).port || '80' : process.env.PORT || '4173';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;
const accountURL = process.env.E2E_ACCOUNT_URL || hostUrl('account', '');

const here = dirname(fileURLToPath(import.meta.url));
const resultsDir = join(here, '..', 'results');
const shotsDir = join(resultsDir, 'accessibility');
const baselineFile = join(here, 'fixtures', 'accessibility-baseline.json');
const clientDist = process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist');
const arabicFile = join(clientDist, '..', 'locales', 'ar_SA.json');

const run = Date.now().toString(36);
const folderName = `a11y-${run}`;
const fileName = `report-${run}.txt`;
const lockedName = `locked-${run}.txt`;
const uploadName = `big-${run}.bin`;
const kbFolder = `kb-${run}`;
const kbFile = `kb-note-${run}.txt`;
const kbRenamed = `kb-renamed-${run}.txt`;
const linkPassword = `pw-${run}-secret`;

// The rules a customer's auditor checks: WCAG 2.0, 2.1 and 2.2, A and AA. best-practice rules
// (landmarks, one h1, regions) are reported too, but never fail the spec.
const wcagTags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22a', 'wcag22aa'];
const reportOnly = new Set(['color-contrast', 'color-contrast-enhanced']);

type Lang = 'en' | 'ar';

interface Finding {
    page: string;
    lang: Lang;
    url: string;
    rule: string;
    impact: string;
    wcag: boolean;
    help: string;
    helpUrl: string;
    nodes: { target: string; html: string; summary: string }[];
}
const findings: Finding[] = [];
const scanned: { page: string; lang: Lang; url: string; violations: number }[] = [];
const notes: string[] = []; // keyboard and semantics observations for the report
// Checks that fail the final test (recorded as they happen, so one finding does not stop the
// scans after it): lang/dir, dialogs, live regions, names.
const problems: string[] = [];
const check = (ok: boolean, what: string) => {
    if (!ok) {
        problems.push(what);
    }
};
const focusNotes = new Set<string>(); // elements focused with no visible focus style (for the redesign)
const kbNotes: string[] = []; // what the keyboard journey saw (results/accessibility-keyboard.md)

// pages: the axe rules each page is known to break; known: screen reader checks known to fail
// (the start of their message). Each entry says why in the file's notes.
const baselineData: { pages?: Record<string, string[]>; known?: string[] } = existsSync(baselineFile) ? JSON.parse(readFileSync(baselineFile, 'utf8')) : {};
const baseline = baselineData.pages ?? {};
const knownProblems = baselineData.known ?? [];
const isKnownProblem = (p: string) => knownProblems.some((k) => p.replace(/^(en|ar): /, '').startsWith(k));

// ---- helpers --------------------------------------------------------------------------------

const fetchFromHost = (app: string, path: string) =>
    new Promise<string>((resolve) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            let body = '';
            res.on('data', (chunk) => (body += chunk));
            res.on('end', () => resolve(res.statusCode === 200 ? body : ''));
        }).on('error', () => resolve(''));
    });

const arabic: Record<string, Record<string, string[]>> = existsSync(arabicFile)
    ? JSON.parse(readFileSync(arabicFile, 'utf8')).contexts ?? {}
    : {};

/** Runs axe on the page as it is now and records what it finds under `name`. */
const scan = async (page: Page, name: string, lang: Lang) => {
    // Let animations (dialogs opening) end, so axe sees the settled page.
    await page.waitForTimeout(800);
    const results = await new AxeBuilder({ page }).withTags([...wcagTags, 'best-practice']).analyze();
    for (const v of results.violations) {
        findings.push({
            page: name,
            lang,
            url: page.url().replace(/#.*/, '#…'),
            rule: v.id,
            impact: v.impact || 'unknown',
            wcag: v.tags.some((t) => wcagTags.includes(t)),
            help: v.help,
            helpUrl: v.helpUrl,
            nodes: v.nodes.map((n) => ({
                target: n.target.join(' '),
                html: n.html.slice(0, 300),
                summary: (n.failureSummary || '').replace(/\s+/g, ' ').slice(0, 300),
            })),
        });
    }
    scanned.push({ page: name, lang, url: page.url().replace(/#.*/, '#…'), violations: results.violations.length });
    await page.screenshot({ path: join(shotsDir, `${lang}-${name}.png`) }).catch(() => {});
    // Announced in the page's language, right to left in Arabic.
    const html = await page.evaluate(() => ({ lang: document.documentElement.lang, dir: document.documentElement.dir }));
    if (lang === 'ar') {
        check(/^ar/.test(html.lang), `${name} (ar): <html lang="${html.lang}">, expected ar`);
        check(html.dir === 'rtl', `${name} (ar): <html dir="${html.dir}">, expected rtl`);
    } else {
        check(/^en/.test(html.lang), `${name} (en): <html lang="${html.lang}">, expected en`);
    }
};

/** A violation that fails the spec: serious or critical, a WCAG rule, not colors, not in the baseline. */
const isNew = (f: Finding) =>
    (f.impact === 'serious' || f.impact === 'critical') && f.wcag && !reportOnly.has(f.rule) && !(baseline[f.page] || []).includes(f.rule);

/** Every open dialog is modal and has a name (its title), so a screen reader says what opened. */
const expectNamedModal = async (page: Page, what: string, inside?: Locator) => {
    // The dialog around something it shows (dropdowns and tooltips have role=dialog too).
    const dialog = inside ? page.getByRole('dialog').filter({ has: inside }).last() : page.getByRole('dialog').filter({ visible: true }).last();
    await expect(dialog, `${what}: a dialog`).toBeVisible();
    const info = await dialog.evaluate((el) => {
        const ids = (el.getAttribute('aria-labelledby') || '').split(/\s+/).filter(Boolean);
        const labelled = ids.map((id) => document.getElementById(id)?.textContent?.trim() || '').join(' ').trim();
        return { modal: el.getAttribute('aria-modal'), name: labelled || el.getAttribute('aria-label') || '' };
    });
    check(info.modal === 'true', `${what}: the dialog has aria-modal="${info.modal}", expected "true"`);
    check(!!info.name, `${what}: the dialog has no accessible name (aria-labelledby its title)`);
    (what.startsWith('keyboard') ? kbNotes : notes).push(`${what}: dialog aria-modal=${info.modal}, name "${info.name}"`);
};

const closeDialogs = async (page: Page) => {
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

const signInDrive = async (page: Page) => {
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: /^(Sign in|تسجيل الدخول)$/ }).first().click();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
};

const signInAccount = async (page: Page) => {
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await signedIn(page);
};

const upload = async (page: Page, files: { name: string; mimeType: string; buffer: Buffer }[]) => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles(files);
};

const text = (name: string, content: string) => ({ name, mimeType: 'text/plain', buffer: Buffer.from(content) });

/** Turns on the public link of the selected item in its share dialog and returns the link. */
const makePublicLink = async (page: Page) => {
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    if (!(await section.getByRole('checkbox').first().isChecked())) {
        await section.locator('label:has(input[type="checkbox"])').first().click();
    }
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    const link = page.getByTestId('share-anyone-url');
    await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
    const url = new URL(await link.inputValue());
    return `${url.pathname}${url.hash}`;
};

/** What has focus, as a person would describe it, and whether it can be seen. */
const describeFocus = (page: Page) =>
    page.evaluate(() => {
        const el = document.activeElement as HTMLElement | null;
        if (!el || el === document.body) {
            return { tag: 'body', role: '', name: '', testid: '', visible: false, styled: false, inDialog: false, inPublicLink: false, type: '', inSidebar: false, inMain: false, inBanner: false };
        }
        const r = el.getBoundingClientRect();
        const style = getComputedStyle(el);
        const hidden = r.width < 1 || r.height < 1 || style.visibility === 'hidden' || r.bottom < 0 || r.right < 0 || r.top > innerHeight || r.left > innerWidth;
        const labelled = (el.getAttribute('aria-labelledby') || '')
            .split(/\s+/)
            .map((id) => (id ? document.getElementById(id)?.textContent || '' : ''))
            .join(' ');
        const name = (el.getAttribute('aria-label') || labelled || (el as HTMLInputElement).labels?.[0]?.textContent || el.innerText || el.getAttribute('title') || (el as HTMLInputElement).placeholder || '')
            .replace(/\s+/g, ' ')
            .trim()
            .slice(0, 80);
        // A focus style: an outline, a box shadow or a border that is there only on :focus-visible.
        const styled = (style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) > 0) || style.boxShadow !== 'none';
        return {
            tag: el.tagName.toLowerCase(),
            role: el.getAttribute('role') || '',
            name,
            testid: el.getAttribute('data-testid') || '',
            visible: !hidden,
            styled,
            inDialog: !!el.closest('dialog, [role="dialog"]'),
            inPublicLink: !!el.closest('[data-testid="share-modal-shareWithAnyoneSection"]'),
            type: el.getAttribute('type') || '',
            inSidebar: !!el.closest('aside, [role="complementary"], nav'),
            inMain: !!el.closest('main'),
            inBanner: !!el.closest('header, [role="banner"]'),
        };
    });
type Focus = Awaited<ReturnType<typeof describeFocus>>;
const focusLabel = (f: Focus) => `${f.tag}${f.role ? `[role=${f.role}]` : ''} "${f.name}"${f.testid ? ` (${f.testid})` : ''}`;

/**
 * Presses Tab (or Shift+Tab) until the focused element matches, at most `max` times. Every stop
 * must be visible; going round the same few elements without reaching the target is a trap.
 */
const tabTo = async (
    page: Page,
    matches: (f: Focus) => boolean,
    what: string,
    { max = 80, back = false, inDialog = false }: { max?: number; back?: boolean; inDialog?: boolean } = {}
) => {
    const seen: string[] = [];
    let popups = 0;
    for (let i = 0; i < max; i++) {
        await page.keyboard.press(back ? 'Shift+Tab' : 'Tab');
        const f = await describeFocus(page);
        const label = focusLabel(f);
        seen.push(label);
        if (f.tag !== 'body') {
            expect.soft(f.visible, `focus on a visible element (${label}) while tabbing to ${what}`).toBe(true);
            if (!f.styled) {
                focusNotes.add(label);
            }
        }
        if (matches(f)) {
            return f;
        }
        // Tabbing onto something opened a popup that took focus (it should not: WCAG 3.2.1 On
        // Focus). A keyboard user presses Escape; if it keeps coming back, focus is trapped.
        if (f.inDialog && !inDialog) {
            check(false, `keyboard: Tab while going to ${what} landed in a popup (${label}) that holds focus`);
            kbNotes.push(`keyboard: Tab while going to ${what} landed in a popup: ${label}; pressed Escape`);
            if (++popups > 2) {
                throw new Error(`keyboard: focus trapped: a popup (${label}) keeps taking focus while tabbing to ${what}`);
            }
            await page.keyboard.press('Escape');
            await page.waitForTimeout(300);
        }
        const recent = new Set(seen.slice(-20));
        if (seen.length >= 20 && recent.size <= 2) {
            throw new Error(`keyboard: focus trapped among ${[...recent].join(', ')} while tabbing to ${what}`);
        }
    }
    throw new Error(`keyboard: did not reach ${what} in ${max} Tab presses; last stops: ${seen.slice(-15).join(' | ')}`);
};

const byName = (pattern: RegExp) => (f: Focus) => pattern.test(f.name);

// ---- report ---------------------------------------------------------------------------------

const writeReport = () => {
    mkdirSync(resultsDir, { recursive: true });
    writeFileSync(join(resultsDir, 'accessibility.json'), JSON.stringify({ scanned, findings, problems, notes }, null, 2));
    // What the baseline would be now: every rule that would fail each page.
    const suggested: Record<string, string[]> = {};
    for (const f of findings) {
        if ((f.impact === 'serious' || f.impact === 'critical') && f.wcag && !reportOnly.has(f.rule)) {
            suggested[f.page] = [...new Set([...(suggested[f.page] || []), f.rule])].sort();
        }
    }
    writeFileSync(join(resultsDir, 'accessibility-baseline.json'), JSON.stringify({ pages: suggested }, null, 2) + '\n');

    const esc = (s: string) => s.replace(/\|/g, '\\|').replace(/\n/g, ' ');
    const fixed = Object.entries(baseline).flatMap(([p, rules]) =>
        rules.filter((r) => scanned.some((s) => s.page === p) && !findings.some((f) => f.page === p && f.rule === r)).map((r) => `${p}: ${r}`)
    );
    const lines = [
        '# Accessibility',
        '',
        `Run ${new Date().toISOString()} by \`e2e/tests/accessibility.spec.ts\` (axe-core, WCAG 2.0/2.1/2.2 A and AA plus best practices).`,
        '',
        'Fails on: serious or critical WCAG violations not in `tests/fixtures/accessibility-baseline.json`. Reported only: color contrast, best practices, minor and moderate findings. The keyboard journey is in accessibility-keyboard.md.',
        '',
        '## Pages scanned',
        '',
        '| Page | Language | Violations (rules) | New (fail) |',
        '| --- | --- | --- | --- |',
        ...scanned.map((s) => `| ${s.page} | ${s.lang} | ${s.violations} | ${findings.filter((f) => f.page === s.page && f.lang === s.lang && isNew(f)).map((f) => f.rule).join(', ') || '-'} |`),
        '',
        '## New serious or critical violations (these fail the spec)',
        '',
        ...(findings.some(isNew)
            ? findings.filter(isNew).map((f) => `- **${f.page}** (${f.lang}) \`${f.rule}\` ${f.impact}: ${f.help}. ${f.nodes.length} element(s), e.g. \`${esc(f.nodes[0]?.target || '')}\``)
            : ['None.']),
        '',
        '## Baseline entries no longer found (remove them from the baseline)',
        '',
        ...(fixed.length ? fixed.map((f) => `- ${f}`) : ['None.']),
        '',
        '## Color contrast (report only, for the redesign)',
        '',
        ...(findings.some((f) => reportOnly.has(f.rule))
            ? findings
                  .filter((f) => reportOnly.has(f.rule))
                  .flatMap((f) => [`- **${f.page}** (${f.lang}): ${f.nodes.length} element(s)`, ...f.nodes.slice(0, 8).map((n) => `  - \`${esc(n.target)}\`: ${esc(n.summary)}`)])
            : ['None.']),
        '',
        '## Screen reader checks that failed',
        '',
        ...(problems.length ? problems.map((p) => `- ${esc(p)}${isKnownProblem(p) ? ' (known, in the baseline)' : ''}`) : ['None.']),
        '',
        '## Keyboard and screen reader notes',
        '',
        ...(notes.length ? notes.map((n) => `- ${esc(n)}`) : ['None.']),
        '',
        '## Every violation',
        '',
        '| Page | Lang | Rule | Impact | WCAG | Elements | Help | Example |',
        '| --- | --- | --- | --- | --- | --- | --- | --- |',
        ...findings.map(
            (f) => `| ${f.page} | ${f.lang} | [${f.rule}](${f.helpUrl}) | ${f.impact} | ${f.wcag ? 'yes' : 'best practice'} | ${f.nodes.length} | ${esc(f.help)} | \`${esc(f.nodes[0]?.target || '').slice(0, 100)}\` |`
        ),
        '',
    ];
    writeFileSync(join(resultsDir, 'accessibility.md'), lines.join('\n'));
};

// ---- setup ----------------------------------------------------------------------------------

test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD');

// The scans and the screen reader checks share one signed-in browser and the files they make.
test.describe.serial('pages', () => {
    let browserRef: Browser;
    let context: BrowserContext;
    let drive: Page;
    let account: Page;
    let fileLink = '';
    let lockedLink = '';
    let folderUrl = '';
    let accountServed = false;
    let calendarServed = false;
    // Public links open on Drive's SSO build (drive.<domain>) as in production, when it is served.
    let publicBase = '';

    test.beforeAll(async ({ browser }) => {
        mkdirSync(shotsDir, { recursive: true });
        browserRef = browser;
        accountServed = (await fetchFromHost('account', '/drive/signup')).includes('<html');
        calendarServed = accountServed && (await fetchFromHost('calendar', '/')).includes('<html');
        const sso = !(await fetchFromHost('drive', '/login.html')) && !!(await fetchFromHost('drive', '/'));
        publicBase = sso ? hostUrl('drive', '') : '';
        context = await browser.newContext({ viewport: { width: 1400, height: 900 }, timezoneId: 'UTC' });
        drive = await context.newPage();
        account = await context.newPage();
        await handleOnboarding(drive);
        await handleOrgSetup(account, password);
    });

    test.afterAll(async () => {
        test.setTimeout(240_000);
        try {
            if (account && accountServed) {
                await setLanguage('English').catch(() => {});
            }
            if (drive && process.env.E2E_KEEP !== '1') {
                await closeDialogs(drive);
                await deleteForever(drive, [folderName, kbFolder]).catch((e) => console.warn(`accessibility cleanup: ${e}`));
            }
        } finally {
            writeReport();
            await context?.close();
        }
    });

    /** Picks a language in the Account app's "Language and time" settings (the user's setting, every app follows). */
    const setLanguage = async (label: string) => {
        await account.goto(`${accountURL}/u/0/drive/language-time`);
        const select = account.locator('#languageSelect');
        await select.waitFor({ timeout: 30_000 });
        if ((await select.innerText()).trim() === label) {
            return;
        }
        const saved = account.waitForResponse((r) => r.url().includes('/core/v4/settings/locale') && r.request().method() === 'PUT', { timeout: 30_000 });
        await select.click();
        await account.locator(`[role=option][title="${label}"], button[title="${label}"]`).first().click();
        expect((await saved).status()).toBe(200);
    };

    // ---- the scans, once per language -----------------------------------------------------------

    /** Logged-out pages in a fresh browser whose language is `lang` (as a first visit would be). */
    const scanLoggedOut = async (lang: Lang) => {
        const guestContext = await browserRef.newContext({ locale: lang === 'ar' ? 'ar-SA' : 'en-US', viewport: { width: 1400, height: 900 } });
        const guest = await guestContext.newPage();
        try {
            if (accountServed) {
                await guest.goto(`${accountURL}/login`);
                await expect(guest.locator('#username')).toBeVisible({ timeout: 60_000 });
                await scan(guest, 'account-sign-in', lang);
                await guest.goto(`${accountURL}/drive/signup`);
                await expect(guest.locator('#password')).toBeVisible({ timeout: 60_000 });
                await scan(guest, 'account-sign-up', lang);
            }
            // (Drive's own /login page is only in the test build; customers sign in on the Account app.)
            if (fileLink) {
                await guest.goto(`${publicBase}${fileLink}`);
                await expect(guest.getByText(fileName).first()).toBeVisible({ timeout: 60_000 });
                await scan(guest, 'public-link', lang);
            }
            if (lockedLink) {
                await guest.goto(`${publicBase}${lockedLink}`);
                await expect(guest.locator('input[type="password"]')).toBeVisible({ timeout: 60_000 });
                await scan(guest, 'public-link-password', lang);
            }
        } finally {
            await guestContext.close();
        }
    };

    const scanDrive = async (lang: Lang) => {
        await drive.goto(folderUrl);
        await expect(row(drive, fileName)).toBeVisible({ timeout: 60_000 });
        await scan(drive, 'drive-file-list', lang);

        // An upload in progress: hold the block uploads until the scan is done.
        let release: () => void = () => {};
        const held = new Promise<void>((resolve) => (release = resolve));
        await drive.route(/\/storage\//, async (route) => {
            await held;
            await route.fallback().catch(() => {});
        });
        const name = `${lang}-${uploadName}`;
        await upload(drive, [{ name, mimeType: 'application/octet-stream', buffer: Buffer.alloc(6 * 1024 * 1024, 7) }]);
        const manager = drive.locator('#transfer-manager');
        await expect(manager).toBeVisible({ timeout: 30_000 });
        // The progress is announced: the transfer manager's status sits in a live region.
        const live = manager.locator('[aria-live]:not([aria-live="off"]), [role="status"], [role="alert"], [role="log"]');
        await scan(drive, 'drive-upload-in-progress', lang);
        release();
        await expect(row(drive, name)).toBeVisible({ timeout: 90_000 });
        await drive.unroute(/\/storage\//);
        check((await live.count()) > 0, `${lang}: the transfer manager has no live region: upload progress and its end are not announced`);
        const said = (await live.allInnerTexts().catch(() => [])).join(' / ').replace(/\s+/g, ' ');
        notes.push(`${lang}: upload finished, live region says: "${said || '(no live region)'}"`);

        // The share dialog of the file.
        await selectOnly(row(drive, fileName));
        await drive.getByTestId('toolbar-share-link').click();
        await expect(drive.getByTestId('share-modal-shareWithAnyoneSection')).toBeVisible({ timeout: 30_000 });
        await expectNamedModal(drive, `${lang}: share dialog`, drive.getByTestId('share-modal-shareWithAnyoneSection'));
        await scan(drive, 'drive-share-dialog', lang);
        await closeDialogs(drive);

        // Docs home (the office suite's page in Drive).
        await drive.goto('/docs');
        if (await drive.getByTestId('vd-docs-app').waitFor({ timeout: 30_000 }).then(() => true, () => false)) {
            await scan(drive, 'docs-home', lang);
        }
    };

    const scanAccount = async (lang: Lang) => {
        if (!accountServed) {
            return;
        }
        const pages: [string, string, RegExp][] = [
            ['account-password-2fa', '/u/0/drive/account-password', /two-factor|المصادقة|password|كلمة/i],
            ['account-recovery', '/u/0/drive/recovery', /recovery|الاسترداد|استعادة/i],
            ['account-org-users', '/u/0/drive/users-addresses', /users|المستخدم|member/i],
        ];
        for (const [name, path, heading] of pages) {
            await account.goto(`${accountURL}${path}`);
            await expect(account.getByRole('heading', { level: 1 }).first()).toBeVisible({ timeout: 60_000 });
            await account.waitForTimeout(1500);
            if (!new URL(account.url()).pathname.startsWith(path)) {
                notes.push(`${lang}: ${path} went to ${new URL(account.url()).pathname} (not available for this account)`);
                continue;
            }
            const headings = await account.getByRole('heading').allInnerTexts();
            check(headings.some((h) => heading.test(h)), `${name} (${lang}): no heading names the page (${headings.join(' / ')})`);
            await scan(account, name, lang);
        }
        // The two-factor setup dialog (opened, scanned, closed: nothing is turned on).
        await account.goto(`${accountURL}/u/0/drive/account-password`);
        // Turning it on asks for the password first: that dialog is scanned, then closed.
        const totp = account.locator('label[for=twoFactorToggle]').first();
        if (await totp.waitFor({ timeout: 30_000 }).then(() => true, () => false)) {
            await totp.click();
            const prompt = account.locator('input[type="password"]');
            if (await prompt.first().waitFor({ timeout: 15_000 }).then(() => true, () => false)) {
                await expectNamedModal(account, `${lang}: two-factor password prompt`, prompt.first());
                await scan(account, 'account-2fa-password-prompt', lang);
            }
            await closeDialogs(account);
        } else {
            notes.push(`${lang}: no two-factor toggle found on the password page`);
        }
    };

    const dismissCalendarDialogs = async (page: Page) => {
        for (let i = 0; i < 8; i++) {
            const dialog = page.getByRole('dialog');
            if (!(await dialog.first().waitFor({ timeout: i === 0 ? 10_000 : 3_000 }).then(() => true, () => false))) {
                return;
            }
            const close = dialog.getByRole('button', { name: /^(Close|Got it|Skip|Cancel|Continue|Get started|Next|Done|Keep current time zone|No|Not now|إغلاق|تخطي|متابعة|التالي|تم|لا)$/ });
            if (!(await close.first().isVisible().catch(() => false))) {
                await page.keyboard.press('Escape');
                continue;
            }
            await close.first().click();
        }
    };

    const scanCalendar = async (lang: Lang) => {
        if (!calendarServed) {
            return;
        }
        const page = account;
        await page.goto(hostUrl('calendar'));
        const newEvent = page.getByTestId('calendar-view:new-event-button');
        // Signed in on the Account app already: it hands a session to Calendar, maybe after a
        // "continue as" choice or the password again.
        await expect(async () => {
            if (await newEvent.isVisible()) {
                return;
            }
            if (await page.locator('#password').isVisible()) {
                await page.locator('#password').fill(password);
                await page.keyboard.press('Enter');
            } else if (await page.locator('#username').isVisible()) {
                await page.locator('#username').fill(username);
                await page.keyboard.press('Enter');
            } else if (await page.getByText(username, { exact: false }).first().isVisible()) {
                await page.getByText(username, { exact: false }).first().click();
            }
            await expect(newEvent).toBeVisible({ timeout: 5_000 });
        }).toPass({ timeout: 120_000 });
        await dismissCalendarDialogs(page);
        await scan(page, 'calendar-week', lang);
        await expect(async () => {
            await newEvent.click();
            await expect(page.getByTestId('create-event-modal:save')).toBeVisible({ timeout: 5_000 });
        }).toPass({ timeout: 60_000 });
        await expectNamedModal(page, `${lang}: event editor`, page.getByTestId('create-event-modal:save'));
        await scan(page, 'calendar-event-editor', lang);
        await closeDialogs(page);
        // "Discard changes?" when Escape closes an editor with defaults filled in.
        const discard = page.getByRole('dialog').getByRole('button', { name: /discard|تجاهل/i });
        if (await discard.waitFor({ timeout: 2_000 }).then(() => true, () => false)) {
            await discard.click();
        }
    };

    // ---- tests ----------------------------------------------------------------------------------

    test('set up: sign in, a folder with files, a public link and a password-protected link', async () => {
        // Two sign-ins (the Account app's goes on to Drive in the shipped build) and the
        // organization's setup.
        test.setTimeout(360_000);
        await signInDrive(drive);
        await drive.getByTestId('toolbar-new-folder').click();
        await drive.getByTestId('input-new-folder-name').fill(folderName);
        await drive.getByRole('dialog').getByRole('button', { name: 'Create', exact: true }).click();
        await expect(row(drive, folderName)).toBeVisible();
        await row(drive, folderName).dblclick();
        await expect(drive.getByTestId('toolbar-new-folder')).toBeVisible();
        await expect(row(drive, folderName)).toBeHidden();
        folderUrl = drive.url();
        await upload(drive, [text(fileName, `quarterly report ${run}\n`), text(lockedName, `locked ${run}\n`)]);
        await expect(row(drive, fileName)).toBeVisible({ timeout: 60_000 });
        await expect(row(drive, lockedName)).toBeVisible({ timeout: 60_000 });

        await selectOnly(row(drive, fileName));
        await drive.getByTestId('toolbar-share-link').click();
        fileLink = await makePublicLink(drive);
        await closeDialogs(drive);

        await selectOnly(row(drive, lockedName));
        await drive.getByTestId('toolbar-share-link').click();
        await makePublicLink(drive);
        await drive.getByTestId('public-link-settings-button').click();
        await drive.locator('#togglePassword').locator('xpath=..').click();
        await drive.getByTestId('password-input').fill(linkPassword);
        await drive.getByRole('button', { name: 'Save changes' }).click();
        await expect(drive.getByText('Public link settings')).toBeHidden({ timeout: 30_000 });
        const url = new URL(await drive.getByTestId('share-anyone-url').inputValue());
        lockedLink = `${url.pathname}${url.hash}`;
        await closeDialogs(drive);

        if (accountServed) {
            await signInAccount(account);
            // alice administers an organization with no key yet: go through its setup now (the
            // handler from handleOrgSetup), so its prompt is not over the pages scanned.
            await account.goto(`${accountURL}/u/0/drive/users-addresses`);
            const start = account.getByTestId('vd-org-setup:start');
            if (await start.waitFor({ timeout: 15_000 }).then(() => true, () => false)) {
                const t0 = Date.now();
                await account
                    .getByRole('heading', { level: 1 })
                    .first()
                    .hover({ timeout: 120_000 })
                    .catch(async (e) => {
                        // Say where the setup stopped: the page's address and any dialog shown.
                        const dialogs = await account.getByRole('dialog').allInnerTexts().catch(() => []);
                        throw new Error(`organization setup stuck after ${Date.now() - t0} ms at ${account.url()}; dialogs: ${JSON.stringify(dialogs).slice(0, 600)}\n${String(e)}`);
                    });
                await expect(start).toBeHidden({ timeout: 60_000 });
            }
        }
    });

    for (const lang of ['en', 'ar'] as Lang[]) {
        if (lang === 'ar') {
            test('switch the interface to Arabic', async () => {
                test.skip(!accountServed, 'the language is set in the Account app (E2E_BUILD_ACCOUNT=1)');
                test.skip(!Object.keys(arabic).length, `no Arabic translation at ${arabicFile}`);
                await setLanguage('عربي');
                await expect(account.locator('html')).toHaveAttribute('lang', /^ar/, { timeout: 30_000 });
                await expect(account.locator('html')).toHaveAttribute('dir', 'rtl');
            });
        }

        test(`${lang}: scan sign-in, sign-up and the public link pages, logged out`, async () => {
            test.setTimeout(240_000);
            await scanLoggedOut(lang);
        });

        test(`${lang}: scan the file list, an upload in progress, the share dialog and Docs`, async () => {
            test.setTimeout(240_000);
            await scanDrive(lang);
        });

        test(`${lang}: scan the Account settings pages`, async () => {
            test.setTimeout(240_000);
            test.skip(!accountServed, 'Account app not served (E2E_BUILD_ACCOUNT=1)');
            await scanAccount(lang);
        });

        test(`${lang}: scan Calendar's week view and event editor`, async () => {
            test.setTimeout(240_000);
            test.skip(!calendarServed, 'Calendar not served (E2E_BUILD_CALENDAR=1, SSO mode)');
            await scanCalendar(lang);
        });

        if (lang === 'en') {
            test('screen reader: landmarks, headings, named buttons, file rows with name and type', async () => {
                test.setTimeout(120_000);
                await drive.goto(folderUrl);
                await expect(row(drive, fileName)).toBeVisible({ timeout: 60_000 });
                for (const role of ['main', 'navigation', 'banner', 'complementary'] as const) {
                    check((await drive.getByRole(role).count()) > 0, `file list: no ${role} landmark`);
                }
                const headings = await drive.getByRole('heading').allInnerTexts();
                notes.push(`file list headings: ${headings.map((h) => `"${h.trim()}"`).join(', ')}`);
                check(headings.length > 0, 'file list: no headings');
                check((await drive.getByRole('link', { name: 'Skip to main content' }).count()) > 0, 'file list: no "Skip to main content" link');
                // Every button has a name (icon-only buttons included).
                const unnamed = await drive.evaluate(() =>
                    [...document.querySelectorAll('button, [role="button"]')]
                        .filter((b) => {
                            const r = (b as HTMLElement).getBoundingClientRect();
                            if (r.width === 0 && r.height === 0) {
                                return false;
                            }
                            const ids = (b.getAttribute('aria-labelledby') || '').split(/\s+/).filter(Boolean);
                            const name = b.getAttribute('aria-label') || ids.map((i) => document.getElementById(i)?.textContent || '').join('') || (b as HTMLElement).innerText || b.getAttribute('title') || b.querySelector('[alt], title')?.textContent || b.querySelector('img[alt]')?.getAttribute('alt') || '';
                            return !name.trim();
                        })
                        .map((b) => b.outerHTML.slice(0, 160))
                );
                notes.push(`file list: ${unnamed.length} visible button(s) with no accessible name${unnamed.length ? `: ${unnamed.slice(0, 5).join(' ; ')}` : ''}`);
                check(!unnamed.length, `file list: ${unnamed.length} button(s) with no accessible name`);
                // A file row is announced with its name and its type.
                const fileLabel = (await row(drive, fileName).getByTestId('item-a11y-activator').getAttribute('aria-label')) || '';
                check(fileLabel.includes(fileName) && /\bFile\b/.test(fileLabel), `file row announced as "${fileLabel}", expected its name and "File"`);
                await drive.goto('/');
                await expect(row(drive, folderName)).toBeVisible({ timeout: 60_000 });
                const folderLabel = (await row(drive, folderName).getByTestId('item-a11y-activator').getAttribute('aria-label')) || '';
                check(folderLabel.includes(folderName) && /\bFolder\b/.test(folderLabel), `folder row announced as "${folderLabel}", expected its name and "Folder"`);
                notes.push(`rows announced as: "${fileLabel}" and "${folderLabel}"`);
            });
        }
    }

    test('no new serious or critical violations, and the screen reader checks hold', async () => {
        writeReport();
        const fresh = findings.filter(isNew).map((f) => `${f.page} (${f.lang}): ${f.rule} [${f.impact}] ${f.help} — ${f.nodes[0]?.target} ${f.nodes[0]?.html.slice(0, 160)}`);
        const failing = problems.filter((p) => !isKnownProblem(p));
        // One annotation in the CI log (GitHub shows ten per step), a line each.
        if (fresh.length || failing.length) {
            console.log(`::error title=accessibility::${[...fresh, ...failing].map((l) => l.replace(/\r?\n/g, ' ').replace(/%/g, '%25')).join('%0A')}`);
        }
        expect(scanned.length, 'pages scanned').toBeGreaterThan(5);
        expect.soft(failing, 'screen reader checks (lang/dir, dialogs, live regions, names), see results/accessibility.md').toEqual([]);
        expect(fresh, 'new violations, see results/accessibility.md (add to the baseline only with a reason)').toEqual([]);
    });
});

// On its own (a fresh browser, its own folder), so it runs whatever the scans found.
test('keyboard only: sign in, sidebar, folder, upload, menu, rename, share, copy link, Escape', async ({ browser }) => {
    test.setTimeout(300_000);
    // What broke, as an annotation in the CI log.
    const annotate = (errors: string[]) =>
        errors.length && console.log(`::error title=keyboard::${errors.map((e) => e.replace(/\u001b\[[0-9;]*m/g, '').split('\n')[0].replace(/%/g, '%25')).join('%0A')}`);
    try {
        await keyboardJourney(browser);
    } catch (e) {
        annotate([...test.info().errors.map((x) => x.message || ''), String((e as Error).message || e)]);
        throw e;
    }
    annotate(test.info().errors.map((x) => x.message || ''));
});

// ---- the keyboard journey -------------------------------------------------------------------

const keyboardJourney = async (browser: Browser) => {
    const kbContext = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    const page = await kbContext.newPage();
    await handleOnboarding(page);
    const firstProblem = problems.length;
    try {
        // Sign in: type into the focused field, Tab to the next one, Enter.
        await page.goto('/login');
        await expect(page.locator('#username')).toBeVisible({ timeout: 60_000 });
        if (!(await page.locator('#username').evaluate((el) => el === document.activeElement))) {
            kbNotes.push('keyboard: the sign-in page does not put focus in the username field');
            for (let i = 0; i < 10 && !(await page.locator('#username').evaluate((el) => el === document.activeElement)); i++) {
                await page.keyboard.press('Tab');
            }
        }
        await page.keyboard.type(username);
        await page.keyboard.press('Tab');
        await expect(page.locator('#password')).toBeFocused();
        await page.keyboard.type(password);
        await page.keyboard.press('Enter');
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
        await page.waitForTimeout(1500);

        // The first Tab on the page is the skip link, and it moves focus into the main area.
        await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
        await page.keyboard.press('Tab');
        const first = await describeFocus(page);
        expect.soft(first.name, 'the first Tab stop is "Skip to main content"').toMatch(/Skip to main content/);
        if (/Skip to main content/.test(first.name)) {
            expect.soft(first.visible, 'the skip link shows when focused').toBe(true);
            await page.keyboard.press('Enter');
            expect.soft(await page.evaluate(() => !!document.activeElement?.closest('main')), 'the skip link moves focus into <main>').toBe(true);
        }

        // Through the sidebar: Recent, then back to My files.
        await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
        await tabTo(page, (f) => f.tag === 'a' && /^Recent$/.test(f.name), 'the sidebar link "Recent"');
        await page.keyboard.press('Enter');
        await expect(page).toHaveURL(/\/recent/);
        await tabTo(page, (f) => f.tag === 'a' && /^My files/.test(f.name), 'the sidebar link "My files"', { back: true });
        await page.keyboard.press('Enter');
        await expect(page).toHaveURL(/\/folder\//);
        await expect(page.getByTestId('toolbar-new-folder')).toBeVisible();

        // New folder: the dialog takes focus, Enter creates it, focus comes back.
        await tabTo(page, (f) => f.testid === 'toolbar-new-folder' || /^New folder$/.test(f.name), 'the "New folder" button');
        await page.keyboard.press('Enter');
        await expect(page.getByTestId('input-new-folder-name')).toBeFocused({ timeout: 10_000 });
        await expectNamedModal(page, 'keyboard: new folder dialog', page.getByTestId('input-new-folder-name'));
        await page.keyboard.press('ControlOrMeta+a');
        await page.keyboard.type(kbFolder);
        await page.keyboard.press('Enter');
        await expect(row(page, kbFolder)).toBeVisible({ timeout: 30_000 });
        await expect(page.getByRole('dialog')).toHaveCount(0);
        const afterCreate = await describeFocus(page);
        kbNotes.push(`keyboard: after creating a folder focus is on ${focusLabel(afterCreate)}`);
        expect.soft(afterCreate.tag, 'focus is not lost to the page after the dialog closes').not.toBe('body');

        // Open the folder from its row.
        await tabTo(page, (f) => f.testid === 'item-a11y-activator' && f.name.includes(kbFolder), `the row of ${kbFolder}`, { max: 120 });
        await page.keyboard.press('Enter');
        await expect(row(page, kbFolder)).toBeHidden({ timeout: 30_000 });

        // Upload through the file input: Enter on "Upload file" opens the system's file picker.
        await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
        await tabTo(page, (f) => f.testid === 'toolbar-upload-file' || /^Upload file$/.test(f.name), 'the "Upload file" button');
        const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.keyboard.press('Enter')]);
        await chooser.setFiles([text(kbFile, `typed with a keyboard ${run}\n`)]);
        await expect(row(page, kbFile)).toBeVisible({ timeout: 60_000 });

        // The row's menu ("More options") with the keyboard, then Rename.
        await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
        await tabTo(page, (f) => f.testid === 'item-a11y-activator' && f.name.includes(kbFile), `the row of ${kbFile}`, { max: 120 });
        await tabTo(page, byName(/^More options$/), `the "More options" button of ${kbFile}`, { max: 6 });
        await page.keyboard.press('Enter');
        const menu = page.locator('[role="menu"], .dropdown').filter({ hasText: 'Rename' }).last();
        await expect(menu).toBeVisible({ timeout: 10_000 });
        const inMenu = await describeFocus(page);
        kbNotes.push(`keyboard: the row menu opens with focus on ${focusLabel(inMenu)}`);
        // Arrow keys or Tab move through the menu (Proton menus take both).
        for (let i = 0; i < 20 && !/^Rename$/.test((await describeFocus(page)).name); i++) {
            await page.keyboard.press('ArrowDown');
        }
        expect(/^Rename$/.test((await describeFocus(page)).name), 'arrow keys reach "Rename" in the menu').toBe(true);
        await page.keyboard.press('Enter');
        await expect(page.getByTestId('input-rename')).toBeFocused({ timeout: 10_000 });
        await expectNamedModal(page, 'keyboard: rename dialog', page.getByTestId('input-rename'));
        await page.keyboard.press('ControlOrMeta+a');
        await page.keyboard.type(kbRenamed);
        await page.keyboard.press('Enter');
        await expect(row(page, kbRenamed)).toBeVisible({ timeout: 30_000 });
        await expect(page.getByRole('dialog')).toHaveCount(0);
        const afterRename = await describeFocus(page);
        kbNotes.push(`keyboard: after renaming focus is on ${focusLabel(afterRename)}`);
    check(afterRename.tag !== 'body', 'keyboard: focus is lost to the page after renaming from the row menu (WCAG 2.4.3)');

        // Select the row with Space, then the toolbar's Share.
        await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
        await tabTo(page, (f) => f.testid === 'item-a11y-activator' && f.name.includes(kbRenamed), `the row of ${kbRenamed}`, { max: 120 });
        // (The menu already selected it; Space toggles the selection.)
        const activator = row(page, kbRenamed).getByTestId('item-a11y-activator');
        if ((await activator.getAttribute('aria-pressed')) !== 'true') {
            await page.keyboard.press('Space');
        }
        await expect(activator).toHaveAttribute('aria-pressed', 'true');
        await tabTo(page, (f) => f.testid === 'toolbar-share-link' || /^Share$/.test(f.name), 'the toolbar\'s "Share" button', { back: true, max: 60 });
        const opener = await describeFocus(page);
        await page.keyboard.press('Enter');
        const section = page.getByTestId('share-modal-shareWithAnyoneSection');
        await expect(section).toBeVisible({ timeout: 30_000 });
        await expectNamedModal(page, 'keyboard: share dialog', section);
        await expect(section.getByRole('checkbox').first()).toBeAttached({ timeout: 30_000 });
        const dialogFocus = await describeFocus(page);
        kbNotes.push(`keyboard: the share dialog opens with focus on ${focusLabel(dialogFocus)}`);
        expect.soft(dialogFocus.inDialog, `focus moves into the share dialog (it is on ${focusLabel(dialogFocus)})`).toBe(true);

        // The public link switch, by keyboard.
        const toggle = await tabTo(page, (f) => f.inPublicLink && f.tag === 'input' && f.type === 'checkbox', 'the public link switch', { max: 30, inDialog: true });
    check(!!toggle.name, 'keyboard: the public link switch has no accessible name');
        await page.keyboard.press('Space');
        await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
        const link = page.getByTestId('share-anyone-url');
        await expect(link).toHaveValue(/\/urls\/[^#]+#.+/);
        const expected = await link.inputValue();

        // Copy it: the clipboard has the link.
        await tabTo(page, (f) => f.inDialog && /^Copy link$|^Copy$/i.test(f.name), 'the "Copy link" button', { max: 30, inDialog: true });
        await page.evaluate(() => navigator.clipboard.writeText(''));
        await page.keyboard.press('Enter');
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText()), { timeout: 10_000 }).toBe(expected);

        // Tabbing inside the dialog stays inside it (a modal keeps focus), and Escape closes it.
        for (let i = 0; i < 15; i++) {
            await page.keyboard.press('Tab');
            const f = await describeFocus(page);
            expect.soft(f.inDialog || f.tag === 'body', `Tab stays in the open dialog (${focusLabel(f)})`).toBe(true);
        }
        const beforeEscape = await describeFocus(page);
        await page.keyboard.press('Escape');
        if (!(await section.waitFor({ state: 'hidden', timeout: 3_000 }).then(() => true, () => false))) {
            // The first Escape may only close something inside the dialog (a suggestion list).
            kbNotes.push(`keyboard: the first Escape did not close the share dialog (focus was on ${focusLabel(beforeEscape)}, now on ${focusLabel(await describeFocus(page))})`);
            await page.keyboard.press('Escape');
        }
        await expect(section).toBeHidden({ timeout: 10_000 });
        await page.waitForTimeout(500);
        const back = await describeFocus(page);
        kbNotes.push(`keyboard: after Escape on the share dialog focus is on ${focusLabel(back)} (it was opened from ${focusLabel(opener)})`);
        expect(back.testid === opener.testid && back.name === opener.name, `focus returns to ${focusLabel(opener)} after Escape, got ${focusLabel(back)}`).toBe(true);

        // Not trapped: Tab goes round the whole page (sidebar, top bar, main) and Shift+Tab back.
        const where = { sidebar: false, banner: false, main: false };
        for (let i = 0; i < 120 && !(where.sidebar && where.banner && where.main); i++) {
            await page.keyboard.press('Tab');
            const f = await describeFocus(page);
            if (f.tag !== 'body') {
                expect.soft(f.visible, `focus on a visible element (${focusLabel(f)})`).toBe(true);
            }
            if (f.inDialog) {
                kbNotes.push(`keyboard: Tab opened or entered a dialog: ${focusLabel(f)}; Escape closes it`);
                await page.keyboard.press('Escape');
            }
            where.sidebar ||= f.inSidebar && !f.inBanner;
            where.banner ||= f.inBanner;
            where.main ||= f.inMain;
        }
        expect(where, 'Tab reaches the sidebar, the top bar and the main area (focus is never trapped)').toEqual({ sidebar: true, banner: true, main: true });
        expect.soft(problems.slice(firstProblem).filter((p) => !isKnownProblem(p)), 'dialogs on the way are modal and named, no popup takes focus').toEqual([]);
    } finally {
        await page.screenshot({ path: join(shotsDir, 'keyboard-end.png') }).catch(() => {});
        if (process.env.E2E_KEEP !== '1') {
            await closeDialogs(page);
            await deleteForever(page, [kbFolder]).catch((e) => console.warn(`keyboard cleanup: ${e}`));
        }
        await kbContext.close();
        mkdirSync(resultsDir, { recursive: true });
        writeFileSync(
            join(resultsDir, 'accessibility-keyboard.md'),
            [
                '# Keyboard-only journey',
                '',
                `Run ${new Date().toISOString()} by \`e2e/tests/accessibility.spec.ts\`.`,
                '',
                ...kbNotes.map((n) => `- ${n}`),
                '',
                '## Focused elements with no focus style of their own (for the redesign)',
                '',
                'The browser default focus ring may still show for these; listed so the new design gives each a clear focus indicator (WCAG 2.4.7, 2.4.11).',
                '',
                ...[...focusNotes].map((f) => `- ${f}`),
                '',
            ].join('\n')
        );
    }
};
