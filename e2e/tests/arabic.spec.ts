/**
 * The Arabic interface, end to end: the user picks Arabic in the Account app's settings, Drive
 * follows (right to left, Arabic strings), the core file flows still work with Arabic file
 * names, and switching back to English restores the left-to-right English interface.
 *
 *   API_TARGET=http://127.0.0.1:8084 PORT=4184 E2E_USERNAME=alice E2E_PASSWORD=... \
 *   npx playwright test tests/arabic.spec.ts --reporter=list
 *
 * Button names are looked up in the build's own ar_SA.json (next to CLIENT_DIST), so the test
 * follows the translation instead of copying it. Text the Drive pages still show in English is
 * listed in results/arabic.md, with failing API calls and browser console errors per step.
 */
import { type BrowserContext, type Page, expect, test } from '@playwright/test';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { deleteForever, handleOnboarding, openFolder, readDownload, row, selectItem } from './helpers';

// Chromium names a download "download" when the file name cannot be written in the system's
// character set: without a UTF-8 locale (LANG unset, as in many containers) every Arabic name
// would. The browser is launched after this file loads, with this environment.
if (!/utf-?8/i.test(process.env.LC_ALL || process.env.LANG || '')) {
    process.env.LC_ALL = 'C.UTF-8';
}

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const calendarURL = process.env.E2E_CALENDAR_URL || `http://calendar.vaultdrive.localhost:${port}`;

const here = dirname(fileURLToPath(import.meta.url));
const clientDist = process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist');
const localeFile = join(clientDist, '..', 'locales', 'ar_SA.json');
const shotsDir = join(here, '..', 'test-results', 'arabic');
const resultsFile = join(here, '..', 'results', 'arabic.md');

const contexts: Record<string, Record<string, string[]>> = existsSync(localeFile)
    ? JSON.parse(readFileSync(localeFile, 'utf8')).contexts
    : {};
/** The Arabic text of a message, as the build translates it. */
const ar = (context: string, msgid: string) => {
    const t = contexts[context]?.[msgid]?.[0];
    if (!t) {
        throw new Error(`no Arabic for ${context}: ${msgid}`);
    }
    return t;
};

/** Any of the messages that the build translates, as one pattern (the Nextcloud look renames some). */
const arAny = (...ids: [string, string][]) => {
    const found = ids.map(([ctx, id]) => contexts[ctx]?.[id]?.[0]).filter((t): t is string => !!t);
    if (!found.length) {
        throw new Error(`no Arabic for ${ids.map((i) => i[1]).join(', ')}`);
    }
    return new RegExp(`^(${found.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|')})$`);
};
const myFiles = () => arAny(['Title', 'My files'], ['vd:Files', 'All files']);

const run = Date.now().toString(36);
const folderName = `مجلد-${run}`;
const fileName = `ملف عربي ${run}.txt`;
const renamedName = `تقرير-${run}.txt`;
const fileContent = `مرحبا ${run}\n`;

// ---- reporting ----

interface Step {
    title: string;
    result: string;
    reason?: string;
    failing: string[];
    console: string[];
}
const steps: Step[] = [];
let failing: string[] = [];
let consoleErrors: string[] = [];
const english = new Set<string>();

const watch = (page: Page) => {
    page.on('response', async (r) => {
        const url = new URL(r.url());
        if (url.pathname.startsWith('/api/') && r.status() >= 400 && !/telemetry|metrics/.test(url.pathname)) {
            const body = await r.text().then((t) => t.slice(0, 200), () => '');
            failing.push(`${r.request().method()} ${url.pathname.replace(/^\/api/, '')} ${r.status()}: ${body}`);
        }
    });
    page.on('console', (m) => {
        if (m.type() === 'error' && !/Failed to load resource|proton\.me|ERR_/.test(m.text())) {
            consoleErrors.push(m.text().slice(0, 300));
        }
    });
    page.on('pageerror', (e) => consoleErrors.push(`pageerror: ${e.message.slice(0, 300)}`));
};

/** Visible interface text still in English (not file names, addresses or sizes). */
const collectEnglish = async (page: Page) => {
    const texts = await page.evaluate(() => {
        const out: string[] = [];
        const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
        for (let n = walker.nextNode(); n; n = walker.nextNode()) {
            const el = n.parentElement;
            const text = n.textContent?.trim() || '';
            if (!el || !text || el.closest('[data-testid="drive-explorer-row"], script, style, [aria-hidden="true"]')) {
                continue;
            }
            const box = el.getBoundingClientRect();
            if (box.width === 0 || box.height === 0) {
                continue;
            }
            out.push(text);
        }
        return out;
    });
    for (const t of texts) {
        if (/[A-Za-z]{3,}/.test(t) && !/[؀-ۿ]/.test(t) && !/@|\.txt$|^\d|vaultdrive|^[A-Z]{2,3}$/.test(t)) {
            english.add(t);
        }
    }
};

// ---- steps ----

test.describe.configure({ mode: 'serial' });
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD');
test.skip(!existsSync(localeFile), `no Arabic translation at ${localeFile}`);

let context: BrowserContext;
let account: Page;
let page: Page;
let folderUrl = '';

test.beforeAll(async ({ browser }) => {
    mkdirSync(shotsDir, { recursive: true });
    context = await browser.newContext({ viewport: { width: 1400, height: 900 } });
    account = await context.newPage();
    page = await context.newPage();
    watch(account);
    watch(page);
    await handleOnboarding(page);
});

test.beforeEach(() => {
    failing = [];
    consoleErrors = [];
});

test.afterEach(async ({}, testInfo) => {
    await page.screenshot({ path: join(shotsDir, `${String(steps.length + 1).padStart(2, '0')}-${testInfo.title.replace(/\W+/g, '-').toLowerCase()}.png`) }).catch(() => {});
    steps.push({
        title: testInfo.title,
        result: testInfo.status === 'passed' ? 'pass' : testInfo.status === 'skipped' ? 'not run' : 'fail',
        reason: testInfo.error?.message?.split('\n')[0],
        failing,
        console: [...new Set(consoleErrors)],
    });
});

test.afterAll(async () => {
    test.setTimeout(180_000);
    // Back to English whatever happened, and delete this run's folder for good.
    if (page) {
        await setLanguage('English').catch(() => {});
        await deleteForever(page, [folderName]).catch((e) => console.warn(`cleanup failed: ${e}`));
    }
    await context?.close();
    const lines = [
        '# Arabic interface',
        '',
        `Run ${new Date().toISOString()} by \`e2e/tests/arabic.spec.ts\`.`,
        '',
        '| Step | Result | Notes |',
        '| --- | --- | --- |',
        ...steps.map((s) => `| ${s.title} | ${s.result} | ${(s.reason || '').replace(/\|/g, '\\|')} |`),
        '',
        '## Interface text still in English on the Drive pages visited',
        '',
        ...(english.size ? [...english].sort().map((t) => `- ${t.replace(/\s+/g, ' ').slice(0, 120)}`) : ['None.']),
        '',
    ];
    for (const s of steps.filter((x) => x.failing.length || x.console.length)) {
        lines.push(`## ${s.title}`, '', ...s.failing.map((f) => `- \`${f}\``), ...s.console.map((c) => `- console: \`${c.replace(/`/g, "'")}\``), '');
    }
    mkdirSync(dirname(resultsFile), { recursive: true });
    writeFileSync(resultsFile, lines.join('\n'));
});

/** Picks a language in the Account app's "Language and time" settings. */
const setLanguage = async (label: string) => {
    await account.goto(`${accountURL}/u/0/drive/language-time`);
    const select = account.locator('#languageSelect');
    await select.waitFor({ timeout: 30_000 });
    if ((await select.innerText()).trim() === label) {
        return;
    }
    const saved = account.waitForResponse((r) => r.url().includes('/core/v4/settings/locale') && r.request().method() === 'PUT', {
        timeout: 30_000,
    });
    await select.click();
    await account.locator(`[role=option][title="${label}"], button[title="${label}"]`).first().click();
    expect((await saved).status()).toBe(200);
};

test('a. switch the language to Arabic in the Account app', async () => {
    await account.goto(`${accountURL}/login`);
    await account.locator('#username').fill(username);
    if (!(await account.locator('#password').isVisible())) {
        await account.keyboard.press('Enter');
    }
    await account.locator('#password').fill(password);
    await account.keyboard.press('Enter');
    await account.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
    await setLanguage('عربي');
    // The Account app itself turns right to left at once.
    await expect(account.locator('html')).toHaveAttribute('lang', /^ar/, { timeout: 30_000 });
    await expect(account.locator('html')).toHaveAttribute('dir', 'rtl');
    await account.screenshot({ path: join(shotsDir, 'account-arabic.png') });
});

test('b. Drive opens in Arabic, right to left', async () => {
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await expect(page.locator('html')).toHaveAttribute('lang', /^ar/, { timeout: 30_000 });
    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
    const home = page.getByText(myFiles()).first();
    await expect(home).toBeVisible();
    // The sidebar sits on the right.
    const nav = await home.boundingBox();
    expect(nav && nav.x).toBeGreaterThan(700);
    await collectEnglish(page);
});

test('c. create a folder with an Arabic name', async () => {
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folderName);
    await page.getByRole('dialog').getByRole('button', { name: ar('Action', 'Create'), exact: true }).click();
    await expect(row(page, folderName)).toBeVisible();
    await openFolder(page, folderName);
    folderUrl = page.url();
    await collectEnglish(page);
});

test('d. upload a file with an Arabic name', async () => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
    await chooser.setFiles({ name: fileName, mimeType: 'text/plain', buffer: Buffer.from(fileContent) });
    await expect(row(page, fileName)).toBeVisible({ timeout: 60_000 });
});

test('e. rename it to another Arabic name; it survives a reload', async () => {
    await selectItem(page, fileName);
    await page.getByTestId('toolbar-rename').click();
    await page.getByTestId('input-rename').fill(renamedName);
    await page.getByRole('dialog').getByRole('button', { name: ar('Action', 'Rename'), exact: true }).click();
    await expect(row(page, renamedName)).toBeVisible();
    await page.reload();
    await expect(row(page, renamedName)).toBeVisible({ timeout: 60_000 });
    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
});

test('f. download it: same Arabic name and content', async () => {
    await selectItem(page, renamedName);
    const download = await readDownload(page, () => page.getByTestId('toolbar-download').click());
    expect(download.name).toBe(renamedName);
    expect(readFileSync(download.path, 'utf8')).toBe(fileContent);
});

test('g. share it with a public link', async () => {
    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-share-link').click();
    const section = page.getByTestId('share-modal-shareWithAnyoneSection');
    await expect(section).toBeVisible();
    await collectEnglish(page);
    await section.locator('label:has(input[type="checkbox"])').first().click();
    await expect(section.getByRole('checkbox').first()).toBeChecked({ timeout: 60_000 });
    await expect(page.getByTestId('share-anyone-url')).toHaveValue(/\/urls\/[^#]+#.+/);
    await page.screenshot({ path: join(shotsDir, 'share-arabic.png') });
    await page.keyboard.press('Escape');
    await expect(section).toBeHidden();
});

test('h. move it to the trash and find it there', async () => {
    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-trash').click();
    await expect(row(page, renamedName)).toBeHidden();
    await page.goto('/trash');
    await expect(row(page, renamedName)).toBeVisible({ timeout: 30_000 });
    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
    await collectEnglish(page);
});

test('i. restore it', async () => {
    await selectItem(page, renamedName);
    await page.getByTestId('toolbar-restore').click();
    await expect(row(page, renamedName)).toBeHidden();
    await page.goto(folderUrl);
    await expect(row(page, renamedName)).toBeVisible({ timeout: 30_000 });
});

// Arabic-Indic (٠-٩) and Persian (۰-۹) digits. The interface writes 0-9 in every language
// (web/locales/western-digits.ts): one digit set for sizes, dates and times in every app.
const easternDigits = /[\u0660-\u0669\u06F0-\u06F9]/;
const visibleText = (p: Page) => p.evaluate(() => document.body.innerText);

test('j. sizes, dates and times read in Western digits in Drive, Calendar and Account', async () => {
    // Drive: the file's row (its size and when it changed) and the whole page.
    await page.goto(folderUrl);
    const line = row(page, renamedName);
    await expect(line).toBeVisible({ timeout: 30_000 });
    const rowText = await line.innerText();
    expect(rowText, 'the row shows its size and date in 0-9').toMatch(/[0-9]/);
    expect(rowText).not.toMatch(easternDigits);
    expect(await visibleText(page)).not.toMatch(easternDigits);
    // What the page's own Intl writes: Proton's date helpers use it with the "ar-SA" locale.
    const intl = await page.evaluate(() => {
        const d = new Date(Date.UTC(2026, 11, 25, 13, 5));
        return [
            new Intl.DateTimeFormat('ar-SA', { dateStyle: 'medium', timeStyle: 'short' }).format(d),
            new Intl.NumberFormat('ar-SA').format(1536.5),
            d.toLocaleDateString('ar-SA'),
            new Intl.RelativeTimeFormat('ar-SA').format(-3, 'day'),
        ].join(' | ');
    });
    expect(intl).toMatch(/25.*13|1:05/);
    expect(intl).not.toMatch(easternDigits);

    // Calendar: the week view's dates and hours (date-fns and Intl both).
    const calendar = await context.newPage();
    watch(calendar);
    await calendar.goto(calendarURL + '/week');
    await expect(calendar.getByTestId('calendar-view:new-event-button').first()).toBeAttached({ timeout: 90_000 });
    await expect(calendar.locator('html')).toHaveAttribute('dir', 'rtl', { timeout: 30_000 });
    const week = await visibleText(calendar);
    expect(week, 'the week shows its days and hours in 0-9').toMatch(/[0-9]/);
    expect(week).not.toMatch(easternDigits);
    await calendar.screenshot({ path: join(shotsDir, 'calendar-week-arabic.png') });
    await calendar.close();

    // Account: Language and time. The time format choices show 1 pm in Arabic ("1:00 م"), not "1:00pm".
    await account.goto(`${accountURL}/u/0/drive/language-time`);
    const select = account.locator('#time-format-select');
    await expect(select).toBeVisible({ timeout: 30_000 });
    await select.click();
    // Proton's SelectTwo: a list of buttons, one per choice.
    const options = account.getByTestId('select-list').getByRole('button');
    await expect(options.first()).toBeVisible();
    const choices = (await options.allInnerTexts()).map((t) => t.trim());
    await account.keyboard.press('Escape');
    expect(choices.join(' | ')).toContain('13:00');
    expect(choices.some((t) => /1:00\s?\u0645/.test(t)), `time format choices: ${choices.join(' | ')}`).toBe(true);
    expect(choices.join(' | ')).not.toMatch(/[ap]m\b/i);
    expect(choices.join(' | ')).not.toMatch(easternDigits);
    expect(await visibleText(account)).not.toMatch(easternDigits);
    await account.screenshot({ path: join(shotsDir, 'account-time-format-arabic.png') });
});

test('k. switch back to English', async () => {
    await setLanguage('English');
    await expect(account.locator('html')).toHaveAttribute('dir', 'ltr', { timeout: 30_000 });
    await page.reload();
    await expect(page.getByTestId('toolbar-new-folder')).toBeVisible({ timeout: 60_000 });
    await expect(page.locator('html')).toHaveAttribute('lang', /^en/, { timeout: 30_000 });
    await expect(page.locator('html')).toHaveAttribute('dir', 'ltr');
    await expect(page.getByText(/^(My files|All files)$/).first()).toBeVisible();
    // The Arabic names are untouched.
    await expect(row(page, renamedName)).toBeVisible({ timeout: 30_000 });
});
