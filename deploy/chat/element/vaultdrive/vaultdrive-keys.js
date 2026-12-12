// vaultdrive Chat: one set of keys. When chat runs inside Drive (the /chat page frames it),
// Drive holds this person's Matrix recovery key, encrypted to their Drive key on the server
// (GET/PUT /drive/v2/chat/recovery, docs/chat.md). This script, loaded by index.html:
//
//  - first time in chat: makes a recovery key, sets up secret storage and key backup with it,
//    and hands the key to Drive to keep;
//  - later, on any browser: takes the key from Drive and unlocks cross-signing and the message
//    backup with it, so the browser is verified and old messages read, with no prompt.
//
// It talks only to the Drive origin below, through postMessage, and does nothing when chat is
// opened on its own (Element's usual verification applies there).
//
// It never makes a new key because something went wrong. Only Drive's explicit {none: true}
// ("I keep no key for this person") leads to a new one; an error, no answer, an answer it does not
// understand, or a key for other secret storage leaves the account's keys as they are, and
// Element's own prompts take over. A new key replaces the account's secret storage, so making one
// by mistake would cut the person off from their older messages.
(() => {
    'use strict';
    const DRIVE = '@DRIVE_URL@';
    const log = (...a) => console.info('[vaultdrive-keys]', ...a);
    if (window.parent === window || !DRIVE.startsWith('http')) {
        return;
    }

    const b64 = (bytes) => btoa(String.fromCharCode(...bytes));
    const unb64 = (s) => Uint8Array.from(atob(s), (ch) => ch.charCodeAt(0));
    const send = (msg) => window.parent.postMessage(msg, DRIVE);

    // Drive's answer: {keyId, key}, null for "no key kept", ERROR, or undefined for no answer.
    const ERROR = Object.freeze({ error: true });
    let gotKey;
    const fromDrive = new Promise((resolve) => (gotKey = resolve));
    const stored = new Map();
    window.addEventListener('message', (event) => {
        if (event.origin !== DRIVE || event.source !== window.parent || !event.data || typeof event.data !== 'object') {
            return;
        }
        const msg = event.data;
        if (msg.type === 'vd-chat-key') {
            if (typeof msg.keyId === 'string' && msg.keyId && typeof msg.key === 'string' && msg.key) {
                let key;
                try {
                    key = unb64(msg.key);
                } catch {
                    gotKey(ERROR);
                    return;
                }
                gotKey({ keyId: msg.keyId, key });
            } else if (msg.none === true && !msg.error) {
                gotKey(null);
            } else {
                gotKey(ERROR);
            }
        } else if (msg.type === 'vd-chat-stored' && stored.has(msg.keyId)) {
            stored.get(msg.keyId)(msg.ok === true);
        }
    });
    send({ type: 'vd-chat-ready' });
    // Drive answers within a moment; without an answer chat goes on as usual.
    setTimeout(() => gotKey(undefined), 30000);

    const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
    async function readyClient() {
        for (;;) {
            const peg = window.mxMatrixClientPeg;
            const client = peg && peg.get && peg.get();
            if (client && client.getCrypto && client.getCrypto() && client.isInitialSyncComplete && client.isInitialSyncComplete()) {
                return client;
            }
            await sleep(500);
        }
    }

    // Element asks for the secret-storage key through the client's crypto callbacks; answer
    // with Drive's key whenever it opens the key asked for, and leave anything else to Element.
    function useKey(client, key) {
        const callbacks = client.cryptoCallbacks;
        if (!callbacks) {
            return;
        }
        callbacks.vdKey = key;
        if (callbacks.vdWrapped) {
            return;
        }
        const original = callbacks.getSecretStorageKey;
        callbacks.vdWrapped = true;
        callbacks.getSecretStorageKey = async (opts, name) => {
            const k = callbacks.vdKey;
            for (const [keyId, info] of Object.entries((opts && opts.keys) || {})) {
                if (k && (await client.secretStorage.checkKey(k, info).catch(() => false))) {
                    return [keyId, k];
                }
            }
            log('asked for a key Drive does not have:', Object.keys((opts && opts.keys) || {}).join(','), name);
            return original ? original(opts, name) : null;
        };
    }

    // Element decides on its "set up recovery" and "verify this device" prompts when chat
    // starts, before Drive's key is in; have it look again now that recovery is set up.
    function recheck() {
        try {
            const listener = window.mxDeviceListener;
            if (listener && listener.recheck) {
                listener.recheck();
            }
        } catch (e) {
            log('recheck failed', e && e.message);
        }
    }

    async function setUp(client) {
        const crypto = client.getCrypto();
        const recovery = await crypto.createRecoveryKeyFromPassphrase();
        useKey(client, recovery.privateKey);
        await crypto.bootstrapSecretStorage({
            createSecretStorageKey: async () => recovery,
            setupNewSecretStorage: true,
            setupNewKeyBackup: true,
        });
        const keyId = await client.secretStorage.getDefaultKeyId();
        // Drive may be briefly unreachable: ask it a few times before giving up, since this
        // browser alone now holds the new key.
        let ok = false;
        for (let attempt = 0; attempt < 3 && !ok; attempt++) {
            if (attempt) {
                await sleep(2000 * attempt);
            }
            ok = await new Promise((resolve) => {
                stored.set(keyId, resolve);
                send({ type: 'vd-chat-store', keyId, key: b64(recovery.privateKey) });
                setTimeout(() => resolve(false), 30000);
            });
        }
        stored.delete(keyId);
        log(ok ? 'recovery key set up and kept by Drive' : 'Drive did not keep the recovery key');
        recheck();
    }

    async function unlock(client, keyId, key) {
        const crypto = client.getCrypto();
        const [, info] = (await client.secretStorage.getKey(keyId)) || [];
        if (!info || !(await client.secretStorage.checkKey(key, info))) {
            log('the key from Drive does not open this account\'s secret storage');
            return;
        }
        useKey(client, key);
        const status = await crypto.getCrossSigningStatus();
        if (!status.privateKeysCachedLocally.masterKey || !status.privateKeysCachedLocally.selfSigningKey) {
            await crypto.bootstrapCrossSigning({});
        }
        const own = await crypto.getDeviceVerificationStatus(client.getUserId(), client.getDeviceId());
        if (!own || !own.crossSigningVerified) {
            await crypto.bootstrapCrossSigning({});
        }
        try {
            await crypto.loadSessionBackupPrivateKeyFromSecretStorage();
            await crypto.checkKeyBackupAndEnable();
            if (crypto.restoreKeyBackup) {
                await crypto.restoreKeyBackup();
            }
        } catch (e) {
            log('message backup not restored', e && e.message);
        }
        log('chat unlocked with the key from Drive');
        recheck();
        // Element still shows its "Confirm your digital identity" screen. Its second button,
        // "Use recovery key", asks the callbacks above for the key (answered with Drive's, no
        // prompt) and moves on to "Device verified", whose single button closes it.
        let usedKey = false;
        for (let i = 0; i < 120; i++) {
            const screen = document.querySelector('.mx_SetupEncryptionBody') || document.querySelector('.mx_CompleteSecurityBody');
            if (!screen && i > 20) {
                break;
            }
            const buttons = [...document.querySelectorAll('.mx_CompleteSecurity_actionRow [role=button], .mx_CompleteSecurity_actionRow button')]
                .filter((b) => b.offsetParent !== null);
            if (buttons.length === 1) {
                buttons[0].click();
                break;
            }
            const intro = screen ? [...screen.querySelectorAll('button')].filter((b) => b.offsetParent !== null) : [];
            if (!usedKey && intro.length >= 3 && !intro[1].disabled && intro[1].getAttribute('aria-disabled') !== 'true') {
                usedKey = true;
                intro[1].click();
            }
            await sleep(250);
        }
    }

    (async () => {
        const client = await readyClient();
        const fromDriveKey = await fromDrive;
        if (fromDriveKey === undefined) {
            log('no answer from Drive; keys left as they are');
            return;
        }
        if (fromDriveKey === ERROR) {
            log('Drive could not read the recovery key; keys left as they are');
            return;
        }
        if (fromDriveKey) {
            const defaultKey = await client.secretStorage.getDefaultKeyId();
            if (fromDriveKey.keyId === defaultKey) {
                await unlock(client, fromDriveKey.keyId, fromDriveKey.key);
            } else {
                // Drive keeps a key, but for other secret storage: never replace either.
                log('the key from Drive is for other secret storage; keys left as they are');
            }
            return;
        }
        // Drive said it keeps no key for this person. This browser can make one when it holds
        // the cross-signing keys itself (the first browser, where Element set them up); Element's
        // own first-run storage has a key nobody was shown, so it is replaced.
        const status = await client.getCrypto().getCrossSigningStatus();
        const local = status.privateKeysCachedLocally;
        if (local.masterKey && local.selfSigningKey && local.userSigningKey) {
            await setUp(client);
        } else {
            log('no key in Drive and no cross-signing keys here; leaving it to Element');
        }
    })().catch((e) => log('failed', e));
})();
