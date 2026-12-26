import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const web = join(dirname(fileURLToPath(import.meta.url)), '../..');
const ours = JSON.parse(readFileSync(join(web, 'locales/ar_SA.json'), 'utf8')).contexts;

// ttag looks a message up by its template with each ${...} written as "${ expr }".
// A patch script holds the message in a template literal, so ${ is written \${ there.
const norm = (s: string) => s.replace(/\\\$\{/g, '${').replace(/\$\{\s*([^}]*?)\s*\}/g, '${ $1 }');
const placeholders = (s: string) => (s.match(/\$\{ [^}]* \}/g) || []).sort();

// Every message of vaultdrive's own pages and patches: c('vd:...').t`...`, .jt`...` and
// .ngettext(msgid`...`, ...). The patch scripts hold the same calls with escaped backticks.
const used = () => {
    const found = new Map<string, string>();
    const walk = (dir: string) => {
        for (const name of readdirSync(dir)) {
            const path = join(dir, name);
            if (name === 'node_modules' || name === 'test' || name === 'locales') {
                continue;
            }
            if (statSync(path).isDirectory()) {
                walk(path);
            } else if (/\.(tsx?|mjs|js)$/.test(name)) {
                const text = readFileSync(path, 'utf8');
                const calls = [
                    /c\('(vd:[^']+)'\)\s*\.(?:t|jt)\\?`((?:[^`\\]|\\[^`])*)\\?`/g,
                    /c\('(vd:[^']+)'\)\s*\.ngettext\(\s*msgid\\?`((?:[^`\\]|\\[^`])*)\\?`/g,
                ];
                for (const re of calls) {
                    for (const m of text.matchAll(re)) {
                        found.set(`${m[1]}\u0004${norm(m[2])}`, path.slice(web.length + 1));
                    }
                }
            }
        }
    };
    walk(web);
    return found;
};

test("every message on vaultdrive's own pages has an Arabic translation", () => {
    const messages = used();
    assert.ok(messages.size > 200, `only ${messages.size} messages found`);
    const missing = [];
    for (const [key, file] of messages) {
        const [ctx, id] = key.split('\u0004');
        if (!ours[ctx]?.[id]?.some((f: string) => f)) {
            missing.push(`${file}: ${ctx} "${id}"`);
        }
    }
    assert.deepEqual(missing, []);
});

// vaultdrive's own components (not the patch scripts, which reuse Proton's messages in Proton's
// code) may use Proton's contexts too; their messages must be in web/locales as well, since no
// Proton catalogue has most of them (add-arabic.mjs gives every app all of web/locales).
const usedByComponents = () => {
    const found = new Map<string, string>();
    const walk = (dir: string) => {
        for (const name of readdirSync(dir)) {
            const path = join(dir, name);
            if (['node_modules', 'test', 'locales', 'scripts'].includes(name)) {
                continue;
            }
            if (statSync(path).isDirectory()) {
                walk(path);
            } else if (/\.(tsx?|js)$/.test(name)) {
                const text = readFileSync(path, 'utf8');
                for (const m of text.matchAll(/c\('([^']+)'\)\s*\.(?:t|jt)`((?:[^`\\]|\\[^`])*)`/g)) {
                    if (!m[1].startsWith('vd:')) {
                        found.set(`${m[1]}\u0004${norm(m[2])}`, path.slice(web.length + 1));
                    }
                }
            }
        }
    };
    walk(web);
    return found;
};

test("every message of vaultdrive's own components, in any context, has an Arabic translation", () => {
    const messages = usedByComponents();
    assert.ok(messages.size > 20, `only ${messages.size} messages found`);
    const missing = [];
    for (const [key, file] of messages) {
        const [ctx, id] = key.split('\u0004');
        if (!ours[ctx]?.[id]?.some((f: string) => f)) {
            missing.push(`${file}: ${ctx} "${id}"`);
        }
    }
    assert.deepEqual(missing, []);
});

test('Arabic translations keep the placeholders of their message', () => {
    const broken = [];
    for (const [key] of used()) {
        const [ctx, id] = key.split('\u0004');
        const forms: string[] = ours[ctx]?.[id] || [];
        const want = placeholders(id);
        for (const form of forms) {
            const got = placeholders(form);
            // A plural form may leave the number out ("one share"), never add or rename one.
            const ok = forms.length === 1 ? got.join() === want.join() : got.every((p) => want.includes(p));
            if (!ok) {
                broken.push(`${ctx} "${id}" -> "${form}"`);
            }
        }
    }
    assert.deepEqual(broken, []);
});

test('add-arabic gives each app the messages of the vaultdrive pages it shows', () => {
    const root = mkdtempSync(join(tmpdir(), 'vd-arabic-'));
    try {
        for (const app of ['account', 'drive']) {
            const dir = join(root, 'applications', app, 'locales');
            mkdirSync(join(dir, 'config'), { recursive: true });
            writeFileSync(join(dir, 'fr_FR.json'), JSON.stringify({ contexts: { Action: { Save: ['Enregistrer'] } } }));
            writeFileSync(join(dir, 'config/locales.json'), JSON.stringify({ fr_FR: 'Français' }));
            if (app === 'account') {
                writeFileSync(join(dir, 'ar_SA.json'), JSON.stringify({ headers: {}, contexts: { Action: { Save: ['حفظ'] } } }));
                writeFileSync(join(dir, 'config/locales.json'), JSON.stringify({ fr_FR: 'Français', ar_SA: 'العربية' }));
            }
        }
        // The shared package every app imports, where the Western digits are loaded first.
        mkdirSync(join(root, 'packages/shared/lib/i18n'), { recursive: true });
        writeFileSync(join(root, 'packages/shared/lib/i18n.ts'), "import { enUSLocale } from './i18n/dateFnLocales';\n\nexport let dateLocale = enUSLocale;\n");
        execFileSync(process.execPath, [join(web, 'scripts/add-arabic.mjs'), root, 'account', 'drive'], { stdio: 'pipe' });
        // Called, not only imported: @proton/shared is "sideEffects": false.
        const i18n = readFileSync(join(root, 'packages/shared/lib/i18n.ts'), 'utf8');
        assert.match(i18n, /^import \{ vdWesternDigits \} from '\.\/i18n\/vdWesternDigits';\n/);
        assert.match(i18n, /\nvdWesternDigits\(\);\n/);
        assert.ok(readFileSync(join(root, 'packages/shared/lib/i18n/vdWesternDigits.ts'), 'utf8').includes("numberingSystem: 'latn'"));
        const contexts = (app: string) =>
            Object.keys(JSON.parse(readFileSync(join(root, 'applications', app, 'locales/ar_SA.json'), 'utf8')).contexts);
        const account = contexts('account');
        const drive = contexts('drive');
        // The organization's Watermark, single sign-on, Outside sharing and policy pages are Account's.
        for (const ctx of ['vd:Watermark', 'vd:OrgSSO', 'vd:OutsideSharing', 'vd:OrgOverview', 'vd:OrgSetup', 'vd:OrgPolicies']) {
            assert.ok(account.includes(ctx), `account lacks ${ctx}`);
        }
        // Drive's sharing dialog has the Watermark section.
        for (const ctx of ['vd:Watermark', 'vd:Activity', 'vd:SharedDrives', 'vd:Office', 'vd:OrgSetup']) {
            assert.ok(drive.includes(ctx), `drive lacks ${ctx}`);
        }
        // Messages of our own components in Proton's contexts reach the apps too.
        const messages = (app: string) => JSON.parse(readFileSync(join(root, 'applications', app, 'locales/ar_SA.json'), 'utf8')).contexts;
        for (const app of ['account', 'drive']) {
            assert.ok(messages(app).Label?.['Require an email code'], `${app} lacks a component message`);
            // ttag refuses (and the build stops on) two messages of one context that differ only in
            // their placeholders' names.
            for (const [ctx, msgs] of Object.entries(messages(app))) {
                const seen = new Map<string, string>();
                for (const id of Object.keys(msgs as object)) {
                    const shape = id.replace(/\$\{[^}]*\}/g, '${}');
                    assert.ok(!seen.has(shape), `${app} ${ctx}: "${id}" and "${seen.get(shape)}" have one shape`);
                    seen.set(shape, id);
                }
            }
        }
    } finally {
        rmSync(root, { recursive: true, force: true });
    }
});
