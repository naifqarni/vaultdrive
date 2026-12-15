// vaultdrive Conversations: the connector to the person's account. Loaded by index.html first.
//
// Conversations is its own app. People sign in to it with their account (the one Drive, Calendar
// and Docs use), and their chat keys sit behind that account's keys. Only the account's web app
// can do either, so chat loads its connector page, `@DRIVE_URL@/chat-connect`
// (web/chat/ChatConnect.tsx), in a hidden frame and asks it through postMessage. The connector
// answers only this chat origin, and this side listens only to that frame, from the Drive origin.
//
//   window.vdDrive.ready      a promise: true once the connector says it is up (the person is
//                             signed in to their account in this browser), false after a while
//                             without it (signed out, or the account's app is unreachable)
//   window.vdDrive.send(msg)  post to the connector (only after ready)
//   window.vdDrive.listen(fn) fn(msg) for every message from the connector
//   window.vdDrive.signInUrl  where the person signs in to their account (in another tab)
//   window.vdDrive.whenUp(fn) after ready came out false: load the connector again every few
//                             seconds until it is up (the person signed in meanwhile), then fn()
(() => {
    'use strict';
    const DRIVE = '@DRIVE_URL@';
    if (!DRIVE.startsWith('http')) {
        return;
    }
    const WAIT = 25000;
    const listeners = [];
    let frame = null;
    let onUp = null;
    let up;
    const ready = new Promise((resolve) => (up = resolve));
    setTimeout(() => up(false), WAIT);

    window.addEventListener('message', (event) => {
        if (!frame || event.origin !== DRIVE || event.source !== frame.contentWindow) {
            return;
        }
        const msg = event.data;
        if (!msg || typeof msg !== 'object' || typeof msg.type !== 'string') {
            return;
        }
        if (msg.type === 'vd-chat-bridge') {
            up(true);
            if (onUp) {
                const fn = onUp;
                onUp = null;
                fn();
            }
            return;
        }
        for (const fn of listeners) {
            try {
                fn(msg);
            } catch (e) {
                console.warn('[vaultdrive-bridge]', e);
            }
        }
    });

    function start() {
        if (frame) {
            return;
        }
        if (!document.body) {
            setTimeout(start, 50); // the page is still loading
            return;
        }
        frame = document.createElement('iframe');
        frame.src = DRIVE + '/chat-connect';
        frame.title = '';
        frame.setAttribute('aria-hidden', 'true');
        frame.tabIndex = -1;
        // Nothing in it takes focus or input from the chat page (a sign-in form would).
        frame.setAttribute('inert', '');
        frame.style.cssText = 'position:fixed;width:1px;height:1px;left:-10000px;top:0;border:0;opacity:0;pointer-events:none';
        document.body.appendChild(frame);
    }
    // Not from DOMContentLoaded: vaultdrive-signin.js may stop the page's load before it.
    start();

    window.vdDrive = Object.freeze({
        ready,
        send(msg) {
            if (frame && frame.contentWindow) {
                frame.contentWindow.postMessage(msg, DRIVE);
            }
        },
        listen(fn) {
            listeners.push(fn);
        },
        signInUrl: DRIVE + '/chat-connect',
        whenUp(fn) {
            onUp = fn;
            const again = () => {
                if (!onUp) {
                    return;
                }
                if (frame) {
                    frame.src = DRIVE + '/chat-connect';
                }
                setTimeout(again, 15000);
            };
            // The first load may still be on its way: give it the whole wait before reloading.
            setTimeout(again, WAIT);
        },
    });
})();
