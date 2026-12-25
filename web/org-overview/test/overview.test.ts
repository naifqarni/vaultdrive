import assert from 'node:assert/strict';
import { test } from 'node:test';

import { type Overview, bytes, coverage, level, ordered, percent, readiness, steps, subscriptionState } from '../overview.ts';

const fresh = (): Overview => ({
    Name: 'Acme',
    CreateTime: 1765400000,
    KeyReady: true,
    Seats: { Used: 3, Max: 10 },
    Storage: { Used: 1 << 30, Assigned: 3 << 30, Max: 100 << 30 },
    Members: { Active: 3, Admins: 1, Invited: 0, Suspended: 0 },
    Security: { TwoFactorRequired: 0, WithoutTwoFactor: 2, WithoutRecovery: 1 },
    Domain: null,
    SSO: { Available: false, Enabled: false, Required: false, Users: 0 },
    SCIM: { Enabled: false, Users: 0 },
    Sharing: { Policy: 0, Guests: 0, LinkedOrganizations: 0, PendingLinks: 0 },
    SharedDrives: 0,
});

const state = (o: Overview) => Object.fromEntries(steps(o).map((s) => [s.id, s.state]));

test('percent rounds down and stays between 0 and 100', () => {
    assert.equal(percent(0, 0), 0);
    assert.equal(percent(5, 0), 0);
    assert.equal(percent(1, 3), 33);
    assert.equal(percent(999, 1000), 99);
    assert.equal(percent(1000, 1000), 100);
    assert.equal(percent(1200, 1000), 100);
    assert.equal(percent(-1, 10), 0);
});

test('level follows the meter thresholds', () => {
    assert.equal(level(79, 100), 'ok');
    assert.equal(level(80, 100), 'high');
    assert.equal(level(90, 100), 'full');
    assert.equal(level(5, 0), 'ok');
});

test('coverage of an organization without accounts is full', () => {
    assert.equal(coverage(0, 0), 100);
    assert.equal(coverage(4, 1), 75);
    assert.equal(coverage(3, 3), 0);
    assert.equal(coverage(3, 5), 0);
});

test('a new organization: domain and single sign-on wait for the operator, no SCIM step yet', () => {
    const s = state(fresh());
    assert.deepEqual(s, {
        key: 'done',
        domain: 'operator',
        sso: 'operator',
        require2fa: 'todo',
        twoFactor: 'attention',
        recovery: 'todo',
        sharing: 'todo',
    });
    assert.deepEqual(readiness(steps(fresh())), { done: 1, total: 5 });
});

test('a missing organization key comes first', () => {
    const o = fresh();
    o.KeyReady = false;
    assert.equal(ordered(steps(o))[0].id, 'key');
});

test('order: attention, then to do, then the operator, then done', () => {
    const ids = ordered(steps(fresh())).map((s) => s.id);
    assert.deepEqual(ids, ['twoFactor', 'require2fa', 'recovery', 'sharing', 'domain', 'sso', 'key']);
});

test('single sign-on that is required covers two-factor and its requirement', () => {
    const o = fresh();
    o.SSO = { Available: true, Configured: true, Enabled: true, Required: true, Users: 3 };
    const s = state(o);
    assert.equal(s.sso, 'done');
    assert.equal(s.scim, 'todo');
    assert.equal(s.require2fa, 'done');
    assert.equal(s.twoFactor, 'done');
});

test('a domain whose DNS check failed needs attention', () => {
    const o = fresh();
    o.Domain = { Domain: 'acme.example', Verified: false, CheckTime: 1, CheckError: 'no CNAME' };
    assert.equal(state(o).domain, 'attention');
    o.Domain = { Domain: 'acme.example', Verified: false, CheckTime: 0, CheckError: '' };
    assert.equal(state(o).domain, 'todo');
    o.Domain.Verified = true;
    assert.equal(state(o).domain, 'done');
});

test('everything set up', () => {
    const o = fresh();
    o.Domain = { Domain: 'acme.example', Verified: true, CheckTime: 1, CheckError: '' };
    o.SSO = { Available: true, Configured: true, Enabled: true, Required: false, Users: 3 };
    o.SCIM = { Enabled: true, Users: 3 };
    o.Security = { TwoFactorRequired: 2, WithoutTwoFactor: 0, WithoutRecovery: 0 };
    o.Sharing.Policy = 1;
    const all = steps(o);
    assert.ok(all.every((s) => s.state === 'done'));
    assert.deepEqual(readiness(all), { done: 8, total: 8 });
});

test('requiring two-factor of administrators only is not done', () => {
    const o = fresh();
    o.Security.TwoFactorRequired = 1;
    assert.equal(state(o).require2fa, 'todo');
});

test('bytes in the locale given', () => {
    assert.equal(bytes(0, 'en'), '0 B');
    assert.equal(bytes(1536, 'en'), '1.5 KB');
    assert.equal(bytes(100 * 1024 ** 3, 'en'), '100 GB');
    assert.equal(bytes(1.25 * 1024 ** 4, 'en'), '1.3 TB');
    assert.equal(bytes(-5, 'en'), '0 B');
    assert.match(bytes(1536, 'ar-SA'), /^[٠-٩]/);
});

test('the subscription state: no license is active, an ending one is flagged a month ahead', () => {
    const lic = { ID: 'l', State: 'active', Expires: 1, GraceEnds: 2 };
    assert.equal(subscriptionState(null), 'active');
    assert.equal(subscriptionState(undefined), 'active');
    assert.equal(subscriptionState({ ...lic, DaysLeft: 200 }), 'active');
    assert.equal(subscriptionState({ ...lic, DaysLeft: 30 }), 'ending');
    assert.equal(subscriptionState({ ...lic, Expires: 0, DaysLeft: null }), 'active');
    assert.equal(subscriptionState({ ...lic, State: 'grace', DaysLeft: 10 }), 'grace');
    assert.equal(subscriptionState({ ...lic, State: 'read_only', DaysLeft: 0 }), 'read_only');
});

test('the guided setup: key, security, sharing, watermark, people, then the optional move', async () => {
    const { guide, guideProgress } = await import('../overview.ts');
    const o = fresh();
    const g = guide(o);
    assert.deepEqual(
        g.map((s) => [s.id, s.state]),
        [
            ['key', 'done'],
            ['security', 'attention'],
            ['sharing', 'todo'],
            ['watermark', 'optional'],
            ['invite', 'done'],
            ['migrate', 'optional'],
        ]
    );
    assert.deepEqual(
        g.find((s) => s.id === 'security')!.steps.map((s) => s.id),
        ['require2fa', 'twoFactor', 'recovery', 'sso', 'domain']
    );
    assert.deepEqual(guideProgress(g), { done: 2, total: 4, current: 'security' });
});

test('the guided setup of a brand new organization starts at its key and has nobody invited', async () => {
    const { guide, guideProgress } = await import('../overview.ts');
    const o = { ...fresh(), KeyReady: false, Members: { Active: 1, Admins: 1, Invited: 0, Suspended: 0 } };
    const g = guide(o);
    assert.equal(g[0].state, 'attention');
    assert.equal(g.find((s) => s.id === 'invite')!.state, 'todo');
    assert.equal(guideProgress(g).current, 'key');
});

test('security waiting only on the operator counts as done; a watermark that is on is done', async () => {
    const { guide, guideProgress } = await import('../overview.ts');
    const o: Overview = {
        ...fresh(),
        Security: { TwoFactorRequired: 2, WithoutTwoFactor: 0, WithoutRecovery: 0 },
        Sharing: { Policy: 2, Guests: 0, LinkedOrganizations: 0, PendingLinks: 0 },
        Policies: { Watermark: { Enabled: true, Locked: false } },
    };
    const g = guide(o);
    assert.equal(g.find((s) => s.id === 'security')!.state, 'done');
    assert.equal(g.find((s) => s.id === 'watermark')!.state, 'done');
    assert.deepEqual(guideProgress(g), { done: 4, total: 4, current: null });
});
