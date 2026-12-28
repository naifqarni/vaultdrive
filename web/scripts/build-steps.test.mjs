// The browser tests build the web apps with the shipped image's steps, and the two cannot drift
// apart: every patch of Proton's WebClients is applied in web/build-steps.sh (or the install
// half in web/build-deps.sh), which web/build.sh (web/Dockerfile) and the e2e builds
// (e2e/scripts/build-client.sh, build-docs.sh) all call. A patch run by one build only, a new
// web/scripts/*.mjs that no build runs, or a cache key that misses the scripts fails here.
//
//   node --test web/scripts/build-steps.test.mjs
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const repo = join(dirname(fileURLToPath(import.meta.url)), '../..');
const read = (file) => readFileSync(join(repo, file), 'utf8');
// Shell code without its comments (a comment may name a script without running it).
const code = (file) =>
    read(file)
        .split('\n')
        .filter((line) => !/^\s*#/.test(line))
        .join('\n');

const steps = code('web/build-steps.sh');
const deps = code('web/build-deps.sh');
const image = code('web/build.sh');
const e2eClient = code('e2e/scripts/build-client.sh');
const e2eDocs = code('e2e/scripts/build-docs.sh');

// Scripts in web/scripts that are not patches of the checkout: checks and their tests.
const notPatches = new Set(['csp-inline.mjs', 'patch-check.mjs']);

// Every `node .../<dir>/<name>.mjs` a shell file runs.
const runs = (text, dir) => [...text.matchAll(new RegExp(`node "\\$(?:repo|here)(?:/\\.\\.)?/${dir}/([\\w.-]+\\.mjs)"`, 'g'))].map((m) => m[1]);

test('no build applies a patch of its own: all are in web/build-steps.sh or web/build-deps.sh', () => {
    for (const [file, text] of [
        ['web/build.sh', image],
        ['e2e/scripts/build-client.sh', e2eClient],
        ['e2e/scripts/build-docs.sh', e2eDocs],
    ]) {
        assert.deepEqual(runs(text, 'web/scripts'), [], `${file} runs web/scripts patches itself`);
        assert.deepEqual(runs(text, 'scripts'), [], `${file} runs e2e/scripts patches itself`);
        assert.deepEqual(runs(text, 'e2e/scripts'), [], `${file} runs e2e/scripts patches itself`);
    }
});

test('the image and the browser tests call the same steps', () => {
    for (const [file, text] of [
        ['web/build.sh', image],
        ['e2e/scripts/build-client.sh', e2eClient],
        ['e2e/scripts/build-docs.sh', e2eDocs],
    ]) {
        assert.match(text, /source "\$repo\/web\/build-deps\.sh"/, `${file} sources web/build-deps.sh`);
        assert.match(text, /source "\$repo\/web\/build-steps\.sh"/, `${file} sources web/build-steps.sh`);
    }
    // Drive, Account and Calendar: the same checkout and packages, then the same patches.
    for (const [file, text] of [
        ['web/build.sh', image],
        ['e2e/scripts/build-client.sh', e2eClient],
    ]) {
        assert.match(text, /^\s*drive_deps\b/m, `${file} runs drive_deps`);
        assert.match(text, /^\s*drive_patches "\$src"/m, `${file} runs drive_patches`);
    }
    // Docs: the same patches and install.
    for (const [file, text] of [
        ['web/build.sh', image],
        ['e2e/scripts/build-docs.sh', e2eDocs],
    ]) {
        assert.match(text, /^\s*docs_source "\$src"$/m, `${file} runs docs_source`);
    }
});

test('the image is never a key transparency test build', () => {
    assert.doesNotMatch(image, /--kt-test|KT_E2E_TEST|E2E_KT_TEST/);
    // The e2e build turns it on only when asked (E2E_KT_TEST=1, CI's browser tests).
    assert.match(e2eClient, /if \[ "\$\{E2E_KT_TEST:-\}" = 1 \]; then\s+drive_patches "\$src" --kt-test/);
});

test('every patch script in web/scripts is applied by the shared steps', () => {
    const applied = new Set([...runs(steps, 'web/scripts'), ...runs(deps, 'web/scripts')]);
    for (const name of readdirSync(join(repo, 'web/scripts'))) {
        if (!name.endsWith('.mjs') || name.endsWith('.test.mjs') || notPatches.has(name)) continue;
        assert.ok(applied.has(name), `web/scripts/${name} is not applied by web/build-steps.sh; add it there (or to notPatches here if it is no patch)`);
    }
});

// A patch that no longer matches Proton's code stops the build unless web/expected-skips.txt
// lists it (web/scripts/patch-check.mjs): every patch runs through patch_step.
test('every web/scripts patch runs through patch_step', () => {
    for (const [file, text] of [
        ['web/build-steps.sh', steps],
        ['web/build-deps.sh', deps],
    ]) {
        for (const line of text.split('\n')) {
            const m = line.match(/node "\$repo\/web\/scripts\/([\w.-]+\.mjs)"/);
            if (!m || notPatches.has(m[1])) continue;
            assert.match(line, /^\s*(?:[^\s]+\)\s*)?patch_step (?:env (?:-u \w+|\w+=\S+) )?node "\$repo\/web\/scripts\//, `${file}: ${m[1]} runs outside patch_step: ${line.trim()}`);
        }
    }
    // The image's two stages have the check and its list.
    const dockerfile = read('web/Dockerfile');
    assert.match(dockerfile, /^COPY web\/scripts\/crypto-profile\.mjs web\/scripts\/patch-check\.mjs web\/scripts\/$/m);
    assert.match(dockerfile, /^COPY web\/expected-skips\.txt web\/$/m);
});

test('web/Dockerfile builds with web/build.sh and has the shared steps in its context', () => {
    const dockerfile = read('web/Dockerfile');
    assert.match(dockerfile, /^COPY web\/build\.sh web\/build-steps\.sh web\/$/m);
    assert.match(dockerfile, /^COPY web\/build-deps\.sh web\/$/m);
    assert.match(dockerfile, /web\/build\.sh \/out drive/);
});

test("the browser tests' cache keys change with the build scripts", () => {
    const e2e = read('.github/workflows/e2e.yml');
    const clients = e2e.match(/key=e2e-clients-[^\n]*/)?.[0] ?? '';
    const docs = e2e.match(/key=e2e-docs-[^\n]*/)?.[0] ?? '';
    for (const key of [clients, docs]) {
        assert.match(key, /'web\/\*\*'/, `${key} hashes web/** (web/build*.sh, web/scripts)`);
        assert.match(key, /'e2e\/scripts\/\*\.mjs'/, `${key} hashes e2e/scripts/*.mjs (brand.mjs, the install patches)`);
    }
    assert.match(clients, /'e2e\/scripts\/build-client\.sh'/);
    assert.match(docs, /'e2e\/scripts\/build-docs\.sh'/);
});
