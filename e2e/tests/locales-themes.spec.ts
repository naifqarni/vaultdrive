/**
 * Languages and themes across the apps, the way a Saudi customer's staff use them: English and
 * Arabic, light and dark, on a desktop (1440x900) and on phones (Playwright's 'iPhone 15' and
 * 'Pixel 7', in Chromium). One account, signed in once per device; the language and the theme
 * are chosen in the Account app (Language and time, Appearance), as a person would, and every
 * other app (Drive, Calendar, Docs) must follow them from the server's settings.
 *
 * The matrix, one setting changed per step so each change is made through the interface:
 *
 *   English light (desktop, iPhone 15) -> English dark (desktop, Pixel 7)
 *   -> Arabic dark (desktop, Pixel 7)  -> Arabic light (desktop, iPhone 15)
 *
 * On each device and in each cell the person walks Drive (file list, New/upload, a PDF and an
 * image preview, the share dialog), the public link page signed out, the Account app (Language
 * and time, the organization's Users page as its admin), Calendar (week view, a new event) and
 * Docs (the office suite's home). Every page is checked for behaviour, not looks:
 *
 *   - no page errors, console errors or 5xx from the server;
 *   - <html lang> and dir follow the language (rtl in Arabic, inside dialogs and previews too);
 *   - the theme is the one chosen (html[data-theme-mode], set by Proton's ThemeProvider), also
 *     after a reload; the public link page, where the visitor chose none, is light even in a
 *     browser set to dark;
 *   - on a phone, the page does not scroll sideways (scrollWidth <= innerWidth);
 *   - the primary actions (New, upload, share, app switcher, account menu, sign out, new event)
 *     are on screen and not covered (elementFromPoint at their centre);
 *   - in Arabic, interface text still in English is listed (results/locales-themes.md), and the
 *     dates shown are recorded; any Arabic-Indic digit on a page is a problem (sizes, dates and
 *     times are 0-9 in every app), and the time format choices read "1:00 م", not "1:00pm".
 *
 * Screenshots of every page in every cell go to results/locales-themes/ (a contact sheet too).
 *
 * Needs the Account app, Drive in SSO mode and Calendar (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1
 * npm run build:client), and E2E_USERNAME as the admin of an organization (ci-run.sh's scenario).
 */
import { type Browser, type BrowserContext, type Locator, type Page, devices, expect, test } from '@playwright/test';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { handleOnboarding, handleOrgSetup, row, selectOnly, signedIn } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const domain = 'vaultdrive.localhost';
const port = process.env.PORT || '4173';
const hostUrl = (app: string, path = '/') => `http://${app}.${domain}:${port}${path}`;
const accountURL = process.env.E2E_ACCOUNT_URL || hostUrl('account', '');
const driveURL = process.env.E2E_DRIVE_URL || hostUrl('drive', '');
const calendarURL = hostUrl('calendar', '');

const here = dirname(fileURLToPath(import.meta.url));
const clientDist = process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist');
const localeFile = join(clientDist, '..', 'locales', 'ar_SA.json');
const shotsDir = join(here, '..', 'results', 'locales-themes');
const reportFile = join(here, '..', 'results', 'locales-themes.md');
const fixtures = join(here, 'fixtures');

// The build's Arabic for Drive, Account and Calendar together (each app has its own catalogue).
const contexts: Record<string, Record<string, string[]>> = {};
for (const app of ['calendar', 'account', 'drive']) {
    const file = join(process.env.E2E_LOCALES_ROOT || join(clientDist, '..', '..'), app, 'locales', 'ar_SA.json');
    if (existsSync(file)) {
        for (const [ctx, msgs] of Object.entries(JSON.parse(readFileSync(file, 'utf8')).contexts as Record<string, Record<string, string[]>>)) {
            Object.assign((contexts[ctx] ||= {}), msgs);
        }
    }
}
const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
/** A message in the interface's language: English, or the build's own Arabic for it. */
const msg = (lang: Lang, context: string, msgid: string) => {
    if (lang === 'en') {
        return msgid;
    }
    // A message with no Arabic shows in English (and is listed among the English strings).
    return contexts[context]?.[msgid]?.[0] || msgid;
};
const exactly = (s: string) => new RegExp(`^${escape(s)}$`);

const run = Date.now().toString(36);
const folderName = `lt-${run}`;
const pdfName = `report-${run}.pdf`;
const imageName = `photo-${run}.jpg`;

type Lang = 'en' | 'ar';
type Theme = 'light' | 'dark';
type Device = 'desktop' | 'iPhone 15' | 'Pixel 7';
interface Cell {
    lang: Lang;
    theme: Theme;
    phone: Exclude<Device, 'desktop'>;
}
const cellName = (c: Cell) => `${c.lang}-${c.theme}`;
// E2E_LT_CELLS=en-light,ar-dark runs only those cells (to try a change locally).
const onlyCells = (process.env.E2E_LT_CELLS || '').split(',').filter(Boolean);
const cells: Cell[] = (
    [
        { lang: 'en', theme: 'light', phone: 'iPhone 15' },
        { lang: 'en', theme: 'dark', phone: 'Pixel 7' },
        { lang: 'ar', theme: 'dark', phone: 'Pixel 7' },
        { lang: 'ar', theme: 'light', phone: 'iPhone 15' },
    ] as Cell[]
).filter((c) => !onlyCells.length || onlyCells.includes(cellName(c)));
// The theme picker's names for each mode (web/scripts/ledger.mjs renames Proton's themes:
// Duotone is "Light", Carbon is "Dark", in the vd:Ledger context).
const themeLabel: Record<Theme, string> = { light: 'Light', dark: 'Dark' };

// ---- findings ----

interface Finding {
    cell: string;
    device: Device;
    page: string;
    problem: string;
}
const findings: Finding[] = [];
const english = new Map<string, Set<string>>(); // app -> strings
const dates = new Map<string, Set<string>>(); // "cell app" -> date texts
const shots: { file: string; title: string }[] = [];
const devWarnings = new Set<string>();
const pdfFallback = new Set<Device>(); // browsers with no PDF viewer, which offer Download

// Errors the browser reports that are not the app's (resources the rig does not serve).
const ignoredConsole = /Failed to load resource|proton\.me|ERR_|net::|favicon|sentry|Download the React DevTools/;

interface Session {
    device: Device;
    context: BrowserContext;
    page: Page;
    errors: string[];
}

const newSession = async (browser: Browser, device: Device, locale = 'en-US', colorScheme?: Theme): Promise<Session> => {
    const options =
        device === 'desktop'
            ? { viewport: { width: 1440, height: 900 } }
            : (() => {
                  // The phones' sizes, touch and user agents, in Chromium.
                  const { defaultBrowserType: _, ...rest } = devices[device];
                  return rest;
              })();
    const context = await browser.newContext({ ...options, locale, timezoneId: 'Asia/Riyadh', ...(colorScheme ? { colorScheme } : {}) });
    const page = await context.newPage();
    const s: Session = { device, context, page, errors: [] };
    watch(s, page);
    return s;
};

const watch = (s: Session, page: Page) => {
    page.on('pageerror', (e) => s.errors.push(`page error: ${e.message.slice(0, 200)}`));
    page.on('console', (m) => {
        // React's development-only checks (the test build is not minified); listed, not failed.
        if (m.type() === 'error' && /^Warning: |React\.Fragment can only have/.test(m.text())) {
            devWarnings.add(`${new URL(page.url()).host}${new URL(page.url()).pathname}: ${m.text().slice(0, 160)}`);
            return;
        }
        if (m.type() === 'error' && !ignoredConsole.test(m.text())) {
            const at = m.location();
            s.errors.push(`console: ${m.text().slice(0, 200)}${at.url ? ` (${at.url.split('/').pop()}:${at.lineNumber})` : ''}`);
        }
    });
    page.on('response', (r) => {
        if (r.status() >= 500) {
            s.errors.push(`${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`);
        }
    });
};

const note = (cell: Cell, s: Session, where: string, problem: string) => {
    findings.push({ cell: cellName(cell), device: s.device, page: where, problem });
};

/** Visible interface text with no Arabic in it (not file names, addresses, numbers). */
const englishOn = async (page: Page | Locator) => {
    const texts: string[] = await page.evaluate((root: Element | Document | undefined) => {
        const out: string[] = [];
        const start = root instanceof Element ? root : document.body;
        const walker = document.createTreeWalker(start, NodeFilter.SHOW_TEXT);
        for (let n = walker.nextNode(); n; n = walker.nextNode()) {
            const el = n.parentElement;
            const text = n.textContent?.trim() || '';
            if (!el || !text || el.closest('[data-testid="drive-explorer-row"], script, style, [aria-hidden="true"], [translate="no"], [lang]:not(html)')) {
                continue;
            }
            const box = el.getBoundingClientRect();
            if (box.width === 0 || box.height === 0 || getComputedStyle(el).visibility === 'hidden') {
                continue;
            }
            out.push(text);
        }
        return out;
    }, undefined as unknown as Element);
    return texts.filter(
        (t) =>
            /[A-Za-z]{3,}/.test(t) &&
            !/[\u0600-\u06FF]/.test(t) &&
            !/@|\.(txt|pdf|jpe?g|png|docx|xlsx|pptx)$|^lt-|^e2e|^\d|vaultdrive|^[A-Z]{2,4}$|^https?:|^(Acme|alice|bob|carol)$/i.test(t)
    );
};

/** The checks every page gets; problems are noted (soft), so one page does not stop the walk. */
const check = async (cell: Cell, s: Session, app: string, where: string, opts: { root?: Locator; theme?: Theme } = {}) => {
    // The theme the page must show: the cell's, or opts.theme where nobody chose one (light).
    const theme = opts.theme ?? cell.theme;
    const { page } = s;
    const html = page.locator('html');
    const lang = (await html.getAttribute('lang')) || '';
    const dir = (await html.getAttribute('dir')) || 'ltr';
    const want = cell.lang === 'ar' ? 'rtl' : 'ltr';
    if (!lang.startsWith(cell.lang)) {
        note(cell, s, where, `html lang is "${lang}", not ${cell.lang}`);
    }
    if (dir !== want) {
        note(cell, s, where, `html dir is "${dir}", not ${want}`);
    }
    if (opts.root) {
        // The direction a dialog or preview is laid out in.
        const inner = await opts.root.evaluate((el) => getComputedStyle(el).direction).catch(() => '');
        if (inner && inner !== want) {
            note(cell, s, where, `the dialog is laid out ${inner}, not ${want}`);
        }
    }
    const mode = await html.getAttribute('data-theme-mode');
    if (mode !== null && mode !== theme) {
        note(cell, s, where, `theme mode is ${mode}, not ${theme}`);
    } else if (mode === null) {
        // Pages without Proton's ThemeProvider: the background tells.
        const dark = await page.evaluate(() => {
            const bg = (el: Element | null): string => {
                for (; el; el = el.parentElement) {
                    const c = getComputedStyle(el).backgroundColor;
                    if (c && !/rgba\(0, 0, 0, 0\)|transparent/.test(c)) {
                        return c;
                    }
                }
                return 'rgb(255, 255, 255)';
            };
            const [r, g, b] = (bg(document.elementFromPoint(innerWidth / 2, innerHeight / 2)).match(/\d+/g) || []).map(Number);
            return 0.2126 * r + 0.7152 * g + 0.0722 * b < 110;
        });
        if (dark !== (theme === 'dark')) {
            note(cell, s, where, `no theme mode on the page, and it looks ${dark ? 'dark' : 'light'}`);
        }
    }
    if (s.device !== 'desktop') {
        const [scroll, width] = await page.evaluate(() => [document.scrollingElement?.scrollWidth ?? 0, innerWidth]);
        if (scroll > width + 1) {
            note(cell, s, where, `the page scrolls sideways: ${scroll}px wide on a ${width}px screen`);
        }
    }
    if (cell.lang === 'ar') {
        // One digit set everywhere: sizes, dates and times in 0-9 (web/locales/western-digits.ts),
        // never Arabic-Indic (٠-٩) or Persian (۰-۹) digits beside them.
        const text = await (opts.root ?? page.locator('body')).innerText().catch(() => '');
        const eastern = text.match(/[^\s]*[\u0660-\u0669\u06F0-\u06F9][^\s]*/g);
        if (eastern) {
            note(cell, s, where, `Arabic-Indic digits shown (Western 0-9 expected): ${[...new Set(eastern)].slice(0, 5).join(' ')}`);
        }
        const found = await englishOn(opts.root ?? page);
        if (found.length) {
            const set = english.get(app) ?? new Set();
            found.forEach((t) => set.add(t.replace(/\s+/g, ' ').slice(0, 120)));
            english.set(app, set);
        }
    }
    for (const e of s.errors.splice(0)) {
        note(cell, s, where, e);
    }
    const file = `${cellName(cell)}-${s.device.replace(/\s+/g, '').toLowerCase()}-${where.replace(/\W+/g, '-').toLowerCase()}.png`;
    await page.screenshot({ path: join(shotsDir, file) }).catch(() => {});
    shots.push({ file, title: `${cellName(cell)} · ${s.device} · ${where}` });
};

/** The element is on screen and a tap at its centre reaches it (nothing covers it). */
const tappable = async (cell: Cell, s: Session, where: string, name: string, target: Locator) => {
    const el = target.filter({ visible: true }).first();
    if (!(await el.isVisible().catch(() => false))) {
        note(cell, s, where, `${name} is not visible`);
        return false;
    }
    await el.scrollIntoViewIfNeeded().catch(() => {});
    // A dialog that is closing (its backdrop fading out) covers the page for a moment, as for a
    // person; judge what is under it once it has gone.
    await s.page.locator('.modal-two-backdrop--out').first().waitFor({ state: 'detached', timeout: 5_000 }).catch(() => {});
    const hit = await el.evaluate((node) => {
        const r = node.getBoundingClientRect();
        const x = r.left + r.width / 2;
        const y = r.top + r.height / 2;
        if (x < 0 || y < 0 || x > innerWidth || y > innerHeight) {
            return `off screen at ${Math.round(x)},${Math.round(y)}`;
        }
        const top = document.elementFromPoint(x, y);
        if (!top || node === top || node.contains(top) || top.contains(node)) {
            return '';
        }
        return `covered by <${top.tagName.toLowerCase()} class="${(top.getAttribute('class') || '').slice(0, 60)}">`;
    });
    if (hit) {
        note(cell, s, where, `${name} cannot be tapped: ${hit}`);
    }
    return !hit;
};

/**
 * An action that a phone keeps in the navigation drawer (Proton's apps hide the top bar's app
 * switcher and account menu below the md breakpoint): on screen, or in the drawer once opened.
 */
const reachable = async (cell: Cell, s: Session, where: string, name: string, target: Locator) => {
    const { page } = s;
    if (s.device === 'desktop' || (await target.filter({ visible: true }).count())) {
        return tappable(cell, s, where, name, target);
    }
    const open = page.getByRole('button', { name: msg(cell.lang, 'Action', 'Open navigation'), exact: true }).filter({ visible: true });
    if (!(await open.count())) {
        return tappable(cell, s, where, name, target);
    }
    await open.first().tap();
    await page.waitForTimeout(500);
    const ok = await tappable(cell, s, `${where} (navigation drawer)`, name, target);
    const close = page.getByRole('button', { name: msg(cell.lang, 'Action', 'Close navigation'), exact: true }).filter({ visible: true });
    if (await close.count()) {
        await close.first().tap().catch(() => {});
    } else {
        await page.keyboard.press('Escape');
    }
    // Closed once its button reads "Open navigation" again; if not, a tap beside the drawer
    // (on its backdrop, the side away from it) closes it, as on a phone.
    if (!(await open.first().waitFor({ timeout: 3_000 }).then(() => true, () => false))) {
        const size = page.viewportSize()!;
        await page.touchscreen.tap(cell.lang === 'ar' ? 10 : size.width - 10, size.height / 2);
        await open.first().waitFor({ timeout: 5_000 }).catch(() => {});
    }
    await page.waitForTimeout(500);
    return ok;
};

/** Date texts the page shows, to judge their calendar and digits. */
const recordDates = async (cell: Cell, app: string, locator: Locator) => {
    const texts = (await locator.allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' ').trim()).filter(Boolean);
    const key = `${cellName(cell)} ${app}`;
    const set = dates.get(key) ?? new Set();
    texts.slice(0, 8).forEach((t) => set.add(t.slice(0, 80)));
    dates.set(key, set);
};

// ---- the apps ----

const signIn = async (s: Session) => {
    const { page } = s;
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(username);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await signedIn(page);
};

/** The Account app's Language and time page, where the language is chosen. */
const setLanguage = async (s: Session, lang: Lang) => {
    const { page } = s;
    const label = lang === 'ar' ? 'عربي' : 'English';
    await page.goto(`${accountURL}/u/0/drive/language-time`);
    const select = page.locator('#languageSelect');
    await select.waitFor({ timeout: 60_000 });
    if ((await select.innerText()).trim() !== label) {
        const saved = page.waitForResponse((r) => r.url().includes('/core/v4/settings/locale') && r.request().method() === 'PUT');
        await select.click();
        await page.locator(`[role=option][title="${label}"], button[title="${label}"]`).first().click();
        expect((await saved).status()).toBe(200);
    }
    await expect(page.locator('html')).toHaveAttribute('lang', new RegExp(`^${lang}`), { timeout: 30_000 });
};

/** The Account app's Appearance page, where the theme is chosen. */
const setTheme = async (s: Session, theme: Theme, lang: Lang) => {
    const { page } = s;
    await page.goto(`${accountURL}/u/0/drive/appearance`);
    const label = msg(lang, 'vd:Ledger', themeLabel[theme]);
    const name = lang === 'en' ? `Use ${label} theme` : msg(lang, 'Action', 'Use ${ label } theme').replace('${ label }', label);
    // A theme of its own, not the device's: a new account is light (not synced with the system),
    // but an earlier run may have left sync with system on.
    const sync = page.locator('#themeSyncToggle');
    await sync.waitFor({ timeout: 60_000 });
    if (await sync.isChecked()) {
        const saved = page.waitForResponse((r) => r.url().includes('/core/v4/settings/theme') && r.request().method() === 'PUT');
        await page.locator('label[for="themeSyncToggle"]').or(sync).first().click();
        expect((await saved).status()).toBe(200);
    }
    const card = page.getByRole('button', { name, exact: true });
    await card.waitFor({ timeout: 60_000 });
    if ((await card.getAttribute('aria-pressed')) !== 'true') {
        const saved = page.waitForResponse((r) => r.url().includes('/core/v4/settings/theme') && r.request().method() === 'PUT');
        await card.click();
        expect((await saved).status()).toBe(200);
    }
    await expect(page.locator('html')).toHaveAttribute('data-theme-mode', theme, { timeout: 30_000 });
};

/** Opens Drive (the SSO build at drive.<domain>), signing in through the Account app if asked. */
const openDrive = async (s: Session, path = '/') => {
    const { page } = s;
    await page.goto(`${driveURL}${path}`);
    const list = page.getByTestId('drive-explorer-row').or(page.getByTestId('toolbar-new-folder')).or(page.getByTestId('vd-phone-new'));
    // The first one shown (on a phone the toolbar's New folder is there but hidden).
    await expect(list.filter({ visible: true }).first()).toBeVisible({ timeout: 90_000 });
};

const pdf = (): Buffer => {
    const content = 'BT /F1 28 Tf 72 700 Td (Quarterly report) Tj ET';
    const objs = [
        '<< /Type /Catalog /Pages 2 0 R >>',
        '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
        '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
        `<< /Length ${content.length} >>\nstream\n${content}\nendstream`,
        '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
    ];
    let out = '%PDF-1.4\n';
    const offs: number[] = [];
    objs.forEach((o, i) => {
        offs.push(out.length);
        out += `${i + 1} 0 obj\n${o}\nendobj\n`;
    });
    const xref = out.length;
    out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => `${String(o).padStart(10, '0')} 00000 n \n`).join('');
    out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
    return Buffer.from(out, 'latin1');
};

let publicURL = '';
let filesMade = false;

const openPreview = async (s: Session, name: string) => {
    const item = row(s.page, name);
    await expect(item).toBeVisible({ timeout: 30_000 });
    if (s.device === 'desktop') {
        await item.dblclick();
    } else {
        await item.tap();
    }
    const preview = s.page.getByTestId('file-preview');
    await expect(preview).toBeVisible({ timeout: 30_000 });
    return preview;
};

const closePreview = async (page: Page) => {
    for (let i = 0; i < 3 && (await page.getByTestId('file-preview').isVisible().catch(() => false)); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
};

/** Drive: the file list and its primary actions, the two previews, the share dialog. */
const walkDrive = async (cell: Cell, s: Session) => {
    const { page } = s;
    await openDrive(s);
    await check(cell, s, 'Drive', 'Drive file list');
    const phone = s.device !== 'desktop';
    await tappable(cell, s, 'Drive file list', 'New', phone ? page.getByTestId('vd-phone-new').getByRole('button') : page.getByTestId('toolbar-new-folder').or(page.getByTestId('dropdown-new')));
    await tappable(cell, s, 'Drive file list', 'app switcher', page.getByTestId('vd-app-switcher'));
    await tappable(cell, s, 'Drive file list', 'account menu', page.getByTestId('heading:userdropdown'));

    // The folder of this run, with a PDF and an image in it (made once, on the first walk, which
    // is on the desktop).
    if (!filesMade) {
        await page.getByTestId('toolbar-new-folder').click();
        await page.getByTestId('input-new-folder-name').fill(folderName);
        await page.getByRole('dialog').getByRole('button', { name: msg(cell.lang, 'Action', 'Create'), exact: true }).click();
    }
    await expect(row(page, folderName)).toBeVisible({ timeout: 30_000 });
    if (!filesMade) {
        const before = page.url();
        await row(page, folderName).dblclick();
        await expect(page).not.toHaveURL(before);
        const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
        await chooser.setFiles([
            { name: pdfName, mimeType: 'application/pdf', buffer: pdf() },
            { name: imageName, mimeType: 'image/jpeg', buffer: readFileSync(join(fixtures, 'photo-may-a.jpg')) },
        ]);
        await expect(row(page, pdfName)).toBeVisible({ timeout: 60_000 });
        await expect(row(page, imageName)).toBeVisible({ timeout: 60_000 });
        filesMade = true;
        // The transfers panel goes, so it covers nothing later.
        await page.keyboard.press('Escape');
    }
    // Into the folder (a tap on a phone); the list may still be settling, so until its files show.
    await expect(async () => {
        if (!(await row(page, pdfName).isVisible())) {
            if (phone) {
                await row(page, folderName).tap({ timeout: 5_000 });
            } else {
                await row(page, folderName).dblclick({ timeout: 5_000 });
            }
        }
        await expect(row(page, pdfName)).toBeVisible({ timeout: 10_000 });
    }).toPass({ timeout: 45_000 }).catch(async (e) => {
        const at = await row(page, folderName).first().evaluate((node) => {
            const r = node.getBoundingClientRect();
            const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
            return `row at ${Math.round(r.left)},${Math.round(r.top)} ${Math.round(r.width)}x${Math.round(r.height)}; centre is <${top?.tagName.toLowerCase()} class="${top?.getAttribute('class')?.slice(0, 50)}">; selected ${document.querySelectorAll('[data-testid="drive-explorer-row"] input:checked').length}`;
        }).catch(() => 'no row');
        throw new Error(`the folder did not open (${page.url()}; ${at}): ${String(e).split('\n')[0]}`);
    });
    await recordDates(cell, 'Drive', page.getByTestId('drive-explorer-row').locator('[data-cell-id="modified"]'));
    if (phone) {
        // The phone's + sheet: upload and new folder are there and reachable.
        await page.getByTestId('vd-phone-new').getByRole('button').first().tap();
        await tappable(cell, s, 'Drive New sheet', 'Upload file', page.getByTestId('dropdown-upload-file'));
        await check(cell, s, 'Drive', 'Drive New sheet');
        await page.keyboard.press('Escape');
    } else {
        await tappable(cell, s, 'Drive folder', 'Upload', page.getByTestId('toolbar-upload-file'));
    }

    const pdfPreview = await openPreview(s, pdfName);
    // A desktop browser with a PDF viewer shows the PDF in the page. A phone, or a browser with
    // no viewer (the headless test browser), gets "Preview not available on this device" with
    // Download instead (web/scripts/layout-fixes.mjs, canShowPdfInline), which must then work.
    const inline = pdfPreview.locator('iframe, embed, object, canvas');
    const fallback = pdfPreview.getByTestId('file-preview:unsupported-preview-text');
    // Either shows once the file is decrypted, which can take a while on a slow runner.
    await expect(inline.or(fallback).first()).toBeAttached({ timeout: 30_000 }).catch(() => {});
    if (await fallback.isVisible().catch(() => false)) {
        pdfFallback.add(s.device);
        const download = pdfPreview.getByRole('button', { name: msg(cell.lang, 'Action', 'Download'), exact: true });
        await tappable(cell, s, 'PDF preview', 'Download (no PDF viewer here)', download);
    } else if (!(await inline.count())) {
        note(cell, s, 'PDF preview', 'neither the PDF nor Download in the preview');
    }
    await check(cell, s, 'Drive', 'PDF preview', { root: pdfPreview });
    await closePreview(page);
    const imagePreview = await openPreview(s, imageName);
    await expect(imagePreview.locator('img').first()).toBeVisible({ timeout: 30_000 }).catch(() => {
        note(cell, s, 'image preview', 'the image does not show');
    });
    await check(cell, s, 'Drive', 'image preview', { root: imagePreview });
    await closePreview(page);

    // The share dialog, from the selected file (a long press on a phone).
    const item = row(page, pdfName);
    let share = page.getByTestId('toolbar-share-link').or(page.getByTestId('toolbar-share'));
    if (phone) {
        // A phone opens the item's menu (its ··· button, the row's last) and shares from there.
        await item.getByRole('button').last().tap();
        share = page.getByTestId('context-menu-share-link').or(page.getByTestId('context-menu-share'));
    } else {
        // A plain click opens the row; its checkbox selects it (helpers.ts, selectOnly).
        await selectOnly(item);
    }
    // The menu or toolbar draws a moment after the tap, as for a person.
    await share.filter({ visible: true }).first().waitFor({ timeout: 10_000 }).catch(() => {});
    if (await tappable(cell, s, 'Drive folder', 'Share', share)) {
        await share.filter({ visible: true }).first().click();
        const section = page.getByTestId('share-modal-shareWithAnyoneSection');
        await expect(section).toBeVisible({ timeout: 30_000 });
        if (!publicURL) {
            await section.locator('label:has(input[type="checkbox"])').first().click();
            await expect(page.getByTestId('share-anyone-url')).toHaveValue(/\/urls\/[^#]+#.+/, { timeout: 60_000 });
            publicURL = await page.getByTestId('share-anyone-url').inputValue();
        }
        await check(cell, s, 'Drive', 'share dialog', { root: page.getByRole('dialog').first() });
        await page.keyboard.press('Escape');
        await expect(section).toBeHidden();
    }
};

/** The public link, opened by someone who is not signed in, in a browser set to the language. */
const walkPublicLink = async (cell: Cell, browser: Browser, device: Device) => {
    // The visitor's browser is set to the cell's language and light or dark mode. The visitor has
    // chosen no theme, so the page is light even on a dark device (FSS's default).
    const s = await newSession(browser, device, cell.lang === 'ar' ? 'ar-SA' : 'en-US', cell.theme);
    try {
        await s.page.goto(publicURL);
        await expect(s.page.getByText(pdfName).first()).toBeVisible({ timeout: 60_000 });
        await check(cell, s, 'Public link', 'public link page', { theme: 'light' });
        await tappable(cell, s, 'public link page', 'Download', s.page.getByTestId('download-button').or(s.page.getByRole('button', { name: new RegExp(escape(msg(cell.lang, 'Action', 'Download'))) })));
    } finally {
        await s.context.close();
    }
};

/** Account: Language and time, Appearance, and the organization's Users page. */
const walkAccount = async (cell: Cell, s: Session) => {
    const { page } = s;
    await page.goto(`${accountURL}/u/0/drive/language-time`);
    await page.locator('#languageSelect').waitFor({ timeout: 60_000 });
    await check(cell, s, 'Account', 'Account language and time');
    if (s.device === 'desktop') {
        // The time format choices name 1 pm in the interface's language: "1:00 م" in Arabic.
        await page.locator('#time-format-select').click();
        const list = page.getByTestId('select-list').getByRole('button');
        await list.first().waitFor({ timeout: 10_000 }).catch(() => {});
        const choices = (await list.allInnerTexts().catch(() => [])).map((t) => t.trim());
        await page.keyboard.press('Escape');
        const want = cell.lang === 'ar' ? /1:00\s?\u0645/ : /1:00\s?pm/i;
        if (!choices.some((t) => want.test(t)) || (cell.lang === 'ar' && choices.some((t) => /[ap]m\b/i.test(t)))) {
            note(cell, s, 'Account language and time', `time format choices: ${choices.join(' | ') || '(none)'}`);
        }
    }
    await recordDates(cell, 'Account', page.locator('#dateFormatSelect, #timeFormatSelect, #weekStartSelect, [id^="date"], [id^="time"]'));
    await reachable(cell, s, 'Account language and time', 'app switcher', page.getByTestId('vd-app-switcher'));
    await reachable(cell, s, 'Account language and time', 'account menu', page.getByTestId('heading:userdropdown'));
    await page.goto(`${accountURL}/u/0/drive/users-addresses`);
    const add = page.getByRole('button', { name: msg(cell.lang, 'Action', 'Add user'), exact: true });
    await expect(add.first()).toBeVisible({ timeout: 60_000 });
    await expect(page.getByRole('row').filter({ hasText: username }).first()).toBeVisible({ timeout: 30_000 });
    await check(cell, s, 'Account', 'organization users');
    await tappable(cell, s, 'organization users', 'Add user', add);
};

const dismissCalendarDialogs = async (cell: Cell, page: Page) => {
    const names = ['Close', 'Got it', 'Skip', 'Cancel', 'Continue', 'Get started', 'Next', 'Done', 'Keep current time zone', 'No', 'Not now'];
    const labels = cell.lang === 'en' ? names : [...names, ...names.flatMap((n) => ['Action', 'Onboarding Action'].map((c) => contexts[c]?.[n]?.[0]).filter((t): t is string => !!t))];
    const pattern = new RegExp(`^(${labels.map(escape).join('|')})$`);
    for (let i = 0; i < 8; i++) {
        const dialog = page.getByRole('dialog');
        if (!(await dialog.first().isVisible({ timeout: i === 0 ? 8_000 : 2_000 }).catch(() => false))) {
            return;
        }
        const close = dialog.getByRole('button', { name: pattern });
        if (!(await close.first().isVisible().catch(() => false))) {
            return;
        }
        await close.first().click();
    }
};

/** Calendar: the week view and a new event. */
const walkCalendar = async (cell: Cell, s: Session) => {
    const { page } = s;
    await page.goto(calendarURL);
    const create = page.getByTestId('calendar-view:new-event-button');
    await expect(create.first()).toBeAttached({ timeout: 90_000 });
    await dismissCalendarDialogs(cell, page);
    if (s.device === 'desktop') {
        // The week view, whatever view the app opened in.
        await page.goto(`${calendarURL}/week`);
        await expect(create.first()).toBeVisible({ timeout: 60_000 });
        await dismissCalendarDialogs(cell, page);
    }
    await check(cell, s, 'Calendar', 'Calendar week');
    await recordDates(cell, 'Calendar', page.locator('[data-testid="calendar-toolbar:date-range"], .toolbar time, [data-testid^="calendar-day-header"], .calendar-grid-heading, h1, h2').filter({ visible: true }));
    await reachable(cell, s, 'Calendar week', 'app switcher', page.getByTestId('vd-app-switcher'));
    await reachable(cell, s, 'Calendar week', 'account menu', page.getByTestId('heading:userdropdown'));
    // On a phone, a floating + button (Proton's FloatingButton, which has no name of its own).
    const newEvent = s.device === 'desktop' ? create : page.locator('button.fab').or(create);
    const button = newEvent.filter({ visible: true }).first();
    if (!(await tappable(cell, s, 'Calendar week', 'New event', newEvent))) {
        return;
    }
    const title = `lt ${cellName(cell)} ${s.device} ${run}`;
    const titleInput = page.getByPlaceholder(msg(cell.lang, 'Placeholder', 'Add title')).first();
    // Right after the first calendar is set up the app may reload itself once: retry the click.
    await expect(async () => {
        if (!(await page.getByTestId('create-event-modal:save').isVisible())) {
            await button.click({ timeout: 5_000 });
        }
        await expect(titleInput).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 60_000 });
    const dialog = page.getByRole('dialog').first();
    await check(cell, s, 'Calendar', 'new event', { root: dialog });
    await titleInput.fill(title);
    await page.getByTestId('create-event-modal:save').click();
    await expect(page.getByTestId('create-event-modal:save')).toBeHidden({ timeout: 30_000 });
    await expect(page.getByText(title, { exact: true }).first()).toBeAttached({ timeout: 30_000 });
};

/** Docs: the office suite's home in Drive. */
const walkDocs = async (cell: Cell, s: Session) => {
    const { page } = s;
    await page.goto(`${driveURL}/docs`);
    await expect(page.getByTestId('vd-docs-app')).toBeVisible({ timeout: 60_000 });
    await check(cell, s, 'Docs', 'Docs home');
    // On a phone the quick-create buttons give way to New (web/office/drive/VdDocsApp.scss).
    if (s.device === 'desktop') {
        await tappable(cell, s, 'Docs home', 'New document', page.getByTestId('vd-docs-new-document'));
    } else {
        await tappable(cell, s, 'Docs home', 'New', page.getByTestId('vd-docs-new'));
    }
    await reachable(cell, s, 'Docs home', 'app switcher', page.getByTestId('vd-app-switcher'));
};

/** The theme is the server's, after a reload, in each app (not only where it was chosen). */
const themeSurvivesReload = async (cell: Cell, s: Session) => {
    for (const url of [`${driveURL}/`, `${calendarURL}/`, `${accountURL}/u/0/drive/language-time`]) {
        await s.page.goto(url);
        await expect(s.page.locator('html')).toHaveAttribute('data-theme-mode', cell.theme, { timeout: 60_000 }).catch(() => {
            note(cell, s, `reload ${new URL(url).host}`, `theme after a reload is ${cell.theme === 'dark' ? 'not dark' : 'not light'}`);
        });
        await expect(s.page.locator('html')).toHaveAttribute('dir', cell.lang === 'ar' ? 'rtl' : 'ltr', { timeout: 30_000 }).catch(() => {
            note(cell, s, `reload ${new URL(url).host}`, `direction after a reload is wrong`);
        });
    }
};

/**
 * Runs one walk; a step that fails is noted (with the page as it was) and the matrix goes on,
 * so one broken page does not hide the others. The last test fails on any note.
 */
const guard = async (cell: Cell, device: Device, what: string, walk: () => Promise<void>) => {
    try {
        await walk();
    } catch (e) {
        const s = sessions.get(device);
        // The first line and the locator it waited for, without the terminal's colours.
        const lines = String((e as Error)?.message || e).replace(/\u001b\[[0-9;]*m/g, '').split('\n');
        const message = [lines[0], ...lines.filter((l) => /^Locator:/.test(l.trim()))].join(' ').slice(0, 400);
        findings.push({ cell: cellName(cell), device, page: what, problem: `stopped: ${message}` });
        if (s) {
            const file = `${cellName(cell)}-${device.replace(/\s+/g, '').toLowerCase()}-failed-${what.replace(/\W+/g, '-').toLowerCase()}.png`;
            await s.page.screenshot({ path: join(shotsDir, file) }).catch(() => {});
            shots.push({ file, title: `${cellName(cell)} · ${device} · FAILED ${what}` });
            // Close whatever the failed step left open.
            for (let i = 0; i < 3; i++) {
                await s.page.keyboard.press('Escape').catch(() => {});
            }
        }
    }
};

// ---- the matrix ----

const served = (app: string, path: string) =>
    new Promise<boolean>((resolve) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            res.resume();
            resolve(res.statusCode === 200);
        }).on('error', () => resolve(false));
    });

test.describe.configure({ mode: 'serial' });
// A covered button fails its step after this long instead of using up the test's time.
test.use({ actionTimeout: 20_000 });
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD');
test.skip(!existsSync(localeFile), `no Arabic translation at ${localeFile}`);

const sessions = new Map<Device, Session>();

test.beforeAll(async ({ browser }) => {
    test.setTimeout(240_000);
    const ok = (await served('account', '/login')) && (await served('calendar', '/')) && (await served('drive', '/'));
    test.skip(!ok, 'needs the Account app, Drive in SSO mode and Calendar (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1)');
    mkdirSync(shotsDir, { recursive: true });
    for (const device of ['desktop', 'iPhone 15', 'Pixel 7'] as Device[]) {
        const s = await newSession(browser, device);
        await handleOnboarding(s.page);
        await handleOrgSetup(s.page, password);
        await signIn(s);
        sessions.set(device, s);
    }
});

test.afterAll(async () => {
    test.setTimeout(120_000);
    // Leave the account in English and light, as other specs expect.
    const desk = sessions.get('desktop');
    if (desk) {
        await setLanguage(desk, 'en').catch(() => {});
        await setTheme(desk, 'light', 'en').catch(() => {});
    }
    for (const s of sessions.values()) {
        await s.context.close().catch(() => {});
    }
    const lines = [
        '# Languages and themes',
        '',
        `Run ${new Date().toISOString()} by \`e2e/tests/locales-themes.spec.ts\`.`,
        '',
        '## Problems found',
        '',
        ...(findings.length
            ? ['| Cell | Device | Page | Problem |', '| --- | --- | --- | --- |', ...findings.map((f) => `| ${f.cell} | ${f.device} | ${f.page} | ${f.problem.replace(/\|/g, '\\|')} |`)]
            : ['None.']),
        '',
        '## Interface text still in English (Arabic cells)',
        '',
        ...([...english].flatMap(([app, set]) => [`### ${app}`, '', ...[...set].sort().map((t) => `- ${t}`), '']) || []),
        ...(pdfFallback.size ? [`PDF previews fell back to Download (the browser has no PDF viewer) on: ${[...pdfFallback].join(', ')}.`, ''] : []),
        ...(devWarnings.size ? ['## React development warnings', '', ...[...devWarnings].map((w) => `- ${w}`), ''] : []),
        '## Dates as shown',
        '',
        ...[...dates].flatMap(([key, set]) => [`- **${key}**: ${[...set].join(' · ') || '(none found)'}`]),
        '',
    ];
    mkdirSync(shotsDir, { recursive: true });
    writeFileSync(reportFile, lines.join('\n'));
    // A contact sheet: every screenshot, by cell, device and page.
    const sheet = [
        '<!doctype html><meta charset="utf-8"><title>Languages and themes</title>',
        '<style>body{font:13px system-ui;margin:16px}figure{display:inline-block;margin:6px;vertical-align:top}img{max-width:360px;max-height:300px;border:1px solid #999}</style>',
        ...shots.map((s) => `<figure><img src="${s.file}" loading="lazy"><figcaption>${s.title}</figcaption></figure>`),
    ];
    writeFileSync(join(shotsDir, 'index.html'), sheet.join('\n'));
});

for (const cell of cells) {
    const name = cellName(cell);

    test(`${name}: choose ${cell.lang === 'ar' ? 'Arabic' : 'English'} and the ${cell.theme} theme in the Account app`, async () => {
        test.setTimeout(180_000);
        const s = sessions.get('desktop')!;
        // The Account app's own language: the interface the next steps are named in.
        await setLanguage(s, cell.lang);
        await setTheme(s, cell.theme, cell.lang);
        await expect(s.page.locator('html')).toHaveAttribute('dir', cell.lang === 'ar' ? 'rtl' : 'ltr');
        await check(cell, s, 'Account', 'Account appearance');
        // The choice is the server's: a reload keeps both.
        await s.page.reload();
        await expect(s.page.locator('html')).toHaveAttribute('data-theme-mode', cell.theme, { timeout: 60_000 });
        await expect(s.page.locator('html')).toHaveAttribute('lang', new RegExp(`^${cell.lang}`));
    });

    for (const device of ['desktop', cell.phone] as Device[]) {
        test(`${name} on ${device}: Drive, its previews and the share dialog`, async () => {
            test.setTimeout(300_000);
            await guard(cell, device, 'Drive', () => walkDrive(cell, sessions.get(device)!));
        });

        test(`${name} on ${device}: the public link page, signed out`, async ({ browser }) => {
            test.setTimeout(120_000);
            test.skip(!publicURL, 'no public link was made');
            await guard(cell, device, 'public link', () => walkPublicLink(cell, browser, device));
        });

        test(`${name} on ${device}: the Account app's settings and the organization's users`, async () => {
            test.setTimeout(180_000);
            await guard(cell, device, 'Account', () => walkAccount(cell, sessions.get(device)!));
        });

        test(`${name} on ${device}: Calendar's week and a new event`, async () => {
            test.setTimeout(240_000);
            await guard(cell, device, 'Calendar', () => walkCalendar(cell, sessions.get(device)!));
        });

        test(`${name} on ${device}: Docs`, async () => {
            test.setTimeout(120_000);
            await guard(cell, device, 'Docs', () => walkDocs(cell, sessions.get(device)!));
        });

        test(`${name} on ${device}: language and theme hold after a reload in every app`, async () => {
            test.setTimeout(180_000);
            await guard(cell, device, 'reload', () => themeSurvivesReload(cell, sessions.get(device)!));
        });
    }
}

test('sign out from the account menu, in Arabic', async () => {
    const s = sessions.get('iPhone 15')!;
    const cell = cells[cells.length - 1];
    await s.page.goto(`${driveURL}/`);
    await expect(s.page.getByTestId('heading:userdropdown').filter({ visible: true }).first()).toBeVisible({ timeout: 60_000 });
    await s.page.getByTestId('heading:userdropdown').filter({ visible: true }).first().tap();
    const out = s.page.getByTestId('userdropdown:button:logout');
    await tappable(cell, s, 'account menu', 'Sign out', out);
    await out.tap();
    await s.page.waitForURL((u) => u.host.startsWith('account.'), { timeout: 60_000 });
    await expect(s.page.locator('#username')).toBeVisible({ timeout: 60_000 });
    await check(cell, s, 'Account', 'signed out');
});

test('no problems in any cell', () => {
    // The walk notes problems instead of stopping at the first; here they fail the run.
    expect(findings.map((f) => `${f.cell} ${f.device} ${f.page}: ${f.problem}`)).toEqual([]);
});
