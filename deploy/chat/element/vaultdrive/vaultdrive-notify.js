// vaultdrive Chat: notifications and the unread count, through Drive. Loaded by index.html
// before Element.
//
// Browsers do not let a page inside a frame from another site ask for notification
// permission, so inside Drive, Element could never notify. Drive (the top page) asks instead
// and shows the notifications. Here, Element's Notification is a stand-in that is always
// allowed and hands each notification to Drive:
//
//   chat -> Drive  vd-chat-notify {id, title, body}    show this notification
//   Drive -> chat  vd-chat-notify-click {id}           the person clicked it: open the room
//   chat -> Drive  vd-chat-unread {count, dot}         rooms with unread messages (title "[n]"), or
//                                                      only new activity (title "*")
//   chat -> Drive  vd-chat-rooms {rooms}               the latest rooms for Drive's Dashboard:
//                                                      [{id, name, last, ts, unread}], newest first
(() => {
    'use strict';
    const DRIVE = '@DRIVE_URL@';
    if (window.parent === window || !DRIVE.startsWith('http')) {
        return;
    }
    const send = (msg) => window.parent.postMessage(msg, DRIVE);
    const shown = new Map();
    let next = 1;

    class DriveNotification {
        constructor(title, options) {
            this.id = next++;
            this.title = String(title || '');
            this.body = String((options && options.body) || '');
            this.onclick = null;
            this.onclose = null;
            shown.set(this.id, this);
            if (shown.size > 50) {
                shown.delete(shown.keys().next().value);
            }
            send({ type: 'vd-chat-notify', id: this.id, title: this.title.slice(0, 200), body: this.body.slice(0, 500) });
        }
        close() {
            shown.delete(this.id);
        }
        addEventListener(type, fn) {
            if (type === 'click') this.onclick = fn;
            if (type === 'close') this.onclose = fn;
        }
        removeEventListener() {}
        static get permission() {
            return 'granted';
        }
        static requestPermission(cb) {
            if (typeof cb === 'function') cb('granted');
            return Promise.resolve('granted');
        }
    }
    try {
        Object.defineProperty(window, 'Notification', { value: DriveNotification, configurable: true, writable: true });
    } catch (e) {
        window.Notification = DriveNotification;
    }

    window.addEventListener('message', (event) => {
        const msg = event.data;
        if (event.origin !== DRIVE || event.source !== window.parent || !msg) {
            return;
        }
        // Drive -> chat  vd-chat-open {hash}: show this screen, e.g. "#/user/@ann:host?action=chat"
        // from Contacts' "Message". Only Element's own user and room screens.
        if (msg.type === 'vd-chat-open' && typeof msg.hash === 'string' && /^#\/(user|room)\/[^\s<>"']{1,300}$/.test(msg.hash)) {
            location.hash = msg.hash;
            return;
        }
        if (msg.type !== 'vd-chat-notify-click') {
            return;
        }
        const n = shown.get(msg.id);
        if (n && typeof n.onclick === 'function') {
            n.onclick({ target: n });
        }
    });

    // Element writes "Conversations [3] | general" when 3 rooms have unread messages.
    // "Conversations *" when there is new activity without a notification: a dot.
    let last = '';
    function count() {
        const m = /\[(\d+)\]/.exec(document.title);
        const n = m ? Number(m[1]) : 0;
        const dot = !n && / \*( |$)/.test(document.title);
        const key = n + ':' + dot;
        if (key !== last) {
            last = key;
            send({ type: 'vd-chat-unread', count: n, dot });
        }
    }
    const watch = () => {
        const title = document.querySelector('title');
        if (title) {
            new MutationObserver(count).observe(title, { childList: true, characterData: true, subtree: true });
            count();
        }
    };
    if (document.querySelector('title')) {
        watch();
    } else {
        document.addEventListener('DOMContentLoaded', watch);
    }

    // Desktop notifications on in Element (it asks only when the browser could say no).
    (async () => {
        for (let i = 0; i < 240; i++) {
            const store = window.mxSettingsStore;
            if (store && store.setValue) {
                try {
                    if (!store.getValue('notificationsEnabled')) {
                        await store.setValue('notificationsEnabled', null, 'device', true);
                    }
                    return;
                } catch (e) {
                    // Element is still starting: try again
                }
            }
            await new Promise((r) => setTimeout(r, 250));
        }
    })();

    // The Dashboard's Conversations card: the most recent rooms, their last message and unread
    // count, read from Element's own client once it is running. Sent again when they change.
    (async () => {
        let client = null;
        for (let i = 0; i < 480 && !client; i++) {
            const peg = window.mxMatrixClientPeg;
            client = peg && (peg.get ? peg.get() : null);
            if (!client) {
                await new Promise((r) => setTimeout(r, 250));
            }
        }
        if (!client) {
            return;
        }
        let sent = '';
        let timer = 0;
        const lastMessage = (room) => {
            const events = (room.getLiveTimeline && room.getLiveTimeline().getEvents()) || [];
            for (let i = events.length - 1; i >= 0; i--) {
                const ev = events[i];
                if (ev.getType() === 'm.room.message' && !ev.isRedacted()) {
                    const body = String((ev.getContent() || {}).body || '');
                    const who = ev.sender && ev.sender.name;
                    const direct = room.getJoinedMemberCount && room.getJoinedMemberCount() <= 2;
                    return { text: (who && !direct ? who + ': ' : '') + body.replace(/\s+/g, ' ').slice(0, 200), ts: ev.getTs() };
                }
            }
            return { text: '', ts: room.getLastActiveTimestamp ? room.getLastActiveTimestamp() : 0 };
        };
        const report = () => {
            timer = 0;
            const rooms = client
                .getVisibleRooms()
                .filter((r) => r.getMyMembership() === 'join')
                .map((r) => {
                    const last = lastMessage(r);
                    return { id: r.roomId, name: r.name || '', last: last.text, ts: last.ts || 0, unread: r.getUnreadNotificationCount() || 0 };
                })
                .sort((a, b) => b.ts - a.ts)
                .slice(0, 8);
            const key = JSON.stringify(rooms);
            if (key !== sent) {
                sent = key;
                send({ type: 'vd-chat-rooms', rooms });
            }
        };
        const soon = () => {
            if (!timer) {
                timer = setTimeout(report, 1000);
            }
        };
        ['sync', 'Room.timeline', 'Room.receipt', 'Room.name', 'Room.myMembership'].forEach((name) => client.on(name, soon));
        soon();
    })();
})();
