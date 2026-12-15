// node --test web/audit/audit.test.mjs
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';

import { findings, judge, shippedKeys, workspaces } from './audit.mjs';

function checkout() {
    const root = mkdtempSync(join(tmpdir(), 'audit-'));
    const pkg = (dir, name, dependencies = {}) => {
        mkdirSync(join(root, dir), { recursive: true });
        writeFileSync(join(root, dir, 'package.json'), JSON.stringify({ name, dependencies }));
    };
    pkg('applications/drive', 'proton-drive', { '@proton/components': 'workspace:^', '@proton/pack': 'workspace:^', react: '^19' });
    pkg('applications/pass', 'proton-pass', { '@proton/pass': 'workspace:^' });
    pkg('packages/components', '@proton/components', { dompurify: '^3' });
    pkg('packages/pack', '@proton/pack', { webpack: '^5' });
    pkg('packages/pass', '@proton/pass');
    return root;
}

const advisory = (id, severity, ...paths) => ({
    github_advisory_id: id, severity, module_name: id, title: id, url: `https://github.com/advisories/${id}`,
    findings: [{ paths }],
});

test('only advisories that reach the shipped apps count', () => {
    const ws = workspaces(checkout());
    assert.equal(ws.get('@proton/components').key, 'packages__components');
    const keys = shippedKeys(ws, ['proton-drive'], ['@proton/pack']);
    assert.deepEqual([...keys].sort(), ['applications__drive', 'packages__components']);
    const report = {
        advisories: {
            1: advisory('GHSA-shipped', 'high', 'packages__components>dompurify'),
            2: advisory('GHSA-pass', 'critical', 'applications__pass>x', 'packages__pass>y'),
            3: advisory('GHSA-buildtool', 'high', 'packages__pack>webpack>ws'),
            4: advisory('GHSA-low', 'moderate', 'applications__drive>react'),
            5: advisory('GHSA-crit', 'critical', 'applications__drive>react'),
        },
    };
    assert.deepEqual(findings(report, keys, 'high').map((f) => f.id), ['GHSA-crit', 'GHSA-shipped']);
    assert.deepEqual(findings(report, keys, 'moderate').map((f) => f.id), ['GHSA-crit', 'GHSA-shipped', 'GHSA-low']);
});

test('an unknown importer is an error, not an empty audit', () => {
    assert.throws(() => shippedKeys(workspaces(checkout()), ['proton-drvie']), /no workspace named proton-drvie/);
});

test('the allowlist accepts an advisory until its expiry date', () => {
    const found = [{ id: 'A' }, { id: 'B' }, { id: 'C' }];
    const allow = [
        { id: 'A', reason: 'not reachable', expires: '2027-01-31' },
        { id: 'B', reason: 'was fine', expires: '2026-12-01' },
    ];
    const { allowed, failing } = judge(found, allow, '2026-12-11');
    assert.deepEqual(allowed.map((f) => f.id), ['A']);
    assert.deepEqual(failing.map((f) => [f.id, f.expired]), [['B', '2026-12-01'], ['C', undefined]]);
    assert.throws(() => judge([{ id: 'D' }], [{ id: 'D' }], '2026-12-11'), /needs a reason/);
});

test('every accepted advisory in allowlist.json has a reason and an expiry date', () => {
    const list = JSON.parse(readFileSync(new URL('./allowlist.json', import.meta.url), 'utf8'));
    for (const e of list.accepted) {
        assert.match(e.id, /^GHSA-/);
        assert.ok(e.reason.length > 20, `${e.id}: reason`);
        assert.match(e.expires, /^\d{4}-\d{2}-\d{2}$/);
    }
});
