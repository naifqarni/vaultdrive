import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

// @ts-ignore: plain ESM script
import { apply, copies, keepImports, patches, vd } from '../../scripts/settings-look.mjs';

const web = join(dirname(fileURLToPath(import.meta.url)), '../..');
const repo = join(web, '..');
const ar = JSON.parse(readFileSync(join(web, 'locales/ar_SA.json'), 'utf8')).contexts;
const norm = (s: string) => s.replace(/\$\{\s*([^}]*?)\s*\}/g, '${ $1 }');

// The messages of the patches (built by vd()) and of the copied components.
const messages = (): { ctx: string; id: string; where: string }[] => {
    const out: { ctx: string; id: string; where: string }[] = [];
    for (const [file, , to] of patches as [string, string, string, string][]) {
        for (const m of to.matchAll(/c\('(vd:[^']+)'\)\.t`([^`]*)`/g)) {
            out.push({ ctx: m[1], id: norm(m[2]), where: file });
        }
    }
    for (const [ours] of copies as [string, string][]) {
        if (!ours.endsWith('.tsx') && !ours.endsWith('.ts')) {
            continue;
        }
        const text = readFileSync(join(web, 'settings-look', ours), 'utf8');
        for (const re of [/c\('(vd:[^']+)'\)\s*\.t`([^`]*)`/g, /c\('(vd:[^']+)'\)\s*\.ngettext\(\s*msgid`([^`]*)`/g]) {
            for (const m of text.matchAll(re)) {
                out.push({ ctx: m[1], id: norm(m[2]), where: ours });
            }
        }
    }
    return out;
};

test('vd() writes a vd:Settings message', () => {
    assert.equal(vd('Sign out'), "c('vd:Settings').t`Sign out`");
});

test('every message the Settings look adds has an Arabic translation', () => {
    const all = messages();
    assert.ok(all.length > 150, `only ${all.length} messages found`);
    const missing = all.filter(({ ctx, id }) => !ar[ctx]?.[id]?.some((f: string) => f)).map((m) => `${m.where}: ${m.ctx} "${m.id}"`);
    assert.deepEqual(missing, []);
});

test('the event-name table holds every name the server writes into the log', () => {
    const table = readFileSync(join(web, 'settings-look/components/vdEventNames.ts'), 'utf8');
    const known = new Set([...table.matchAll(/^\s+("(?:[^"\\]|\\.)*"): c\('vd:Events'\)\.t`([^`]*)`,$/gm)].map((m) => {
        assert.equal(JSON.parse(m[1]), m[2], 'key and message match');
        return m[2];
    }));
    const server = join(repo, 'internal/server');
    const names = [
        ...readFileSync(join(server, 'org_events.go'), 'utf8').matchAll(/^\s+"[a-z_.]+":\s+\{"([^"]+)",\s*\d+\}/gm),
    ].map((m) => m[1]);
    const logs = readFileSync(join(server, 'account_logs.go'), 'utf8');
    const block = logs.slice(logs.indexOf('var authLogDescriptions'), logs.indexOf('\n}\n', logs.indexOf('var authLogDescriptions')));
    names.push(...[...block.matchAll(/\d+:\s+"([^"]+)"/g)].map((m) => m[1]));
    assert.ok(names.length > 100, `only ${names.length} server names found`);
    assert.deepEqual(names.filter((n) => !known.has(n)), []);
});

test('patching twice changes nothing, and a moved upstream is reported', () => {
    assert.equal(apply('a OLD b', 'OLD', 'NEW'), 'a NEW b');
    assert.equal(apply('a NEW b', 'OLD', 'NEW'), 'a NEW b');
    assert.equal(apply('a b', 'OLD', 'NEW'), null);
    for (const [file, from, to, what] of patches as [string, string, string, string][]) {
        assert.notEqual(from, to, `${file}: ${what}`);
    }
});

test('an import the patched text no longer uses is kept in use', () => {
    const before = "import { BRAND_NAME } from 'x';\nimport type { T } from 'y';\nconst a = `${BRAND_NAME}`; let t: T;\n";
    const after = "import { BRAND_NAME } from 'x';\nimport type { T } from 'y';\nconst a = 'FSS'; let t: T;\n";
    assert.match(keepImports(before, after), /void BRAND_NAME;\n$/);
    assert.equal(keepImports(before, before), before);
});

test('the copied files exist', () => {
    for (const [ours] of copies as [string, string][]) {
        assert.ok(existsSync(join(web, 'settings-look', ours)), ours);
    }
});

test('every patch target is in the pinned client', { skip: !process.env.WEBCLIENTS_SRC }, () => {
    const moved = [];
    for (const [file, from, to, what] of patches as [string, string, string, string][]) {
        const text = readFileSync(join(process.env.WEBCLIENTS_SRC as string, file), 'utf8');
        if (apply(text, from, to) === null) {
            moved.push(`${file}: ${what}`);
        }
    }
    assert.deepEqual(moved, []);
});
