// The Chat page: vaultdrive Chat (Matrix, deploy/chat) inside Drive's own shell. A vaultdrive
// addition, copied into the Drive app by web/scripts/chat.mjs.
//
// Chat runs in a frame from its own host (Config.ChatURL on the server, VAULTDRIVE_CHAT_URL), so
// Drive and chat never share an origin: neither can read the other's storage. Drive frames chat
// only from the origin the server is configured with (GET /drive/v2/chat/config); it never derives
// one from its own host name, so a custom domain or a look-alike host never gets the key. The chat host only lets
// Drive frame it (Content-Security-Policy frame-ancestors). The frame lives in ChatHost, once
// for the whole app: on /chat it covers the page's slot, elsewhere it keeps running out of
// sight (once the person has used chat in this browser), so new messages still notify and
// count. The two talk through postMessage with exact origin and source checks:
//
//   chat -> Drive  vd-chat-session-request       sign me in: Drive answers with a one-minute token
//   Drive -> chat  vd-chat-session {token, localpart, displayName} | {error}
//   chat -> Drive  vd-chat-ready                 chat has loaded; Drive answers with the key
//   Drive -> chat  vd-chat-key {keyId, key}      this person's Matrix recovery key
//   Drive -> chat  vd-chat-key {none: true}      Drive keeps no key for this person yet
//   Drive -> chat  vd-chat-key {error: true}     Drive could not tell (offline, refused, can't decrypt)
//   chat -> Drive  vd-chat-store {keyId, key}    first time: keep this new recovery key
//   Drive -> chat  vd-chat-stored {keyId, ok}
//   chat -> Drive  vd-chat-theme-request         Drive answers, and again on every change:
//   Drive -> chat  vd-chat-theme {dark, lang, dir, colors}
//   chat -> Drive  vd-chat-notify {id, title, body}    Drive shows it (frames may not notify)
//   Drive -> chat  vd-chat-notify-click {id}
//   chat -> Drive  vd-chat-unread {count, dot}   the badge on Chat in the app bar
//   chat -> Drive  vd-chat-rooms {rooms}         the latest rooms, for the Dashboard's card:
//                                                [{id, name, last, ts, unread}] (web/dashboard)
//   Drive -> chat  vd-chat-open {hash}           show this Element screen, e.g. a chat with
//                                                someone picked in Contacts ("Message")
//   chat -> Drive  vd-chat-share {roomId, roomName, members}   the composer's Drive button:
//                                                Drive picks and shares an item (ChatShareModal.tsx)
//   Drive -> chat  vd-chat-send {roomId, name, url, folder}    post the link to it in the room
//   chat -> Drive  vd-chat-go {path}             a Drive link clicked in chat: open it in Drive
//
// Chat signs people in as their Drive account (POST /drive/v2/chat/session): no second login.
// The recovery key is kept on the server encrypted to the user's primary user key
// (GET/PUT /drive/v2/chat/recovery, docs/chat.md), so unlocking Drive unlocks chat and nobody
// handles a second recovery phrase. The server never sees it in the clear, and an admin signed in
// as the user can't fetch it.
//
// An error is never sent as "no key": chat makes a new key only on {none: true}, and making one
// replaces chat's secret storage, which would cut the person off from older messages. Drive only
// stores a key after it answered {none: true}, and the server refuses to replace a kept key with
// another one.
import { type CSSProperties, useEffect, useMemo, useRef, useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useGetUserKeys } from '@proton/account/userKeys/hooks';
import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { CryptoProxy, VERIFICATION_STATUS } from '@protontech/crypto';

import { type ChatShareRequest, ChatShareModal } from './ChatShareModal';
import { chatOriginFrom } from './chatOrigin';

const USED = 'vd-chat-used';
const NOTIFY_ASKED = 'vd-chat-notify-asked';
export const CHAT_UNREAD_EVENT = 'vd-chat-unread';
const onChatPage = (pathname: string) => /\/chat(\/|$)/.test(pathname);

type Recovery = { KeyID: string; Blob: string; UpdateTime: number } | null;

/** Drive's theme as plain colours chat can use: Proton's theme variables, resolved. */
const readTheme = () => {
    const root = document.documentElement;
    const css = getComputedStyle(root);
    const probe = document.createElement('span');
    probe.style.display = 'none';
    document.body.appendChild(probe);
    const resolve = (name: string) => {
        const value = css.getPropertyValue(name).trim();
        if (!value) {
            return '';
        }
        probe.style.color = '';
        probe.style.color = value;
        return getComputedStyle(probe).color;
    };
    const colors = {
        bg: resolve('--background-norm'),
        bgWeak: resolve('--background-weak'),
        bgStrong: resolve('--background-strong'),
        text: resolve('--text-norm'),
        textWeak: resolve('--text-weak'),
        border: resolve('--border-weak'),
        primary: resolve('--primary'),
        primaryHover: resolve('--interaction-norm-hover'),
        font: getComputedStyle(document.body).fontFamily,
    };
    probe.remove();
    const [r, g, b] = (colors.bg.match(/\d+(\.\d+)?/g) || ['255', '255', '255']).map(Number);
    const dark = 0.2126 * r + 0.7152 * g + 0.0722 * b < 128;
    return { dark, lang: root.lang || 'en', dir: root.dir === 'rtl' ? 'rtl' : 'ltr', colors };
};

/** The chat frame, mounted once in MainContainer (web/scripts/chat.mjs). */
export const ChatHost = () => {
    const api = useApi();
    const getUserKeys = useGetUserKeys();
    const navigate = useNavigate();
    const { pathname, hash } = useLocation();
    const onChat = onChatPage(pathname);
    const onChatRef = useRef(onChat);
    onChatRef.current = onChat;
    const [used, setUsed] = useState(() => localStorage.getItem(USED) === '1');
    // Only the configured origin (GET /drive/v2/chat/config); '' until known, or when chat is off.
    const [origin, setOrigin] = useState('');
    useEffect(() => {
        if (!used) {
            return;
        }
        let live = true;
        api<{ ChatURL: string | null }>({ url: 'drive/v2/chat/config', method: 'get', silence: true })
            .then(({ ChatURL }) => live && setOrigin(chatOriginFrom(ChatURL) || ''))
            .catch((e) => console.warn('chat: no chat address', e));
        return () => {
            live = false;
        };
    }, [used]);
    const frame = useRef<HTMLIFrameElement>(null);
    const { createNotification } = useNotifications();
    // The first screen when the frame is made: what Contacts asked for, or the page's own.
    const firstHash = useRef('');
    const [shareRequest, setShareRequest] = useState<ChatShareRequest | null>(null);
    const [slot, setSlot] = useState<{ top: number; left: number; width: number; height: number } | null>(null);
    // /chat#/room/!id:host opens that room, the same fragment Element itself uses.
    const src = useMemo(
        () => (origin ? `${origin}/${firstHash.current || (onChat && hash && hash.startsWith('#/') ? hash : '')}` : ''),
        [origin, used]
    );

    // Contacts' "Message" (web/scripts/chat.mjs): the person's chat account from Drive, then
    // Element opens or makes the conversation with them (#/user/<id>?action=chat).
    useEffect(() => {
        (window as any).vdChatHost = true;
        // The Dashboard's Conversations card: open this room (Element's own #/room/ screen).
        const onOpenRoom = (event: Event) => {
            const id = String((event as CustomEvent).detail || '');
            const target = `#/room/${id}`;
            if (!/^#\/room\/[^\s<>"']{1,300}$/.test(target)) {
                return;
            }
            if (frame.current?.contentWindow) {
                frame.current.contentWindow.postMessage({ type: 'vd-chat-open', hash: target }, origin);
            } else {
                firstHash.current = target;
            }
        };
        window.addEventListener('vd-chat-open-room', onOpenRoom);
        const onMessagePerson = async (event: Event) => {
            const email = String((event as CustomEvent).detail || '');
            try {
                const { UserID } = await api<{ UserID: string }>({
                    url: 'drive/v2/chat/people',
                    method: 'post',
                    data: { Email: email },
                    silence: true,
                });
                const target = `#/user/${UserID}?action=chat`;
                if (frame.current?.contentWindow) {
                    frame.current.contentWindow.postMessage({ type: 'vd-chat-open', hash: target }, origin);
                } else {
                    firstHash.current = target;
                    localStorage.setItem(USED, '1');
                    setUsed(true);
                }
                navigate('/chat');
            } catch (e: any) {
                createNotification({
                    type: 'error',
                    text: e?.data?.Error || c('vd:Chat').t`Could not start a conversation with this person`,
                });
            }
        };
        window.addEventListener('vd-chat-message', onMessagePerson);
        return () => {
            window.removeEventListener('vd-chat-message', onMessagePerson);
            window.removeEventListener('vd-chat-open-room', onOpenRoom);
            delete (window as any).vdChatHost;
        };
    }, [origin]);

    useEffect(() => {
        if (onChat && !used) {
            localStorage.setItem(USED, '1');
            setUsed(true);
        }
    }, [onChat, used]);

    // On /chat, cover the page's slot; follow it as the layout moves.
    useEffect(() => {
        if (!onChat) {
            setSlot(null);
            return;
        }
        let raf = 0;
        let last = '';
        const follow = () => {
            const el = document.querySelector<HTMLElement>('[data-vd-chat-slot]');
            const r = el?.getBoundingClientRect();
            const next = r ? { top: r.top, left: r.left, width: r.width, height: r.height } : null;
            const key = JSON.stringify(next);
            if (key !== last) {
                last = key;
                setSlot(next);
            }
            raf = requestAnimationFrame(follow);
        };
        follow();
        return () => cancelAnimationFrame(raf);
    }, [onChat]);

    useEffect(() => {
        if (!used || !origin) {
            return;
        }
        // Set only after Drive told chat that it keeps no key: the one case where chat may hand
        // over a new one.
        let noKeyKept = false;
        const post = (msg: object) => frame.current?.contentWindow?.postMessage(msg, origin);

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
                await api({ url: 'drive/v2/chat/recovery', method: 'put', data: { KeyID: keyId, Blob: message }, silence: true });
                ok = true;
                noKeyKept = false;
            } catch (e) {
                console.warn('chat: recovery key not kept', e);
            }
            post({ type: 'vd-chat-stored', keyId, ok });
        };

        let lastTheme = '';
        const sendTheme = (force = false) => {
            const theme = readTheme();
            const key = JSON.stringify(theme);
            if (force || key !== lastTheme) {
                lastTheme = key;
                post({ type: 'vd-chat-theme', ...theme });
            }
        };
        // Proton swaps its theme stylesheet and classes when the person picks another theme.
        let timer = 0;
        const themeChanged = () => {
            window.clearTimeout(timer);
            timer = window.setTimeout(() => sendTheme(), 150);
        };
        const observer = new MutationObserver(themeChanged);
        observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'style', 'lang', 'dir'] });
        observer.observe(document.head, { childList: true, subtree: true, characterData: true });
        const scheme = window.matchMedia?.('(prefers-color-scheme: dark)');
        scheme?.addEventListener?.('change', themeChanged);

        const notify = (id: number, title: string, body: string) => {
            if (typeof Notification === 'undefined' || Notification.permission !== 'granted') {
                return;
            }
            if (!document.hidden && onChatRef.current) {
                return; // the person is looking at chat
            }
            const n = new Notification(title, { body, tag: `vd-chat-${id}` });
            n.onclick = () => {
                window.focus();
                navigate('/chat');
                post({ type: 'vd-chat-notify-click', id });
                n.close();
            };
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
            } else if (msg.type === 'vd-chat-theme-request') {
                sendTheme(true);
            } else if (msg.type === 'vd-chat-notify' && typeof msg.id === 'number') {
                notify(msg.id, String(msg.title || ''), String(msg.body || ''));
            } else if (msg.type === 'vd-chat-rooms' && Array.isArray(msg.rooms)) {
                const rooms = msg.rooms.slice(0, 20).flatMap((r: any) =>
                    r && typeof r.id === 'string' && typeof r.name === 'string'
                        ? [
                              {
                                  id: r.id.slice(0, 300),
                                  name: r.name.slice(0, 200),
                                  last: String(r.last || '').slice(0, 300),
                                  ts: Number(r.ts) || 0,
                                  unread: Number(r.unread) || 0,
                              },
                          ]
                        : []
                );
                (window as any).vdChatRooms = rooms;
                window.dispatchEvent(new CustomEvent('vd-chat-rooms', { detail: rooms }));
            } else if (
                msg.type === 'vd-chat-share' &&
                typeof msg.roomId === 'string' &&
                msg.roomId.startsWith('!') &&
                Array.isArray(msg.members)
            ) {
                setShareRequest({
                    roomId: msg.roomId,
                    roomName: String(msg.roomName || '').slice(0, 200),
                    members: msg.members.filter((m: unknown) => typeof m === 'string').slice(0, 200),
                });
            } else if (msg.type === 'vd-chat-go' && typeof msg.path === 'string' && /^\/[^/\\]/.test(msg.path)) {
                navigate(msg.path);
            } else if (msg.type === 'vd-chat-unread' && typeof msg.count === 'number') {
                // A count of rooms, or -1 for new activity without a notification (a dot).
                const unread = msg.count > 0 ? msg.count : msg.dot ? -1 : 0;
                (window as any).vdChatUnread = unread;
                window.dispatchEvent(new CustomEvent(CHAT_UNREAD_EVENT, { detail: unread }));
            }
        };
        window.addEventListener('message', onMessage);
        return () => {
            window.removeEventListener('message', onMessage);
            observer.disconnect();
            scheme?.removeEventListener?.('change', themeChanged);
            window.clearTimeout(timer);
        };
    }, [origin, used]);

    if (!used || !origin) {
        return null;
    }
    const style: CSSProperties =
        onChat && slot
            ? { position: 'fixed', top: slot.top, left: slot.left, width: slot.width, height: slot.height, zIndex: 1 }
            : { position: 'fixed', top: 0, left: -10000, width: 1024, height: 768, visibility: 'hidden', pointerEvents: 'none' };
    return (
        <>
        {shareRequest && (
            <ChatShareModal
                request={shareRequest}
                onClose={() => setShareRequest(null)}
                onShared={(shared) =>
                    frame.current?.contentWindow?.postMessage(
                        { type: 'vd-chat-send', roomId: shareRequest.roomId, ...shared },
                        origin
                    )
                }
            />
        )}
        <iframe
            ref={frame}
            title={c('vd:Chat').t`Conversations`}
            src={src}
            style={style}
            className="border-none"
            aria-hidden={!onChat}
            tabIndex={onChat ? 0 : -1}
            allow="clipboard-read; clipboard-write; fullscreen"
            data-testid="vd-chat-frame"
        />
        </>
    );
};

/** The /chat page: the place ChatHost's frame covers, and the notifications offer. */
const ChatContainer = () => {
    useAppTitle(c('vd:Chat').t`Conversations`);
    const [ask, setAsk] = useState(
        () =>
            typeof Notification !== 'undefined' &&
            Notification.permission === 'default' &&
            localStorage.getItem(NOTIFY_ASKED) !== '1'
    );
    const done = () => {
        localStorage.setItem(NOTIFY_ASKED, '1');
        setAsk(false);
    };
    return (
        <div className="flex flex-column flex-nowrap w-full h-full" data-testid="vd-chat">
            {ask && (
                <div className="vd-chat-notify-bar flex flex-nowrap items-center gap-2 px-4 py-2 border-bottom">
                    <span className="flex-1">{c('vd:Chat').t`Get a notification when a new message arrives.`}</span>
                    <button
                        type="button"
                        className="button button-small button-solid-norm"
                        onClick={() => {
                            void Notification.requestPermission().finally(done);
                        }}
                    >
                        {c('vd:Chat').t`Turn on notifications`}
                    </button>
                    <button type="button" className="button button-small button-ghost-weak" onClick={done}>
                        {c('vd:Chat').t`Not now`}
                    </button>
                </div>
            )}
            <div className="flex-1 w-full" data-vd-chat-slot />
        </div>
    );
};

export default ChatContainer;
