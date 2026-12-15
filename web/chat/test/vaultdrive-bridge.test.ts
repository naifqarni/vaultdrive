// deploy/chat/element/vaultdrive/vaultdrive-bridge.js, chat's connector to the person's account:
// it frames only the configured Drive origin's /chat-connect, posts only to that origin, and
// hears only that frame.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const DRIVE = 'https://drive.example.com';
const source = readFileSync(new URL('../../../deploy/chat/element/vaultdrive/vaultdrive-bridge.js', import.meta.url), 'utf8').replaceAll(
    '@DRIVE_URL@',
    DRIVE
);

function load(wait = 25000) {
    const posted: [object, string][] = [];
    const frameWindow = { postMessage: (msg: object, target: string) => posted.push([msg, target]) };
    const frame: any = { style: {}, setAttribute() {}, contentWindow: frameWindow };
    let onMessage: (e: object) => void = () => {};
    const window: any = {
        addEventListener: (type: string, l: (e: object) => void) => type === 'message' && (onMessage = l),
    };
    vm.runInNewContext(source, {
        window,
        document: { body: { appendChild: (f: object) => assert.equal(f, frame) }, createElement: () => frame },
        setTimeout: (f: () => void, ms: number) => setTimeout(f, ms >= 25000 ? wait : ms),
        console,
        Promise,
        Object,
    });
    return { drive: window.vdDrive, frame, frameWindow, posted, deliver: (e: object) => onMessage(e) };
}

test('frames the connector of the configured origin, and posts only to it', async () => {
    const { drive, frame, posted } = load();
    assert.equal(frame.src, `${DRIVE}/chat-connect`);
    drive.send({ type: 'vd-chat-session-request' });
    assert.deepEqual(posted, [[{ type: 'vd-chat-session-request' }, DRIVE]]);
});

test('hears only its frame from the Drive origin', async () => {
    const { drive, frameWindow, deliver } = load(50);
    const heard: object[] = [];
    drive.listen((m: object) => heard.push(m));
    deliver({ origin: 'https://evil.example', source: frameWindow, data: { type: 'vd-chat-bridge' } });
    deliver({ origin: DRIVE, source: {}, data: { type: 'vd-chat-bridge' } });
    deliver({ origin: 'https://evil.example', source: frameWindow, data: { type: 'vd-chat-key', none: true } });
    deliver({ origin: DRIVE, source: {}, data: { type: 'vd-chat-key', none: true } });
    assert.deepEqual(heard, []);
    assert.equal(await drive.ready, false, 'no hello from the real frame: not ready');
});

test('ready once the connector says hello; its messages reach listeners', async () => {
    const { drive, frameWindow, deliver } = load();
    const heard: object[] = [];
    drive.listen((m: object) => heard.push(m));
    deliver({ origin: DRIVE, source: frameWindow, data: { type: 'vd-chat-bridge' } });
    assert.equal(await drive.ready, true);
    deliver({ origin: DRIVE, source: frameWindow, data: { type: 'vd-chat-key', none: true } });
    assert.deepEqual(heard, [{ type: 'vd-chat-key', none: true }]);
});
