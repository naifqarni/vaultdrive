import assert from 'node:assert/strict';
import { test } from 'node:test';

import { needsOrgSetup } from '../vdOrgSetup.ts';

test('an administrator of an active organization without a key finishes its setup', () => {
    assert.equal(needsOrgSetup({ isAdmin: true }, { Name: 'Acme', State: 1, RequiresKey: 1, HasKeys: 0 }), true);
});

test('nobody else, and not once the key is made', () => {
    assert.equal(needsOrgSetup({ isAdmin: false }, { Name: 'Acme', State: 1, RequiresKey: 1, HasKeys: 0 }), false);
    assert.equal(needsOrgSetup({ isAdmin: true }, { Name: 'Acme', State: 1, RequiresKey: 1, HasKeys: 1 }), false);
    assert.equal(needsOrgSetup({ isAdmin: true }, { Name: 'Acme', State: 0, RequiresKey: 1, HasKeys: 0 }), false);
    assert.equal(needsOrgSetup({ isAdmin: true }, { Name: 'Acme', State: 1, RequiresKey: 0, HasKeys: 0 }), false);
    assert.equal(needsOrgSetup({ isAdmin: true }, undefined), false);
    // A person's own account: an unnamed organization they administer, which needs no setup.
    assert.equal(needsOrgSetup({ isAdmin: true }, { Name: '', State: 1, RequiresKey: 1, HasKeys: 0 }), false);
    assert.equal(needsOrgSetup(undefined, { Name: 'Acme', State: 1, RequiresKey: 1, HasKeys: 0 }), false);
});
