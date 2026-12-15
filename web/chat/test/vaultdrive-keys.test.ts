// deploy/chat/element/vaultdrive/vaultdrive-keys.js, the script inside chat that takes the
// recovery key from the account's connector (vaultdrive-bridge.js), run against a fake Element
// client and a fake connector: whatever goes wrong on the account's side, the account's keys are
// only ever replaced when the connector says it keeps none.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const source = readFileSync(new URL('../../../deploy/chat/element/vaultdrive/vaultdrive-keys.js', import.meta.url), 'utf8');

type Answer = object | 'silence' | 'signed-out';

/** Runs the script with the connector giving answer, and reports what it did to the account's keys. */
async function run(answer: Answer, opts: { defaultKeyId?: string; storeOk?: boolean } = {}) {
    const calls: string[] = [];
    const listeners: ((msg: object) => void)[] = [];
    const vdDrive = {
        ready: Promise.resolve(answer !== 'signed-out'),
        listen: (l: (msg: object) => void) => listeners.push(l),
        send(msg: { type: string; keyId?: string }) {
            calls.push(`drive:${msg.type}`);
            const reply = (data: object) => setTimeout(() => listeners.forEach((l) => l(data)), 0);
            if (msg.type === 'vd-chat-ready' && answer !== 'silence' && answer !== 'signed-out') {
                reply(answer);
            } else if (msg.type === 'vd-chat-store') {
                reply({ type: 'vd-chat-stored', keyId: msg.keyId, ok: opts.storeOk !== false });
            }
        },
    };
    const crypto = {
        createRecoveryKeyFromPassphrase: async () => ({ privateKey: new Uint8Array([1, 2, 3]) }),
        bootstrapSecretStorage: async () => calls.push('bootstrapSecretStorage'),
        bootstrapCrossSigning: async () => calls.push('bootstrapCrossSigning'),
        getCrossSigningStatus: async () => ({
            privateKeysCachedLocally: { masterKey: true, selfSigningKey: true, userSigningKey: true },
        }),
        getDeviceVerificationStatus: async () => ({ crossSigningVerified: true }),
        loadSessionBackupPrivateKeyFromSecretStorage: async () => calls.push('loadBackupKey'),
        checkKeyBackupAndEnable: async () => undefined,
    };
    const client = {
        cryptoCallbacks: {},
        getCrypto: () => crypto,
        isInitialSyncComplete: () => true,
        getUserId: () => '@a:example.com',
        getDeviceId: () => 'DEV',
        secretStorage: {
            getDefaultKeyId: async () => opts.defaultKeyId ?? 'current',
            getKey: async (id: string) => [id, { id }],
            checkKey: async () => true,
        },
    };
    const logs: string[] = [];
    const window = {
        vdDrive,
        mxMatrixClientPeg: { get: () => client },
    };
    vm.runInNewContext(source, {
        window,
        document: { querySelectorAll: () => [] },
        console: { info: (...a: unknown[]) => logs.push(a.join(' ')) },
        setTimeout: (f: () => void, ms: number) => setTimeout(f, Math.min(ms, 5)),
        btoa,
        atob,
        Uint8Array,
        Object,
        Promise,
        Map,
        String,
    });
    await new Promise((r) => setTimeout(r, 200));
    return { calls, logs };
}

const resets = (calls: string[]) => calls.includes('bootstrapSecretStorage') || calls.includes('drive:vd-chat-store');

test('an error on Drive never replaces the keys', async () => {
    const { calls } = await run({ type: 'vd-chat-key', error: true });
    assert.equal(resets(calls), false, calls.join());
});

test('the old error answer, a bare vd-chat-key, never replaces the keys', async () => {
    const { calls } = await run({ type: 'vd-chat-key' });
    assert.equal(resets(calls), false, calls.join());
});

test('no answer from Drive never replaces the keys', async () => {
    const { calls } = await run('silence');
    assert.equal(resets(calls), false, calls.join());
});

test('signed out of the account: nothing asked, the keys left as they are', async () => {
    const { calls } = await run('signed-out');
    assert.equal(resets(calls), false, calls.join());
    assert.ok(!calls.includes('drive:vd-chat-ready'), calls.join());
});

test('a key that does not decode never replaces the keys', async () => {
    const { calls } = await run({ type: 'vd-chat-key', keyId: 'current', key: '%%%not base64%%%' });
    assert.equal(resets(calls), false, calls.join());
});

test('a key for other secret storage never replaces the keys', async () => {
    const { calls } = await run({ type: 'vd-chat-key', keyId: 'older', key: 'AQID' }, { defaultKeyId: 'current' });
    assert.equal(resets(calls), false, calls.join());
});

test("Drive's key for this account's storage unlocks it", async () => {
    const { calls } = await run({ type: 'vd-chat-key', keyId: 'current', key: 'AQID' });
    assert.equal(resets(calls), false, calls.join());
    assert.ok(calls.includes('loadBackupKey'), calls.join());
});

test('only an explicit "none" sets up a new key, and hands it to Drive', async () => {
    const { calls } = await run({ type: 'vd-chat-key', none: true });
    assert.ok(calls.includes('bootstrapSecretStorage'), calls.join());
    assert.ok(calls.includes('drive:vd-chat-store'), calls.join());
});
