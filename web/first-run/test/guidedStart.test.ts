import assert from 'node:assert/strict';
import { test } from 'node:test';

import { STEPS, custody, move, pageHost, tourRequested, withoutTour } from '../guidedStart.ts';

test('five steps, in the order of the guide', () => {
    assert.deepEqual(STEPS, ['welcome', 'protection', 'recovery', 'sharing', 'files']);
});

test('who holds the keys decides the words about administrators and recovery', () => {
    assert.equal(custody({ isPrivate: false }, 'Al Noor'), 'managed');
    assert.equal(custody({ isPrivate: true }, 'Al Noor'), 'private');
    // A person's own account sits in an unnamed organization.
    assert.equal(custody({ isPrivate: false }, ''), 'personal');
    assert.equal(custody(undefined, undefined), 'personal');
});

test('a link asks for the guide with ?tour=start, and the parameter is taken off afterwards', () => {
    assert.equal(tourRequested('?tour=start'), true);
    assert.equal(tourRequested('?a=1&tour=1'), true);
    assert.equal(tourRequested('?tour=no'), false);
    assert.equal(tourRequested(''), false);
    assert.equal(withoutTour('?tour=start'), '');
    assert.equal(withoutTour('?a=1&tour=start&b=2'), '?a=1&b=2');
});

test('steps stay inside the guide, and the host is the page host', () => {
    assert.equal(move(0, -1), 0);
    assert.equal(move(4, 1), 4);
    assert.equal(move(2, 1), 3);
    assert.equal(pageHost({ host: 'drive.files.alnoor.sa' }), 'drive.files.alnoor.sa');
    assert.equal(pageHost(undefined), '');
});
