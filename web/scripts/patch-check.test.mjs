// node --test web/scripts/patch-check.test.mjs
import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import { readExpected, unexpected } from './patch-check.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const repo = join(here, '../..');
const check = join(here, 'patch-check.mjs');
const listFile = join(repo, 'web/expected-skips.txt');

const list = `# comment
[drive]
# why
pqc-default: warning: a.ts: x not found, skipped
key-transparency: CT log list not fetched (*); keeping the one from *

[docs]
crypto-profile: warning: b.ts: y not found, skipped
`;

test('entries are read per build', () => {
    assert.deepEqual(readExpected(list, 'drive'), [
        'pqc-default: warning: a.ts: x not found, skipped',
        'key-transparency: CT log list not fetched (*); keeping the one from *',
    ]);
    assert.deepEqual(readExpected(list, 'docs'), ['crypto-profile: warning: b.ts: y not found, skipped']);
    assert.deepEqual(readExpected(list, 'deps'), []);
    assert.throws(() => readExpected('a line\n[drive]\n', 'drive'), /before the first \[scope\]/);
});

test('a listed line passes, anything else does not', () => {
    const drive = readExpected(list, 'drive');
    assert.deepEqual(unexpected('pqc-default: warning: a.ts: x not found, skipped\n', drive), []);
    assert.deepEqual(unexpected('key-transparency: CT log list not fetched (fetch failed); keeping the one from 2026-11-07\n', drive), []);
    // A docs entry does not hold for drive, and a partial line is no match.
    assert.deepEqual(unexpected('crypto-profile: warning: b.ts: y not found, skipped', drive), ['crypto-profile: warning: b.ts: y not found, skipped']);
    assert.deepEqual(unexpected('pqc-default: warning: a.ts: x not found, skipped twice', drive), ['pqc-default: warning: a.ts: x not found, skipped twice']);
    // Regex characters in an entry are literal.
    assert.deepEqual(unexpected('pqc-default: warning: aXts: x not found, skipped', drive), ['pqc-default: warning: aXts: x not found, skipped']);
});

test("Node's own runtime notices and blank lines are not patch lines", () => {
    const stderr = '\n(node:1234) ExperimentalWarning: something\n(Use `node --trace-warnings ...` to show where the warning was created)\n   \n';
    assert.deepEqual(unexpected(stderr, []), []);
});

const run = (scope, stderr, env = {}) => {
    const dir = mkdtempSync(join(tmpdir(), 'patch-check-'));
    writeFileSync(join(dir, 'list'), list);
    writeFileSync(join(dir, 'err'), stderr);
    return spawnSync(process.execPath, [check, join(dir, 'list'), scope, join(dir, 'err')], {
        encoding: 'utf8',
        env: { ...process.env, WEB_PATCH_SKIPS: '', ...env },
    });
};

test('the command fails on an unlisted line, and only warns with WEB_PATCH_SKIPS=warn', () => {
    assert.equal(run('drive', 'pqc-default: warning: a.ts: x not found, skipped\n').status, 0);
    const bad = run('drive', 'session-limit: x.tsx: not patched, the code changed\n');
    assert.equal(bad.status, 1);
    assert.match(bad.stderr, /session-limit: x\.tsx: not patched, the code changed/);
    assert.match(bad.stderr, /under \[drive\] in web\/expected-skips\.txt/);
    assert.equal(run('drive', 'session-limit: x.tsx: not patched, the code changed\n', { WEB_PATCH_SKIPS: 'warn' }).status, 0);
});

test('a missing list lets nothing through', () => {
    const dir = mkdtempSync(join(tmpdir(), 'patch-check-'));
    writeFileSync(join(dir, 'err'), 'pqc-default: warning: a.ts: x not found, skipped\n');
    const r = spawnSync(process.execPath, [check, join(dir, 'missing'), 'drive', join(dir, 'err')], { encoding: 'utf8' });
    assert.equal(r.status, 1);
});

// web/expected-skips.txt itself: short, every entry explained, and no security patch excused in
// the builds customers run.
test('web/expected-skips.txt: known builds, a reason for every entry, no security patch in Drive', () => {
    const text = readFileSync(listFile, 'utf8');
    const scopes = new Set();
    let explained = false;
    for (const raw of text.split('\n')) {
        const line = raw.trimEnd();
        const header = line.match(/^\[([\w+-]+)\]$/);
        if (header) {
            scopes.add(header[1]);
            explained = false;
        } else if (line.startsWith('#')) {
            explained = true;
        } else if (line !== '') {
            assert.ok(explained, `no comment saying why before: ${line}`);
        }
    }
    for (const scope of scopes) assert.ok(['drive', 'drive+brand', 'docs', 'docs+brand'].includes(scope), `unknown build [${scope}]`);
    // The patches that keep keys, sessions and sign-in codes safe may never be skipped where
    // customers run the code.
    const security = /^(pqc-default|crypto-profile|link-email-codes|session-limit|org-sessions|org-sso|org-signin|member-2fa-reset|twofactor-setup-redirect|csp-fixes|watermark|outside-sharing):/;
    for (const scope of ['drive', 'drive+brand', 'deps', 'deps+brand']) {
        for (const entry of readExpected(text, scope)) assert.doesNotMatch(entry, security, `[${scope}] excuses a security patch: ${entry}`);
        // key-transparency may only skip the CT log list download, which it polices itself.
        for (const entry of readExpected(text, scope).filter((e) => e.startsWith('key-transparency:'))) {
            assert.equal(entry, 'key-transparency: CT log list not fetched (*); keeping the one from *');
        }
    }
    const total = [...scopes].reduce((n, s) => n + readExpected(text, s).length, 0);
    assert.ok(total <= 12, `${total} expected skips: fix patches rather than grow the list`);
});

test('patch_step stops on an unlisted skip and passes a listed one', () => {
    const dir = mkdtempSync(join(tmpdir(), 'patch-step-'));
    const fake = join(dir, 'fake');
    execFileSync('mkdir', ['-p', join(fake, 'web/scripts')]);
    execFileSync('cp', [check, join(fake, 'web/scripts/')]);
    writeFileSync(join(fake, 'web/expected-skips.txt'), '[drive]\n# ok\nfine: skipped\n');
    const sh = (line) =>
        spawnSync('bash', ['-c', `set -euo pipefail; source "${join(repo, 'web/build-deps.sh')}"; repo="${fake}"; patch_scope=drive; ${line}; echo after`], {
            encoding: 'utf8',
            env: { ...process.env, WEB_PATCH_SKIPS: '', BRAND_DOMAIN: '' },
        });
    const ok = sh(`patch_step node -e 'console.warn("fine: skipped")'`);
    assert.equal(ok.status, 0, ok.stderr);
    assert.match(ok.stdout, /after/);
    const bad = sh(`patch_step node -e 'console.warn("pqc-default: warning: moved, skipped")'`);
    assert.equal(bad.status, 1);
    assert.doesNotMatch(bad.stdout, /after/);
    assert.match(bad.stderr, /pqc-default: warning: moved, skipped/);
    // A patch that fails on its own keeps its exit status.
    const failed = sh(`patch_step node -e 'process.exit(3)'`);
    assert.equal(failed.status, 3);
    // With BRAND_DOMAIN the build is drive+brand, where the [drive] entry does not hold.
    const brand = spawnSync('bash', ['-c', `set -euo pipefail; source "${join(repo, 'web/build-deps.sh')}"; repo="${fake}"; patch_scope=drive; patch_step node -e 'console.warn("fine: skipped")'`], {
        encoding: 'utf8',
        env: { ...process.env, WEB_PATCH_SKIPS: '', BRAND_DOMAIN: 'example.org' },
    });
    assert.equal(brand.status, 1);
    assert.match(brand.stderr, /\[drive\+brand\]/);
});
