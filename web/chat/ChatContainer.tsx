// The Chat page: vaultdrive Chat (Matrix, deploy/chat) inside Drive's own shell. A vaultdrive
// addition, copied into the Drive app by web/scripts/chat.mjs.
//
// Chat runs in a frame from its own host (chat.<domain> beside drive.<domain>), so Drive and
// chat never share an origin: neither can read the other's storage. The chat host only lets
// Drive frame it (Content-Security-Policy frame-ancestors). The two talk through postMessage
// with exact origin and source checks:
//
//   chat -> Drive  vd-chat-session-request       sign me in: Drive answers with a one-minute token
//   Drive -> chat  vd-chat-session {token, localpart, displayName} | {error}
//   chat -> Drive  vd-chat-ready                 chat has loaded; Drive answers with the key
//   Drive -> chat  vd-chat-key {keyId, key}      this person's Matrix recovery key, or none
//   chat -> Drive  vd-chat-store {keyId, key}    first time: keep this new recovery key
//   Drive -> chat  vd-chat-stored {keyId, ok}
//
// Chat signs people in as their Drive account (POST /drive/v2/chat/session): no second login.
// The recovery key is kept on the server encrypted to the user's primary user key
// (GET/PUT /drive/v2/chat/recovery, docs/chat.md), so unlocking Drive unlocks chat and nobody
// handles a second recovery phrase. The server never sees it in the clear.
import { useEffect, useMemo, useRef } from 'react';
import { useLocation } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useGetUserKeys } from '@proton/account/userKeys/hooks';
import { useApi } from '@proton/app-context/useApi';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { CryptoProxy } from '@protontech/crypto';

/** chat.<domain> for drive.<domain>; a chat. label in front of anything else. */
export const chatOrigin = (location: Location = window.location) => {
    const [first, ...rest] = location.hostname.split('.');
    const host = first === 'drive' && rest.length ? ['chat', ...rest].join('.') : `chat.${location.hostname}`;
    return `${location.protocol}//${host}${location.port ? `:${location.port}` : ''}`;
};

type Recovery = { KeyID: string; Blob: string; UpdateTime: number } | null;

const ChatContainer = () => {
    useAppTitle(c('vd:Chat').t`Chat`);
    const api = useApi();
    const getUserKeys = useGetUserKeys();
    const origin = useMemo(() => chatOrigin(), []);
    const frame = useRef<HTMLIFrameElement>(null);
    const { hash } = useLocation();
    // /chat#/room/!id:host opens that room, the same fragment Element itself uses.
    const src = useMemo(() => `${origin}/${hash && hash.startsWith('#/') ? hash : ''}`, [origin]);

    useEffect(() => {
        const post = (msg: object) => frame.current?.contentWindow?.postMessage(msg, origin);

        const sendKey = async () => {
            try {
                const { Recovery } = await api<{ Recovery: Recovery }>({
                    url: 'drive/v2/chat/recovery',
                    method: 'get',
                    silence: true,
                });
                if (!Recovery) {
                    post({ type: 'vd-chat-key' });
                    return;
                }
                const userKeys = await getUserKeys();
                const { data } = await CryptoProxy.decryptMessage({
                    armoredMessage: Recovery.Blob,
                    decryptionKeys: userKeys.map(({ privateKey }) => privateKey),
                });
                post({ type: 'vd-chat-key', keyId: Recovery.KeyID, key: data });
            } catch (e) {
                console.warn('chat: no recovery key for chat', e);
                post({ type: 'vd-chat-key' });
            }
        };

        const sendSession = async () => {
            try {
                const r = await api<{ Token: string; Localpart: string; DisplayName: string }>({
                    url: 'drive/v2/chat/session',
                    method: 'post',
                    silence: true,
                });
                post({ type: 'vd-chat-session', token: r.Token, localpart: r.Localpart, displayName: r.DisplayName });
            } catch (e: any) {
                post({ type: 'vd-chat-session', error: e?.data?.Error || e?.message || 'Drive could not sign you in' });
            }
        };

        const storeKey = async (keyId: string, key: string) => {
            let ok = false;
            try {
                const [primary] = await getUserKeys();
                const { message } = await CryptoProxy.encryptMessage({
                    textData: key,
                    encryptionKeys: [primary.privateKey],
                    signingKeys: [primary.privateKey],
                });
                await api({ url: 'drive/v2/chat/recovery', method: 'put', data: { KeyID: keyId, Blob: message } });
                ok = true;
            } catch (e) {
                console.warn('chat: recovery key not kept', e);
            }
            post({ type: 'vd-chat-stored', keyId, ok });
        };

        const onMessage = (event: MessageEvent) => {
            if (event.origin !== origin || event.source !== frame.current?.contentWindow) {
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
        window.addEventListener('message', onMessage);
        return () => window.removeEventListener('message', onMessage);
    }, [origin]);

    return (
        <div className="flex flex-column flex-nowrap w-full h-full" data-testid="vd-chat">
            <iframe
                ref={frame}
                title={c('vd:Chat').t`Chat`}
                src={src}
                className="w-full h-full border-none flex-1"
                allow="clipboard-read; clipboard-write; fullscreen"
            />
        </div>
    );
};

export default ChatContainer;
