// vaultdrive Conversations: share from Drive. Loaded by index.html before Element.
//
// Inside Drive, the message composer gets a Drive button. It asks Drive to pick an item and
// share it with the room's people (Drive's ChatShareModal: the person sees who gets access
// and confirms; the item is shared the Drive way, end-to-end encrypted, never copied here).
// Drive then hands back a link to it, which is posted in the room as an ordinary message:
//
//   chat -> Drive  vd-chat-share {roomId, roomName, members}
//   Drive -> chat  vd-chat-send {roomId, name, url, folder}
//   chat -> Drive  vd-chat-go {path}      a click on a Drive link: Drive opens it in place
(() => {
    'use strict';
    const DRIVE = '@DRIVE_URL@';
    if (window.parent === window || !DRIVE.startsWith('http')) {
        return;
    }
    const ar = () => (document.documentElement.lang || '').startsWith('ar');
    const label = () => (ar() ? 'مشاركة من Drive' : 'Share from Drive');
    const client = () => window.mxMatrixClientPeg && window.mxMatrixClientPeg.get && window.mxMatrixClientPeg.get();
    const currentRoom = () => {
        try {
            return window.mxSdkContext.roomViewStore.getRoomId();
        } catch (e) {
            return null;
        }
    };

    const ask = () => {
        const cli = client();
        const roomId = currentRoom();
        const room = cli && roomId && cli.getRoom(roomId);
        if (!room) {
            return;
        }
        const me = cli.getUserId();
        const members = room
            .getMembers()
            .filter((m) => (m.membership === 'join' || m.membership === 'invite') && m.userId !== me)
            .map((m) => m.userId);
        window.parent.postMessage({ type: 'vd-chat-share', roomId, roomName: room.name || '', members }, DRIVE);
    };

    const icon =
        '<svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">' +
        '<path d="M3 7.5A2.5 2.5 0 0 1 5.5 5h4l2 2h7A2.5 2.5 0 0 1 21 9.5v8a2.5 2.5 0 0 1-2.5 2.5h-13A2.5 2.5 0 0 1 3 17.5z"/>' +
        '<path d="M12 10.5v6M9.5 13l2.5-2.5 2.5 2.5"/></svg>';

    const addButton = () => {
        for (const actions of document.querySelectorAll('.mx_MessageComposer_actions')) {
            if (actions.querySelector('.vd-share-drive')) {
                continue;
            }
            const b = document.createElement('div');
            b.className = 'vd-share-drive';
            b.setAttribute('role', 'button');
            b.setAttribute('tabindex', '0');
            b.setAttribute('aria-label', label());
            b.title = label();
            b.innerHTML = icon;
            b.addEventListener('click', ask);
            b.addEventListener('keydown', (e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    ask();
                }
            });
            actions.insertBefore(b, actions.firstChild);
        }
    };
    const start = () => {
        new MutationObserver(addButton).observe(document.body, { childList: true, subtree: true });
        addButton();
    };
    if (document.body) {
        start();
    } else {
        document.addEventListener('DOMContentLoaded', start);
    }

    // A Drive link in a message opens in Drive itself, not in a second tab.
    document.addEventListener(
        'click',
        (e) => {
            const a = e.target && e.target.closest && e.target.closest('a[href]');
            if (!a || e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) {
                return;
            }
            let url;
            try {
                url = new URL(a.href);
            } catch (err) {
                return;
            }
            if (url.origin === DRIVE) {
                e.preventDefault();
                e.stopPropagation();
                window.parent.postMessage({ type: 'vd-chat-go', path: url.pathname + url.search }, DRIVE);
            }
        },
        true
    );

    const escape = (s) =>
        String(s).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[ch]);

    window.addEventListener('message', async (event) => {
        const msg = event.data;
        if (event.origin !== DRIVE || event.source !== window.parent || !msg || msg.type !== 'vd-chat-send') {
            return;
        }
        // Only a link back into Drive, to a room the person is in.
        let url;
        try {
            url = new URL(msg.url);
        } catch (e) {
            return;
        }
        if (url.origin !== DRIVE || typeof msg.roomId !== 'string') {
            return;
        }
        const cli = client();
        const room = cli && cli.getRoom(msg.roomId);
        if (!room || room.getMyMembership() !== 'join') {
            return;
        }
        const name = String(msg.name || '').slice(0, 255);
        const what = msg.folder ? (ar() ? 'مجلد' : 'Folder') : ar() ? 'ملف' : 'File';
        const open = ar() ? 'افتحه في Drive' : 'Open in Drive';
        await cli.sendMessage(msg.roomId, {
            msgtype: 'm.text',
            body: `📎 ${what}: ${name}\n${open}: ${url.href}`,
            format: 'org.matrix.custom.html',
            formatted_body: `📎 ${what}: <strong>${escape(name)}</strong><br><a href="${escape(url.href)}">${escape(open)}</a>`,
        });
    });
})();
