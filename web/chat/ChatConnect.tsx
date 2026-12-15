// Conversations is its own app at its own address (deploy/chat: Matrix + Element on
// chat.<domain>), not a page of Drive. People sign in to it with their account, the same one as
// Drive, Calendar and Docs, and its encryption keys sit behind their account's keys. This page is
// the one piece of that inside Drive: an invisible connector that chat loads in a hidden frame
// (deploy/chat/element/vaultdrive/vaultdrive-bridge.js) to ask, as the signed-in person:
//
//   Drive -> chat  vd-chat-bridge                 the connector is up and signed in
//   chat -> Drive  vd-chat-session-request       sign me in: a one-minute token
//   Drive -> chat  vd-chat-session {token, localpart, displayName} | {error}
//   chat -> Drive  vd-chat-ready                 chat has loaded; Drive answers with the key
//   Drive -> chat  vd-chat-key {keyId, key}      this person's Matrix recovery key
//   Drive -> chat  vd-chat-key {none: true}      no key kept for this person yet
//   Drive -> chat  vd-chat-key {error: true}     could not tell (offline, refused, can't decrypt)
//   chat -> Drive  vd-chat-store {keyId, key}    first time: keep this new recovery key
//   Drive -> chat  vd-chat-stored {keyId, ok}
//
// It answers only a parent page from the chat origin the server is configured with
// (GET /chat/v1/config, VAULTDRIVE_CHAT_URL), checking both the message's origin and its source
// window, and posts only to that origin. Nothing is derived from the host Drive is reached at.
// Opened on its own (not in a frame), after signing in, it sends the person on to chat.
//
// Chat signs people in as their account (POST /chat/v1/session): no second login. The recovery
// key is kept on the server encrypted to the user's primary user key (GET/PUT /chat/v1/recovery,
// docs/chat.md), so unlocking the account unlocks chat and nobody handles a second recovery
// phrase. The server never sees it in the clear, and an admin signed in as the user can't fetch
// it. An error is never sent as "no key": chat makes a new key only on {none: true}, and this page
// only stores a key after it answered {none: true}; the server refuses to replace a kept key with
// another one.
import { useEffect } from 'react';
import { useLocation } from 'react-router-dom-v5-compat';

import { useGetUserKeys } from '@proton/account/userKeys/hooks';
import { useApi } from '@proton/app-context/useApi';
import { CryptoProxy, VERIFICATION_STATUS } from '@protontech/crypto';

import { getChatOrigin } from './chatLink';

type Recovery = { KeyID: string; Blob: string; UpdateTime: number } | null;

const framed = () => {
    try {
        return window.parent !== window;
    } catch {
        return true;
    }
};

/** /chat-connect: the connector chat frames (see above). Renders nothing. */
export const ChatConnect = () => {
    const api = useApi();
    const getUserKeys = useGetUserKeys();

    useEffect(() => {
        let origin = '';
        let live = true;
        // Set only after this page told chat that no key is kept: the one case where chat may
        // hand over a new one.
        let noKeyKept = false;
        const post = (msg: object) => origin && window.parent.postMessage(msg, origin);

        const sendSession = async () => {
            try {
                const r = await api<{ Token: string; Localpart: string; DisplayName: string }>({
                    url: 'chat/v1/session',
                    method: 'post',
                    silence: true,
                });
                post({ type: 'vd-chat-session', token: r.Token, localpart: r.Localpart, displayName: r.DisplayName });
            } catch (e: any) {
                post({ type: 'vd-chat-session', error: e?.data?.Error || e?.message || 'Could not sign you in' });
            }
        };

        const sendKey = async () => {
            noKeyKept = false;
            try {
                const { Recovery } = await api<{ Recovery: Recovery }>({
                    url: 'chat/v1/recovery',
                    method: 'get',
                    silence: true,
                });
                if (!Recovery) {
                    noKeyKept = true;
                    post({ type: 'vd-chat-key', none: true });
                    return;
                }
                const userKeys = await getUserKeys();
                // The key was signed with this person's own user key when it was kept (storeKey).
                // One that is not is not theirs: whoever can write to the server could otherwise
                // plant a recovery key they know. It is not handed to chat, and chat gets no
                // answer at all, so it does not make a new key over the real one either.
                const { data, verificationStatus } = await CryptoProxy.decryptMessage({
                    armoredMessage: Recovery.Blob,
                    decryptionKeys: userKeys.map(({ privateKey }) => privateKey),
                    verificationKeys: userKeys.map(({ publicKey }) => publicKey),
                });
                if (verificationStatus !== VERIFICATION_STATUS.SIGNED_AND_VALID) {
                    console.warn('chat: the kept recovery key is not signed by this account; not used');
                    return;
                }
                post({ type: 'vd-chat-key', keyId: Recovery.KeyID, key: data });
            } catch (e) {
                // Not "no key": chat must not make a new one because of this.
                console.warn('chat: could not read the chat recovery key', e);
                post({ type: 'vd-chat-key', error: true });
            }
        };

        const storeKey = async (keyId: string, key: string) => {
            let ok = false;
            if (!noKeyKept) {
                console.warn('chat: a new recovery key was offered while one may be kept; not stored');
                post({ type: 'vd-chat-stored', keyId, ok });
                return;
            }
            try {
                const [primary] = await getUserKeys();
                const { message } = await CryptoProxy.encryptMessage({
                    textData: key,
                    encryptionKeys: [primary.privateKey],
                    signingKeys: [primary.privateKey],
                });
                // No ReplaceKeyID: if another key got kept meanwhile, the server refuses this one.
                await api({ url: 'chat/v1/recovery', method: 'put', data: { KeyID: keyId, Blob: message }, silence: true });
                ok = true;
                noKeyKept = false;
            } catch (e) {
                console.warn('chat: recovery key not kept', e);
            }
            post({ type: 'vd-chat-stored', keyId, ok });
        };

        const onMessage = (event: MessageEvent) => {
            if (!origin || event.origin !== origin || event.source !== window.parent) {
                return;
            }
            const msg = event.data;
            if (!msg || typeof msg !== 'object') {
                return;
            }
            if (msg.type === 'vd-chat-session-request') {
                void sendSession();
            } else if (msg.type === 'vd-chat-ready') {
                void sendKey();
            } else if (msg.type === 'vd-chat-store' && typeof msg.keyId === 'string' && typeof msg.key === 'string') {
                void storeKey(msg.keyId, msg.key);
            }
        };

        void getChatOrigin(api).then((o) => {
            if (!live) {
                return;
            }
            if (!framed()) {
                // Opened on its own, typically after signing in from chat: on to chat.
                window.location.replace(o ? `${o}/` : '/');
                return;
            }
            if (!o) {
                return; // chat is not set up: answer nobody
            }
            origin = o;
            window.addEventListener('message', onMessage);
            post({ type: 'vd-chat-bridge' });
        });
        return () => {
            live = false;
            window.removeEventListener('message', onMessage);
        };
    }, []);
    return null;
};

/** /chat, where Conversations used to be inside Drive: on to the chat app (old links). */
export const ChatMoved = () => {
    const api = useApi();
    const { hash } = useLocation();
    useEffect(() => {
        void getChatOrigin(api).then((o) => {
            // #/room/<id> and the like are Element's own screens.
            const screen = /^#\/[^\s<>"']{1,400}$/.test(hash) ? hash : '';
            window.location.replace(o ? `${o}/${screen}` : '/');
        });
    }, []);
    return null;
};
