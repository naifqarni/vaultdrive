/**
 * Screenshots for the help pages (web/help, `<figure data-shot="NAME">`), taken in the real apps
 * so that they stay current: each one in English and in Arabic, light theme, a 1440x900 window at
 * twice the pixel density, saved as NAME-en.png and NAME-ar.png in HELP_SHOTS_DIR (default
 * e2e/results/help-shots). web/help/README.md ("Screenshots") says how they get into the pages.
 *
 * Runs only with HELP_SHOTS=1, so the normal browser tests are not slowed down. The workflow
 * .github/workflows/help-shots.yml runs it once per language, each on a fresh server, so that
 * all the demo data (the organization, its members, folders and files) is in that language:
 *
 *   HELP_SHOTS=1 HELP_SHOTS_LANG=en E2E_OUT=ci-out/en scripts/ci-run.sh help-shots
 *   HELP_SHOTS=1 HELP_SHOTS_LANG=ar E2E_OUT=ci-out/ar scripts/ci-run.sh help-shots
 *
 * HELP_SHOTS_LANG unset takes both languages on one server; the Arabic pictures then also show
 * the English data. ci-run.sh's "help-shots" scenario makes the accounts: alice (the
 * organization's owner, who takes the pictures), bob and carol in her organization, dave the
 * administrator of another one. The spec gives them fictional names, renames the organizations
 * ("Ministry of Example", "وزارة المثال") and sets up the rest through the apps, in English,
 * before it switches the interface to the language of the pictures. It needs the server's SQLite
 * database (E2E_DATA, as ci-run.sh sets it) for what an operator would do: the names, a single
 * sign-on provider, a guest, and suspending the holder of a shared drive.
 *
 * Every picture is taken on its own: one that fails is reported and the others are still
 * taken; the last test fails if any did. Needs the Account app, Drive in SSO mode and Calendar
 * (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1, then E2E_APP_MODE=sso, as e2e.yml builds them).
 */
import { type Browser, type BrowserContext, type Locator, type Page, expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { handleOnboarding, handleOrgSetup, row, selectOnly } from './helpers';

type Lang = 'en' | 'ar';

const here = dirname(fileURLToPath(import.meta.url));
const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const memberName = process.env.E2E_SHARE_MEMBER || 'bob';
const heirName = process.env.E2E_SHARE_OTHER || 'carol';
const outsiderName = process.env.E2E_OUTSIDER || 'dave';
const emailDomain = process.env.E2E_EMAIL_DOMAIN || 'example.test';
const email = (name: string) => `${name}@${emailDomain}`;
const db = join(process.env.E2E_DATA || '/tmp/e2edata', 'drive.db');
const outDir = resolve(process.env.HELP_SHOTS_DIR || join(here, '..', 'results', 'help-shots'));
const langs = (process.env.HELP_SHOTS_LANG || 'en,ar').split(',').filter((l): l is Lang => l === 'en' || l === 'ar');

const domain = 'vaultdrive.localhost';
const port = process.env.PORT || '4173';
const hostUrl = (app: string) => `http://${app}.${domain}:${port}`;
const accountURL = process.env.E2E_ACCOUNT_URL || hostUrl('account');
const driveURL = process.env.E2E_DRIVE_URL || hostUrl('drive');
const calendarURL = hostUrl('calendar');

// ---- the demo data: fictional, in each language ----

interface Demo {
    org: string;
    otherOrg: string;
    people: Record<string, string>;
    guest: string;
    folders: string[];
    shared: string;
    pdf: string;
    pdfTitle: string;
    image: string;
    office: { docx: string; xlsx: string; pptx: string };
    sharedDrive: string;
    team: string;
    event: string;
}

const demo: Record<Lang, Demo> = {
    en: {
        org: 'Ministry of Example',
        otherOrg: 'Example Authority',
        people: { [username]: 'Noura Hassan', [memberName]: 'Omar Saleh', [heirName]: 'Lina Fahad', [outsiderName]: 'Khalid Nasser' },
        guest: 'Partner Consultant',
        folders: ['Budget 2027', 'Contracts', 'Meeting minutes', 'Policies'],
        shared: 'Budget 2027',
        pdf: 'Annual report 2026.pdf',
        pdfTitle: 'Annual report 2026',
        image: 'Site visit.jpg',
        office: { docx: 'Strategy 2027.docx', xlsx: 'Budget forecast.xlsx', pptx: 'Board briefing.pptx' },
        sharedDrive: 'Records Office',
        team: 'Finance team',
        event: 'Quarterly planning meeting',
    },
    ar: {
        org: 'وزارة المثال',
        otherOrg: 'هيئة المثال',
        people: { [username]: 'نورة حسن', [memberName]: 'عمر صالح', [heirName]: 'لينا فهد', [outsiderName]: 'خالد ناصر' },
        guest: 'مستشار شريك',
        folders: ['ميزانية 2027', 'العقود', 'محاضر الاجتماعات', 'السياسات'],
        shared: 'ميزانية 2027',
        pdf: 'التقرير السنوي 2026.pdf',
        // The PDF's own text is Latin (Helvetica has no Arabic); its name is Arabic.
        pdfTitle: 'Annual report 2026',
        image: 'زيارة الموقع.jpg',
        office: { docx: 'استراتيجية 2027.docx', xlsx: 'توقعات الميزانية.xlsx', pptx: 'عرض مجلس الإدارة.pptx' },
        sharedDrive: 'مكتب السجلات',
        team: 'فريق المالية',
        event: 'اجتماع التخطيط الربعي',
    },
};

// ---- the interface's words, in English and in the build's Arabic ----

// Each app has its own catalogue in the build (web/scripts/add-arabic.mjs adds ours to it).
const catalogues: Record<string, Record<string, string[]>>[] = [];
{
    const clientDist = process.env.CLIENT_DIST || join(here, '..', '.cache/WebClients/applications/drive/dist');
    const root = process.env.E2E_LOCALES_ROOT || join(clientDist, '..', '..');
    const files = ['drive', 'account', 'calendar'].map((app) => join(root, app, 'locales', 'ar_SA.json'));
    files.push(join(here, '..', '..', 'web', 'locales', 'ar_SA.json'));
    for (const file of files) {
        if (existsSync(file)) {
            catalogues.push(JSON.parse(readFileSync(file, 'utf8')).contexts ?? {});
        }
    }
}
const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
/** A message as English or as any Arabic the build has for it, in any context. */
const words = (...msgids: string[]) => {
    const out = new Set<string>();
    for (const msgid of msgids) {
        out.add(msgid);
        for (const contexts of catalogues) {
            for (const msgs of Object.values(contexts)) {
                for (const t of msgs[msgid] ?? []) {
                    if (t) {
                        out.add(t);
                    }
                }
            }
        }
    }
    return [...out];
};
const exactly = (...msgids: string[]) => new RegExp(`^\\s*(${words(...msgids).map(escape).join('|')})\\s*$`);
const startsWith = (...msgids: string[]) => new RegExp(`^\\s*(${words(...msgids).map(escape).join('|')})`);

// ---- the server's database, for what the operator would do ----

const sql = (statement: string, ...args: string[]) =>
    execFileSync('python3', [
        '-c',
        'import sqlite3,sys; d=sqlite3.connect(sys.argv[1]); d.execute(sys.argv[2], sys.argv[3:]); d.commit()',
        db,
        statement,
        ...args,
    ]);

/** The organizations' and the people's names in the language of the pictures. */
const nameEverything = (lang: Lang) => {
    const d = demo[lang];
    for (const [login, display] of Object.entries(d.people)) {
        sql('UPDATE users SET display_name=? WHERE name=?', display, login);
    }
    sql('UPDATE organizations SET name=? WHERE id=(SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name=?))', d.org, username);
    sql('UPDATE organizations SET name=? WHERE id=(SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name=?))', d.otherOrg, outsiderName);
    sql("UPDATE users SET display_name=? WHERE guest_of<>'' AND id='help-guest'", d.guest);
};

/**
 * What only the operator (or another organization) sets up, straight in the database: a single
 * sign-on provider on a domain nobody here signs in with, switched off, and a guest. A real guest
 * needs an invitation email.
 */
const operatorSetup = (lang: Lang) => {
    const orgOf = `(SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name=?))`;
    sql(
        `INSERT OR IGNORE INTO sso_providers(org_id,domain,issuer,client_id,client_secret,enabled,created) VALUES(${orgOf},'ministry.example','https://sso.ministry.example/realms/ministry','fss-drive','not-a-secret',0,1)`,
        username
    );
    execFileSync('python3', [
        '-c',
        `
import sqlite3, sys, time
db = sqlite3.connect(sys.argv[1])
org = db.execute("SELECT org_id FROM org_members WHERE user_id=(SELECT id FROM users WHERE name=?)", (sys.argv[2],)).fetchone()[0]
name = "guest:" + org + ":consultant@partner.example"
if not db.execute("SELECT 1 FROM users WHERE id='help-guest'").fetchone():
    db.execute("INSERT INTO users(id,name,display_name,srp_salt,srp_verifier,key_salt,max_space,created,tenant_id,guest_of) VALUES('help-guest',?,?,?,?,'',0,?,?,?)",
        (name, sys.argv[3], b"0" * 10, b"0" * 256, int(time.time()), org, org))
    db.execute("INSERT INTO addresses(id,user_id,email,ord) VALUES('addr-help-guest','help-guest',?,1)", (name,))
db.commit()
`,
        db,
        username,
        demo[lang].guest,
    ]);
};

// ---- pictures ----

interface Shot {
    name: string;
    lang: Lang;
    file: string;
}
const taken: Shot[] = [];
const failures: string[] = [];

// Toasts come and go; a pending link code is a one-off.
const hideAlways = '.notifications-container, .notification { visibility: hidden !important; } [data-testid="outside-sharing-code"] { filter: blur(6px); }';
// Times that change on every run.
const hideTimes = '[data-cell-id="modified"] > *, [data-testid="activity-entry"] time { visibility: hidden !important; }';

const settle = async (page: Page) => {
    await page.waitForLoadState('networkidle', { timeout: 15_000 }).catch(() => {});
    await page.evaluate(() => document.fonts.ready.then(() => undefined)).catch(() => {});
    // Let the last requests render and any fade-in end.
    await page.waitForTimeout(1200);
};

/** The box around a dialog or region, with a margin, inside the window. */
const clipOf = async (page: Page, target: Locator, pad = 16) => {
    const box = await target.boundingBox();
    if (!box) {
        throw new Error('the region to crop to is not on screen');
    }
    const vp = page.viewportSize()!;
    const x = Math.max(0, Math.floor(box.x - pad));
    const y = Math.max(0, Math.floor(box.y - pad));
    return {
        x,
        y,
        width: Math.min(vp.width, Math.ceil(box.x + box.width + pad)) - x,
        height: Math.min(vp.height, Math.ceil(box.y + box.height + pad)) - y,
    };
};

const save = async (page: Page, name: string, lang: Lang, opts: { crop?: Locator; clip?: { x: number; y: number; width: number; height: number }; style?: string } = {}) => {
    await settle(page);
    const file = join(outDir, `${name}-${lang}.png`);
    const clip = opts.clip ?? (opts.crop ? await clipOf(page, opts.crop) : undefined);
    await page.screenshot({ path: file, clip, animations: 'disabled', caret: 'hide', style: `${hideAlways} ${opts.style ?? ''}` });
    taken.push({ name, lang, file });
};

// What each open page showed and was refused, for the job's log when a step fails (the
// artifacts have the screenshots, but a log can be read without downloading anything).
const pages = new Set<Page>();
const trouble = new Map<Page, string[]>();
const watch = (page: Page) => {
    pages.add(page);
    const log = (line: string) => {
        const list = trouble.get(page) ?? [];
        list.push(line.slice(0, 300));
        trouble.set(page, list.slice(-15));
    };
    page.on('pageerror', (e) => log(`page error: ${e.message}`));
    page.on('console', (m) => {
        if (m.type() === 'error' && !/Failed to load resource|favicon|sentry|DevTools/.test(m.text())) {
            log(`console: ${m.text()}`);
        }
    });
    page.on('response', (r) => {
        if (r.status() >= 400 && /\/api\//.test(r.url())) {
            log(`${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`);
        }
    });
    page.on('close', () => pages.delete(page));
};
const explain = async (what: string, lines: string[]) => {
    const out = [`----- help-shots: "${what}" failed`, ...lines.slice(0, 12)];
    for (const p of pages) {
        if (p.isClosed()) {
            continue;
        }
        out.push(`--- page ${p.url()}`, ...(trouble.get(p) ?? []).map((t) => `  ${t}`));
        const dialog = p.getByRole('dialog').filter({ visible: true }).last();
        const main = p.locator('#main-content, main').first();
        const root = (await dialog.count().catch(() => 0)) ? dialog : (await main.count().catch(() => 0)) ? main : p.locator('body');
        const tree = await root.ariaSnapshot({ timeout: 5_000 }).catch(() => '(no snapshot)');
        out.push(...tree.split('\n').slice(0, 70));
    }
    console.log(out.join('\n'));
};

/** One step or picture; a failure is noted with the page as it was, and the run goes on. */
const guard = async (page: Page | undefined, what: string, step: () => Promise<void>) => {
    try {
        await step();
    } catch (e) {
        const lines = String((e as Error)?.message || e).replace(/\u001b\[[0-9;]*m/g, '').split('\n');
        failures.push(`${what}: ${[lines[0], ...lines.filter((l) => /^Locator:/.test(l.trim()))].join(' ').slice(0, 400)}`);
        await explain(what, lines);
        if (page && !page.isClosed()) {
            await page.screenshot({ path: join(outDir, 'failed', `${langs.join('-')}-${what.replace(/\W+/g, '-')}.png`) }).catch(() => {});
            for (let i = 0; i < 3; i++) {
                await page.keyboard.press('Escape').catch(() => {});
            }
        }
    }
};

// ---- the apps ----

const newPage = async (browser: Browser): Promise<{ context: BrowserContext; page: Page }> => {
    const context = await browser.newContext({
        viewport: { width: 1440, height: 900 },
        deviceScaleFactor: 2,
        colorScheme: 'light',
        locale: 'en-US',
        timezoneId: 'Asia/Riyadh',
    });
    const page = await context.newPage();
    watch(page);
    await handleOnboarding(page);
    await handleOrgSetup(page, password);
    return { context, page };
};

const signIn = async (page: Page, user: string) => {
    await page.goto(`${accountURL}/login`);
    await page.locator('#username').fill(user);
    if (!(await page.locator('#password').isVisible())) {
        await page.keyboard.press('Enter');
    }
    await page.locator('#password').fill(password);
    await page.keyboard.press('Enter');
    await page.waitForURL(/\/u\/\d|\/apps/, { timeout: 60_000 });
};

/** Answers the "confirm it's really you" prompt if it shows up. */
const reauth = async (page: Page, timeout = 6000) => {
    const prompt = page.getByRole('dialog').filter({ hasText: 'confirm it’s really you' });
    const button = prompt.getByRole('button', { name: /^(Authenticate|Continue)$/ });
    if (!(await button.waitFor({ timeout }).then(() => true, () => false))) {
        return;
    }
    await prompt.getByPlaceholder('Password').fill(password);
    await button.click();
    await prompt.waitFor({ state: 'detached', timeout: 30_000 });
};

/** The Account app's Language and time page, where the language is chosen. */
const setLanguage = async (page: Page, lang: Lang) => {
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

const openDrive = async (page: Page, path = '/') => {
    await page.goto(`${driveURL}${path}`);
    await expect(page.getByTestId('drive-explorer-row').or(page.getByTestId('toolbar-new-folder')).filter({ visible: true }).first()).toBeVisible({
        timeout: 90_000,
    });
};

const pdf = (title: string): Buffer => {
    const content = `BT /F1 28 Tf 72 700 Td (${title}) Tj ET`;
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

const userRow = (page: Page, address: string) => page.getByRole('row').filter({ hasText: address });

/** A member's actions menu on the Users page (its button is named "... actions ..."). */
const openUserActions = async (page: Page, address: string) => {
    const r = userRow(page, address);
    await expect(r.first()).toBeVisible({ timeout: 60_000 });
    const named = r.getByRole('button', { name: new RegExp(`actions|${words('Open actions dropdown', 'Actions', 'More actions').map(escape).join('|')}`, 'i') });
    await ((await named.count()) ? named.first() : r.getByRole('button').last()).click();
};

const openUsers = async (page: Page) => {
    await page.goto(`${accountURL}/u/0/drive/users-addresses`);
    await expect(userRow(page, email(username)).first()).toBeVisible({ timeout: 60_000 });
};

// ---- setting up, in English ----

/** The organization: an administrator, its watermark, a linked organization. Once per server. */
const setUpOrganization = async (browser: Browser, page: Page) => {
    const others: BrowserContext[] = [];
    await guard(page, 'setup: Lina is an administrator', async () => {
        await openUsers(page);
        await openUserActions(page, email(heirName));
        await page.getByRole('button', { name: /^Edit/ }).first().click();
        const dialog = page.getByRole('dialog').filter({ hasText: 'Edit user' });
        await expect(dialog.locator('#admin-toggle')).toBeAttached({ timeout: 30_000 });
        if (!(await dialog.locator('#admin-toggle').isChecked())) {
            await dialog.locator('label[for=admin-toggle]').first().click();
            // "Change role": are you sure you want to give administrative privileges to this user?
            const confirm = page.getByRole('dialog').getByRole('button', { name: 'Make admin', exact: true });
            if (await confirm.waitFor({ timeout: 10_000 }).then(() => true, () => false)) {
                await confirm.click();
            }
            await reauth(page);
            await expect(dialog.locator('#admin-toggle')).toBeChecked({ timeout: 30_000 });
        }
        await dialog.getByRole('button', { name: 'Save' }).click();
        await reauth(page, 3000);
        await expect(dialog).toBeHidden({ timeout: 30_000 });
    });

    await guard(page, 'setup: the watermark', async () => {
        await page.goto(`${accountURL}/u/0/drive/watermark`);
        const section = page.getByTestId('org-watermark');
        await expect(section.locator('#vd-wm-org-enabled')).toBeAttached({ timeout: 30_000 });
        if (!(await section.locator('#vd-wm-org-enabled').isChecked())) {
            await section.getByText('Watermark shared files').click();
        }
        await section.getByTestId('watermark-text').fill('{email} · {date} {time}');
        await section.getByTestId('org-watermark-save').click();
        await expect(page.getByText('Organization watermark saved').first()).toBeVisible({ timeout: 30_000 });
    });

    await guard(page, 'setup: a linked organization', async () => {
        await page.goto(`${accountURL}/u/0/drive/outside-sharing`);
        await expect(page.getByTestId('outside-sharing-policy')).toBeVisible({ timeout: 30_000 });
        if (await page.getByTestId('outside-sharing-links').filter({ hasText: /Linked/ }).count()) {
            return;
        }
        await page.getByTestId('outside-sharing-new-code').click();
        const code = ((await page.getByTestId('outside-sharing-code').textContent()) || '').trim();
        expect(code).toMatch(/^vdlink-/);
        const other = await newPage(browser);
        others.push(other.context);
        {
            await signIn(other.page, outsiderName);
            // His organization's key is made on its Users page first, as for alice (handleOrgSetup).
            // Once the key is made the app may move on to its dashboard: back to the Users page.
            await expect(async () => {
                await other.page.goto(`${accountURL}/u/0/drive/users-addresses`);
                await expect(userRow(other.page, email(outsiderName)).first()).toBeVisible({ timeout: 30_000 });
            }).toPass({ timeout: 150_000 });
            await other.page.goto(`${accountURL}/u/0/drive/outside-sharing`);
            await expect(other.page.getByTestId('outside-sharing-accept-code')).toBeVisible({ timeout: 60_000 });
            await other.page.getByTestId('outside-sharing-accept-code').fill(code);
            await other.page.getByRole('button', { name: 'Link', exact: true }).click();
            await expect(other.page.getByText('Organizations linked')).toBeVisible({ timeout: 30_000 });
        }
    });
    for (const c of others.splice(0)) {
        await c.close();
    }

    // A shared drive whose holder (bob) is suspended, with an editor (carol) to take it over.
    const holder = await newPage(browser);
    const heir = await newPage(browser);
    await guard(page, 'setup: a shared drive that needs a new manager', async () => {
        const name = demo[langs[0]].sharedDrive;
        sql('UPDATE org_members SET role=2 WHERE user_id=(SELECT id FROM users WHERE name=?)', memberName);
        {
            await signIn(holder.page, memberName);
            await openDrive(holder.page);
            await holder.page.goto(`${driveURL}/shared-drives`);
            await expect(holder.page.getByTestId('shared-drive-new')).toBeVisible({ timeout: 60_000 });
            const driveRow = holder.page.getByTestId('shared-drives').locator('li').filter({ hasText: name });
            if (!(await driveRow.count())) {
                await holder.page.getByTestId('shared-drive-new').click();
                await holder.page.getByTestId('shared-drive-name').fill(name);
                await holder.page.getByTestId('shared-drive-size').fill('5');
                await holder.page.getByTestId('shared-drive-create').click();
                await expect(driveRow).toBeVisible({ timeout: 30_000 });
            }
            await driveRow.getByTestId('shared-drive-share').click();
            const dialog = holder.page.getByRole('dialog');
            const input = dialog.getByPlaceholder(/Add people/).first();
            await expect(input).toBeVisible({ timeout: 30_000 });
            await input.fill(email(heirName));
            await input.press('Enter');
            const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
            if (!(await roleButton.textContent())?.toLowerCase().includes('edit')) {
                await roleButton.click();
                await holder.page.getByRole('button', { name: /^Editor/ }).click();
            }
            await dialog.getByRole('button', { name: 'Share', exact: true }).click();
            await expect(dialog.getByTestId('share-members').filter({ hasText: email(heirName) })).toContainText(/can edit/i, { timeout: 60_000 });

            await signIn(heir.page, heirName);
            await openDrive(heir.page, '/shared-with-me');
            const item = row(heir.page, name);
            await expect(item).toBeVisible({ timeout: 30_000 });
            const accept = item.getByTestId('share-accept-button');
            if (await accept.isVisible().catch(() => false)) {
                await accept.click();
                await expect(accept).toBeHidden({ timeout: 30_000 });
            }
        }
        sql('UPDATE users SET suspended=1 WHERE name=?', memberName);
    });
    await holder.context.close();
    await heir.context.close();

    // Calendar sets up its first calendar on the first visit; its welcome dialogs go here.
    await guard(page, 'setup: Calendar', async () => {
        await page.goto(calendarURL);
        await expect(page.getByTestId('calendar-view:new-event-button').first()).toBeVisible({ timeout: 90_000 });
        await dismissCalendarDialogs(page);
    });
};

/** Folders and files, a share with a colleague, a team: in the language of the pictures. */
const setUpFiles = async (page: Page, lang: Lang) => {
    const d = demo[lang];
    await guard(page, `setup ${lang}: folders and files`, async () => {
        await openDrive(page);
        for (const folder of d.folders) {
            if (await row(page, folder).count()) {
                continue;
            }
            await page.getByTestId('toolbar-new-folder').click();
            await page.getByTestId('input-new-folder-name').fill(folder);
            await page.getByRole('dialog').getByRole('button', { name: 'Create', exact: true }).click();
            await expect(row(page, folder)).toBeVisible({ timeout: 30_000 });
        }
        if (!(await row(page, d.pdf).count())) {
            const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByTestId('toolbar-upload-file').click()]);
            await chooser.setFiles([
                { name: d.pdf, mimeType: 'application/pdf', buffer: pdf(d.pdfTitle) },
                { name: d.image, mimeType: 'image/jpeg', buffer: readFileSync(join(here, 'fixtures', 'photo-may-a.jpg')) },
            ]);
            await expect(row(page, d.pdf)).toBeVisible({ timeout: 60_000 });
            await expect(row(page, d.image)).toBeVisible({ timeout: 60_000 });
            await page.keyboard.press('Escape');
        }
    });

    await guard(page, `setup ${lang}: office files`, async () => {
        await page.goto(`${driveURL}/docs`);
        await expect(page.getByTestId('vd-docs-app')).toBeVisible({ timeout: 60_000 });
        const card = (name: string) => page.getByTestId('vd-docs-file').filter({ has: page.getByTitle(name, { exact: true }) });
        if (await card(d.office.docx).count()) {
            return;
        }
        const templates = join(here, '..', '..', 'web', 'office', 'templates');
        // Several at once are listed, not opened in the editor.
        await page.getByTestId('vd-docs-upload-input').setInputFiles([
            { name: d.office.docx, mimeType: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', buffer: readFileSync(join(templates, 'blank.docx')) },
            { name: d.office.xlsx, mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', buffer: readFileSync(join(templates, 'blank.xlsx')) },
            { name: d.office.pptx, mimeType: 'application/vnd.openxmlformats-officedocument.presentationml.presentation', buffer: readFileSync(join(templates, 'blank.pptx')) },
        ]);
        await expect(card(d.office.pptx)).toBeVisible({ timeout: 60_000 });
    });

    await guard(page, `setup ${lang}: a folder shared with a colleague`, async () => {
        await openDrive(page);
        await selectOnly(row(page, d.shared));
        await page.getByTestId('toolbar-share-link').click();
        const dialog = page.getByRole('dialog');
        const input = dialog.getByPlaceholder(/Add people/).first();
        await expect(input).toBeVisible({ timeout: 30_000 });
        const member = dialog.getByTestId('share-members').filter({ hasText: email(heirName) });
        if (!(await member.count())) {
            await input.fill(email(heirName));
            await input.press('Enter');
            const roleButton = dialog.getByRole('button', { name: /^can (view|edit)$/i }).first();
            if (!(await roleButton.textContent())?.toLowerCase().includes('view')) {
                await roleButton.click();
                await page.getByRole('button', { name: /^Viewer/ }).click();
            }
            await dialog.getByRole('button', { name: 'Share', exact: true }).click();
            await expect(member).toContainText(/can view/i, { timeout: 60_000 });
        }
        await page.keyboard.press('Escape');
    });

    await guard(page, `setup ${lang}: a team`, async () => {
        await page.goto(`${driveURL}/people`);
        await expect(page.getByTestId('vd-contacts-app')).toBeVisible({ timeout: 60_000 });
        await page.getByRole('tab', { name: /Groups/ }).click();
        await expect(page.getByTestId('groups:add-group')).toBeVisible({ timeout: 30_000 });
        if (await page.getByText(d.team, { exact: true }).count()) {
            return;
        }
        await page.getByTestId('groups:add-group').click();
        await page.locator('#contactGroupName').fill(d.team);
        await page.getByTestId('create-group:team').check({ force: true });
        for (const who of [heirName]) {
            await page.locator('#contactGroupEmail').fill(who);
            await page.getByText(`${email(who)}>`).first().click();
        }
        await page.getByTestId('create-group:save').click();
        await expect(page.getByText(d.team).first()).toBeVisible({ timeout: 30_000 });
    });
};

const dismissCalendarDialogs = async (page: Page) => {
    const pattern = exactly('Close', 'Got it', 'Skip', 'Cancel', 'Continue', 'Get started', 'Next', 'Done', 'Keep current time zone', 'No', 'Not now');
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

// ---- the pictures, page by page (web/help/pages/<lang>/...) ----

const shots: { name: string; take: (page: Page, lang: Lang) => Promise<void> }[] = [
    {
        // staff/getting-started: the app switcher in the top bar.
        name: 'staff-app-switcher',
        take: async (page, lang) => {
            await openDrive(page);
            await page.getByTestId('vd-app-switcher').filter({ visible: true }).first().click();
            const menu = page.locator('.vd-switcher');
            await expect(menu).toBeVisible();
            await settle(page);
            const box = (await menu.boundingBox())!;
            // The top bar across the window, down to the bottom of the open switcher.
            await save(page, 'staff-app-switcher', lang, { style: hideTimes, clip: { x: 0, y: 0, width: 1440, height: Math.min(900, Math.ceil(box.y + box.height + 24)) } });
            await page.keyboard.press('Escape');
        },
    },
    {
        // staff/files: the Drive sidebar and file list.
        name: 'staff-drive-sidebar',
        take: async (page, lang) => {
            await openDrive(page);
            await expect(row(page, demo[lang].folders[0])).toBeVisible({ timeout: 30_000 });
            await save(page, 'staff-drive-sidebar', lang, { style: hideTimes });
        },
    },
    {
        // staff/sharing: the share dialog, with a colleague added as a viewer.
        name: 'staff-share-dialog',
        take: async (page, lang) => {
            await openDrive(page);
            await selectOnly(row(page, demo[lang].shared));
            await page.getByTestId('toolbar-share-link').click();
            const dialog = page.getByRole('dialog').filter({ has: page.getByTestId('share-members') }).first();
            await expect(dialog.getByTestId('share-members').filter({ hasText: email(heirName) })).toBeVisible({ timeout: 60_000 });
            await save(page, 'staff-share-dialog', lang, { crop: dialog });
            await page.keyboard.press('Escape');
        },
    },
    {
        // staff/contacts-and-teams: a contact group shared with its members as a team.
        name: 'staff-team-group',
        take: async (page, lang) => {
            await page.goto(`${driveURL}/people`);
            await expect(page.getByTestId('vd-contacts-app')).toBeVisible({ timeout: 60_000 });
            const groups = page.getByRole('tab', { name: startsWith('Groups') });
            await ((await groups.count()) ? groups.first() : page.getByRole('tab').nth(1)).click();
            await expect(page.getByText(demo[lang].team).first()).toBeVisible({ timeout: 30_000 });
            await save(page, 'staff-team-group', lang);
        },
    },
    {
        // staff/activity: the Activity page with its filters.
        name: 'staff-activity',
        take: async (page, lang) => {
            await page.goto(`${driveURL}/activity`);
            await expect(page.getByTestId('activity-entry').first()).toBeVisible({ timeout: 60_000 });
            await save(page, 'staff-activity', lang, { style: hideTimes });
        },
    },
    {
        // staff/documents: the Docs page.
        name: 'staff-docs-home',
        take: async (page, lang) => {
            await page.goto(`${driveURL}/docs`);
            await expect(page.getByTestId('vd-docs-app')).toBeVisible({ timeout: 60_000 });
            await expect(page.getByTestId('vd-docs-file').first()).toBeVisible({ timeout: 60_000 });
            await save(page, 'staff-docs-home', lang, { style: hideTimes });
        },
    },
    {
        // staff/calendar: an event with participants (the new event dialog, not saved).
        name: 'staff-calendar-event',
        take: async (page, lang) => {
            await page.goto(`${calendarURL}/week`);
            const create = page.getByTestId('calendar-view:new-event-button').first();
            await expect(create).toBeVisible({ timeout: 90_000 });
            await dismissCalendarDialogs(page);
            const title = page.getByPlaceholder(exactly('Add title')).first();
            await expect(async () => {
                if (!(await page.getByTestId('create-event-modal:save').isVisible())) {
                    await create.click({ timeout: 5_000 });
                }
                await expect(title).toBeVisible({ timeout: 5_000 });
            }).toPass({ timeout: 60_000 });
            await title.fill(demo[lang].event);
            const participants = page.getByTestId('participants-input');
            for (const who of [heirName, outsiderName]) {
                await participants.fill(email(who));
                await participants.press('Enter');
                await expect(page.getByTitle(new RegExp(escape(email(who)))).first()).toBeVisible({ timeout: 15_000 });
            }
            const dialog = page.getByRole('dialog').filter({ has: page.getByTestId('create-event-modal:save') }).first();
            await save(page, 'staff-calendar-event', lang, { crop: dialog });
            // Not saved: the next page is loaded over it.
            page.once('dialog', (d) => void d.accept());
        },
    },
    {
        // admin/getting-started: the Overview page.
        name: 'admin-overview',
        take: async (page, lang) => {
            await page.goto(`${accountURL}/u/0/drive/organization-overview`);
            await expect(page.getByTestId('org-overview-cards')).toBeVisible({ timeout: 60_000 });
            await save(page, 'admin-overview', lang);
        },
    },
    {
        // admin/members: the Users page, with a member's actions menu open.
        name: 'admin-users-list',
        take: async (page, lang) => {
            await openUsers(page);
            await expect(userRow(page, email(heirName)).first()).toBeVisible();
            await openUserActions(page, email(heirName));
            await expect(page.getByRole('button', { name: startsWith('Edit') }).first()).toBeVisible({ timeout: 15_000 });
            await save(page, 'admin-users-list', lang);
            await page.keyboard.press('Escape');
        },
    },
    {
        // admin/roles: the Edit user dialog, with the administrator setting and roles.
        name: 'admin-edit-user-roles',
        take: async (page, lang) => {
            await openUsers(page);
            await openUserActions(page, email(heirName));
            await page.getByRole('button', { name: startsWith('Edit') }).first().click();
            const dialog = page.getByRole('dialog').filter({ has: page.locator('#admin-toggle') }).first();
            await expect(dialog).toBeVisible({ timeout: 30_000 });
            await save(page, 'admin-edit-user-roles', lang, { crop: dialog });
            await page.keyboard.press('Escape');
        },
    },
    {
        // admin/audit-log: the Activity monitor, with the organization's events.
        name: 'admin-activity-monitor',
        take: async (page, lang) => {
            await page.goto(`${accountURL}/u/0/drive/activity-monitor`);
            await expect(page.getByRole('tab').first()).toBeVisible({ timeout: 60_000 });
            const tab = page.getByRole('tab', { name: exactly('Organization') });
            await ((await tab.count()) ? tab.first() : page.getByRole('tab').first()).click();
            await save(page, 'admin-activity-monitor', lang);
        },
    },
    {
        // admin/single-sign-on: the Single sign-on page, with the provider's details.
        name: 'admin-sso-page',
        take: async (page, lang) => {
            await page.goto(`${accountURL}/u/0/drive/single-sign-on`);
            await expect(page.getByTestId('org-sso-domain').or(page.getByTestId('org-sso-none')).first()).toBeVisible({ timeout: 60_000 });
            await save(page, 'admin-sso-page', lang);
        },
    },
    {
        // admin/sharing-policies: the Outside sharing page.
        name: 'admin-outside-sharing',
        take: async (page, lang) => {
            await page.goto(`${accountURL}/u/0/drive/outside-sharing`);
            await expect(page.getByTestId('outside-sharing-policy')).toBeVisible({ timeout: 60_000 });
            await save(page, 'admin-outside-sharing', lang);
        },
    },
    {
        // admin/sharing-policies: the organization's Watermark page, with its preview.
        name: 'admin-watermark',
        take: async (page, lang) => {
            await page.goto(`${accountURL}/u/0/drive/watermark`);
            const section = page.getByTestId('org-watermark');
            await expect(section).toBeVisible({ timeout: 60_000 });
            const sample = section.getByTestId('watermark-sample');
            if (await sample.count()) {
                await sample.first().scrollIntoViewIfNeeded();
            }
            await save(page, 'admin-watermark', lang);
        },
    },
    {
        // admin/leavers: Needs a new manager, on the Shared drives page.
        name: 'admin-shared-drives-needs-manager',
        take: async (page, lang) => {
            await openDrive(page);
            await page.goto(`${driveURL}/shared-drives`);
            await expect(page.getByTestId('orphaned-share').first()).toBeVisible({ timeout: 60_000 });
            await save(page, 'admin-shared-drives-needs-manager', lang);
        },
    },
];

// ---- the run ----

const served = (app: string, path: string) =>
    new Promise<boolean>((done) => {
        http.get({ host: '127.0.0.1', port, path, headers: { host: `${app}.${domain}:${port}` } }, (res) => {
            res.resume();
            done(res.statusCode === 200);
        }).on('error', () => done(false));
    });

test.describe.configure({ mode: 'serial' });
test.use({ actionTimeout: 20_000 });
test.skip(process.env.HELP_SHOTS !== '1', 'screenshots for the help pages: set HELP_SHOTS=1');
test.skip(!username || !password, 'set E2E_USERNAME and E2E_PASSWORD');

let session: { context: BrowserContext; page: Page } | undefined;

test.beforeAll(async ({ browser }) => {
    test.setTimeout(180_000);
    const ok = (await served('account', '/login')) && (await served('calendar', '/')) && (await served('drive', '/'));
    test.skip(!ok, 'needs the Account app, Drive in SSO mode and Calendar (E2E_BUILD_ACCOUNT=1 E2E_BUILD_CALENDAR=1)');
    test.skip(!existsSync(db), `needs the server's database at ${db} (E2E_DATA)`);
    mkdirSync(join(outDir, 'failed'), { recursive: true });
    nameEverything(langs[0]);
    operatorSetup(langs[0]);
    session = await newPage(browser);
    await signIn(session.page, username);
    await setLanguage(session.page, 'en');
});

test.afterAll(async () => {
    test.setTimeout(60_000);
    if (session) {
        await setLanguage(session.page, 'en').catch(() => {});
        await session.context.close().catch(() => {});
    }
    mkdirSync(outDir, { recursive: true });
    writeFileSync(
        join(outDir, `shots-${langs.join('-')}.json`),
        JSON.stringify({ taken: new Date().toISOString(), shots: taken.map((s) => `${s.name}-${s.lang}.png`), failures }, null, 2)
    );
});

test('set up the organization (in English)', async ({ browser }) => {
    test.setTimeout(600_000);
    // The organization's key is made on the first visit to its pages (handleOrgSetup).
    await guard(session!.page, 'setup: the organization key', () => openUsers(session!.page));
    await setUpOrganization(browser, session!.page);
});

for (const lang of langs) {
    test(`${lang}: the demo files`, async () => {
        test.setTimeout(600_000);
        const { page } = session!;
        nameEverything(lang);
        await setLanguage(page, 'en');
        await setUpFiles(page, lang);
    });

    test(`${lang}: the pictures`, async () => {
        test.setTimeout(900_000);
        const { page } = session!;
        await setLanguage(page, lang);
        for (const shot of shots) {
            await guard(page, `${shot.name}-${lang}`, () => shot.take(page, lang));
        }
        await expect(page.locator('html')).toHaveAttribute('dir', lang === 'ar' ? 'rtl' : 'ltr');
    });
}

test('every picture was taken', () => {
    expect(failures).toEqual([]);
    expect(taken.map((s) => `${s.name}-${s.lang}`).sort()).toEqual(langs.flatMap((l) => shots.map((s) => `${s.name}-${l}`)).sort());
});
