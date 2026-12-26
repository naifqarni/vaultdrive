import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const repo = join(dirname(fileURLToPath(import.meta.url)), '../../..');

// proton-pack's --convert-logical-css (--noLogicalScss in older versions) runs postcss-logical,
// which turns margin-inline-start, padding-inline-end, text-align: start and the like into their
// left-to-right physical forms. Drive has an Arabic translation (add-arabic.mjs), so its
// stylesheet must keep the logical properties: converted, every margin, padding and alignment
// stays on the left-to-right side on a right-to-left page (vaultdrive's Shared drives and
// Activity pages included). Without the flag, proton-pack ships the logical stylesheet and an
// .ltr.css copy that @proton/shared/lib/logical loads only for browsers without logical
// properties, as for the Account app.
const builds = (file: string, app: string) =>
    readFileSync(join(repo, file), 'utf8')
        .split('\n')
        .filter((line) => line.includes(`build_app "$src" ${app} `));

test('Drive is built with logical CSS, so Arabic lays out right to left', () => {
    const drive = builds('web/build.sh', 'drive');
    assert.equal(drive.length, 1);
    assert.doesNotMatch(drive[0], /--convert-logical-css|--noLogicalScss/);
});

test('the e2e rig builds Drive the same way', () => {
    const script = readFileSync(join(repo, 'e2e/scripts/build-client.sh'), 'utf8');
    const start = script.indexOf('exec proton-pack build');
    assert.notEqual(start, -1);
    const drive = script.slice(start, script.indexOf('--no-sri', start));
    assert.match(drive, /--app-mode=/);
    assert.doesNotMatch(drive, /--convert-logical-css/);
});

test('the e2e rig builds Account with logical CSS too', () => {
    const script = readFileSync(join(repo, 'e2e/scripts/build-client.sh'), 'utf8');
    const start = script.indexOf('/applications/account"');
    assert.notEqual(start, -1);
    const account = script.slice(start, script.indexOf('--no-sri', start));
    assert.doesNotMatch(account, /--convert-logical-css/);
});
