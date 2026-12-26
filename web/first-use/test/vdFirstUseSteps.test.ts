import assert from 'node:assert/strict';
import { test } from 'node:test';

import { hasRecoveryPhrase, recoveryPhraseOutdated, personOf, saveStep, savedStep, stepsFor, wantsReplay } from '../vdFirstUseSteps.ts';

const memory = () => {
    const m = new Map<string, string>();
    return {
        getItem: (k: string) => m.get(k) ?? null,
        setItem: (k: string, v: string) => void m.set(k, v),
        removeItem: (k: string) => void m.delete(k),
    };
};

test('employees get five steps, ending with done', () => {
    assert.deepEqual(stepsFor({ admin: false, managed: true }), ['welcome', 'encrypt', 'keys', 'sharing', 'done']);
});

test('administrators also set up the organization', () => {
    const steps = stepsFor({ admin: true, managed: false });
    assert.ok(steps.includes('organization'));
    assert.equal(steps[0], 'welcome');
    assert.equal(steps.at(-1), 'done');
});

test('managed means the organization holds the keys (Private 0); anything else is private', () => {
    assert.deepEqual(personOf({ Role: 1, Private: 0 }), { admin: false, managed: true });
    assert.deepEqual(personOf({ Role: 2, Private: 1 }), { admin: true, managed: false });
    assert.deepEqual(personOf(undefined), { admin: false, managed: false });
});

test('the walkthrough resumes at the saved step, and forgets it when done', () => {
    const s = memory();
    const steps = stepsFor({ admin: false, managed: false });
    assert.equal(savedStep(steps, s), 0);
    saveStep('keys', s);
    assert.equal(savedStep(steps, s), 2);
    saveStep('organization', s);
    assert.equal(savedStep(steps, s), 0, 'a step this person does not have starts over');
    saveStep(undefined, s);
    assert.equal(savedStep(steps, s), 0);
});

test('storage that throws starts at the top', () => {
    const broken = {
        getItem: () => {
            throw new Error('denied');
        },
    };
    assert.equal(savedStep(['welcome', 'done'], broken), 0);
});

test('?tour replays it', () => {
    assert.ok(wantsReplay('?tour'));
    assert.ok(wantsReplay('?a=1&tour=1'));
    assert.ok(!wantsReplay('?tours=1'));
});

test('a recovery phrase counts only when set (MnemonicStatus 3)', () => {
    assert.ok(hasRecoveryPhrase({ MnemonicStatus: 3 }));
    assert.ok(!hasRecoveryPhrase({ MnemonicStatus: 1 }));
    assert.ok(!hasRecoveryPhrase({ MnemonicStatus: 2 }));
});

test('an outdated phrase (MnemonicStatus 2) is told apart', () => {
    assert.ok(recoveryPhraseOutdated({ MnemonicStatus: 2 }));
    assert.ok(!recoveryPhraseOutdated({ MnemonicStatus: 3 }));
});
