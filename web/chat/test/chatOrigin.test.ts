import assert from 'node:assert/strict';
import { test } from 'node:test';

import { chatOriginFrom } from '../chatOrigin.ts';

test('only the configured https origin is trusted', () => {
    assert.equal(chatOriginFrom('https://chat.example.com'), 'https://chat.example.com');
    assert.equal(chatOriginFrom('https://chat.example.com/'), 'https://chat.example.com');
    assert.equal(chatOriginFrom('https://chat.example.com:8443'), 'https://chat.example.com:8443');
    assert.equal(chatOriginFrom('http://localhost:8081'), 'http://localhost:8081');
});

test('no chat without a configured origin, whatever host Drive is on', () => {
    for (const raw of [null, undefined, '', 42, {}]) {
        assert.equal(chatOriginFrom(raw), null);
    }
});

test('anything but a bare https origin is refused', () => {
    for (const raw of [
        'http://chat.example.com',
        'https://chat.example.com/element',
        'https://chat.example.com/?x=1',
        'https://chat.example.com/#x',
        'https://user@chat.example.com',
        'javascript:alert(1)',
        'data:text/html,hi',
        'chat.example.com',
        '*',
    ]) {
        assert.equal(chatOriginFrom(raw), null, raw);
    }
});
