// The Chat page: vaultdrive Chat (Matrix, deploy/chat) inside Drive's own shell. A vaultdrive
// addition, copied into the Drive app by web/scripts/chat.mjs.
//
// Chat runs in a frame from its own host (Config.ChatURL on the server, VAULTDRIVE_CHAT_URL), so
// Drive and chat never share an origin: neither can read the other's storage. Drive frames chat
// only from the origin the server is configured with (GET /drive/v2/chat/config); it never derives
// one from its own host name, so a custom domain or a look-alike host never gets the key. The chat
// host only lets Drive frame it (Content-Security-Policy frame-ancestors). The two talk through
// postMessage with exact origin and source checks:
//
//   chat -> Drive  vd-chat-ready                 chat has loaded; Drive answers with the key
//   Drive -> chat  vd-chat-key {keyId, key}      this person's Matrix recovery key
//   Drive -> chat  vd-chat-key {none: true}      Drive keeps no key for this person yet
//   Drive -> chat  vd-chat-key {error: true}     Drive could not tell (offline, refused, can't decrypt)
//   chat -> Drive  vd-chat-store {keyId, key}    first time: keep this new recovery key
//   Drive -> chat  vd-chat-stored {keyId, ok}
//
// An error is never sent as "no key": chat makes a new key only on {none: true}, and making one
// replaces chat's secret storage, which would cut the person off from older messages. Drive only
// stores a key after it answered {none: true} on this page, and the server refuses to replace a
// kept key with another one.
//
// The recovery key is kept on the server encrypted to the user's primary user key
// (GET/PUT /drive/v2/chat/recovery, docs/chat.md), so unlocking Drive unlocks chat and nobody
// handles a second recovery phrase. The server never sees it in the clear, and an admin signed in
// as the user can't fetch it.
import { useEffect, useMemo, useRef, useState } from 'react';
import { useLocation } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useGetUserKeys } from '@proton/account/userKeys/hooks';
import { useApi } from '@proton/app-context/useApi';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { CryptoProxy } from '@protontech/crypto';

import { chatOriginFrom } from './chatOrigin';

type Recovery = { KeyID: string; Blob: string; UpdateTime: number } | null;

type Config = { state: 'loading' } | { state: 'off' } | { state: 'failed' } | { state: 'on'; origin: string };

const ChatContainer = () => {
    useAppTitle(c('vd:Chat').t`Chat`);
    const api = useApi();
    const getUserKeys = useGetUserKeys();
    const [config, setConfig] = useState<Config>({ state: 'loading' });
    const origin = config.state === 'on' ? config.origin : '';
    const frame = useRef<HTMLIFrameElement>(null);
    const { hash } = useLocation();
    // /chat#/room/!id:host opens that room, the same fragment Element itself uses.
    const src = useMemo(() => (origin ? `${origin}/${hash && hash.startsWith('#/') ? hash : ''}` : ''), [origin]);

    useEffect(() => {
        let live = true;
        api<{ ChatURL: string | null }>({ url: 'drive/v2/chat/config', method: 'get', silence: true })
            .then(({ ChatURL }) => {
                if (!live) {
                    return;
                }
                const configured = chatOriginFrom(ChatURL);
                setConfig(configured ? { state: 'on', origin: configured } : { state: 'off' });
            })
            .catch(() => live && setConfig({ state: 'failed' }));
        return () => {
            live = false;
        };
    }, []);

    useEffect(() => {
        if (!origin) {
            return;
        }
        // Set only after this page told chat that Drive keeps no key: the one case where chat may
        // hand over a new one.
        let noKeyKept = false;
        const post = (msg: object) => frame.current?.contentWindow?.postMessage(msg, origin);

        const sendKey = async () => {
            noKeyKept = false;
            try {
                const { Recovery } = await api<{ Recovery: Recovery }>({
                    url: 'drive/v2/chat/recovery',
                    method: 'get',
                    silence: true,
                });
                if (!Recovery) {
                    noKeyKept = true;
                    post({ type: 'vd-chat-key', none: true });
                    return;
                }
                const userKeys = await getUserKeys();
                const { data } = await CryptoProxy.decryptMessage({
                    armoredMessage: Recovery.Blob,
                    decryptionKeys: userKeys.map(({ privateKey }) => privateKey),
                });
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
                await api({ url: 'drive/v2/chat/recovery', method: 'put', data: { KeyID: keyId, Blob: message }, silence: true });
                ok = true;
                noKeyKept = false;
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
            if (msg.type === 'vd-chat-ready') {
                void sendKey();
            } else if (msg.type === 'vd-chat-store' && typeof msg.keyId === 'string' && typeof msg.key === 'string') {
                void storeKey(msg.keyId, msg.key);
            }
        };
        window.addEventListener('message', onMessage);
        return () => window.removeEventListener('message', onMessage);
    }, [origin]);

    if (config.state !== 'on') {
        const text =
            config.state === 'off'
                ? c('vd:Chat').t`Chat is not set up on this server.`
                : config.state === 'failed'
                  ? c('vd:Chat').t`Chat could not be loaded. Reload the page to try again.`
                  : '';
        return (
            <div className="flex flex-column flex-nowrap w-full h-full items-center justify-center" data-testid="vd-chat">
                {text && <p className="color-weak">{text}</p>}
            </div>
        );
    }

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
