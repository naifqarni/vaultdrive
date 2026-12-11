// vaultdrive Chat: sign in with Drive. Loaded by index.html before Element starts.
//
//  - Inside Drive (the /chat page frames chat): when this browser is not signed in to chat yet,
//    Element is not started. The page asks Drive for a one-minute sign-in token
//    (POST /drive/v2/chat/session, docs/chat.md), trades it with Synapse for a login token
//    (org.matrix.login.jwt, then login/get_token) and reloads into Element with it, so the
//    person is signed in as their Drive account with no second password. When the chat
//    account in this browser is not the Drive account, it is signed out first.
//  - On its own (chat.<domain> opened directly) and signed out: a page that sends people to
//    Chat in Drive (and offers company SSO when the chat server has it on).
//  - Everywhere: Element's "download the mobile app" page is skipped; chat works in phone
//    browsers.
(() => {
    'use strict';
    const DRIVE = '@DRIVE_URL@';
    // Company SSO is a way in only when the chat server has it turned on (deploy/chat/.env).
    const SSO = '@CHAT_SSO@' === 'on';
    const log = (...a) => console.info('[vaultdrive-signin]', ...a);
    try {
        sessionStorage.setItem('skip_mobile_redirect', 'true');
    } catch (e) {
        // private mode: Element shows its mobile page, nothing else breaks
    }
    const params = new URLSearchParams(location.search);
    if (params.has('loginToken')) {
        return; // Element finishes the sign-in with it
    }
    const framed = window.parent !== window && DRIVE.startsWith('http');
    const signedIn = () => localStorage.getItem('mx_has_access_token') === 'true' || !!localStorage.getItem('mx_access_token');
    const WIPE = 'vd-chat-wipe';

    // A page of our own in place of Element: the rest of index.html (Element's scripts) is
    // never loaded.
    function takeOver() {
        window.stop();
        // Drive's colours when it sent them before (vaultdrive-theme.js keeps them).
        let t = {};
        try {
            t = (JSON.parse(localStorage.getItem('vd-chat-theme') || 'null') || {}).colors || {};
        } catch (e) {
            // light
        }
        const ok = (v, d) => (typeof v === 'string' && /^[#(),.%\w\s-]{1,64}$/.test(v) ? v : d);
        const body = document.body || document.documentElement.appendChild(document.createElement('body'));
        body.replaceChildren();
        body.style.cssText =
            `margin:0;height:100%;display:flex;align-items:center;justify-content:center;background:${ok(t.bgWeak, '#f7f9f8')};` +
            `font:16px/1.5 Inter,system-ui,-apple-system,"Segoe UI",sans-serif;color:${ok(t.text, '#1b1d1c')}`;
        const card = document.createElement('main');
        card.style.cssText = `max-width:380px;margin:24px;padding:32px 28px;background:${ok(t.bg, '#fff')};border-radius:16px;` +
            'box-shadow:0 2px 12px rgba(0,0,0,.08);text-align:center';
        body.appendChild(card);
        return card;
    }
    function el(parent, tag, text, css) {
        const e = document.createElement(tag);
        if (text) e.textContent = text;
        if (css) e.style.cssText = css;
        parent.appendChild(e);
        return e;
    }
    const button = 'display:block;margin:20px auto 0;padding:12px 20px;border:0;border-radius:10px;background:#2563eb;' +
        'color:#fff;font:600 16px/1.2 inherit;text-decoration:none;cursor:pointer';
    function page(title, text) {
        const card = takeOver();
        const logo = el(card, 'img');
        logo.src = 'vaultdrive/logo.svg';
        logo.alt = '';
        logo.width = logo.height = 48;
        el(card, 'h1', title, 'font-size:20px;margin:16px 0 8px');
        const p = el(card, 'p', text, 'margin:0;opacity:.75');
        return { card, p };
    }

    function wipeAndReload() {
        sessionStorage.setItem(WIPE, '1');
        location.reload();
    }
    async function wipe() {
        for (const k of Object.keys(localStorage)) {
            if (k.startsWith('mx_') || k.startsWith('matrix') || k.startsWith('mxjssdk')) {
                localStorage.removeItem(k);
            }
        }
        const dbs = indexedDB.databases ? await indexedDB.databases() : [];
        await Promise.all(dbs.map((d) => new Promise((r) => {
            const q = indexedDB.deleteDatabase(d.name);
            q.onsuccess = q.onerror = q.onblocked = () => r();
        })));
    }

    // Asks Drive (the parent page) for a sign-in token: {token, localpart, displayName}.
    function askDrive() {
        return new Promise((resolve, reject) => {
            const timer = setTimeout(() => reject(new Error('Drive did not answer')), 20000);
            window.addEventListener('message', function on(event) {
                const msg = event.data;
                if (event.origin !== DRIVE || event.source !== window.parent || !msg || msg.type !== 'vd-chat-session') {
                    return;
                }
                window.removeEventListener('message', on);
                clearTimeout(timer);
                msg.token ? resolve(msg) : reject(new Error(msg.error || 'Drive could not sign you in to chat'));
            });
            window.parent.postMessage({ type: 'vd-chat-session-request' }, DRIVE);
        });
    }

    async function matrix(path, body, token) {
        const res = await fetch(location.origin + path, {
            method: 'POST',
            headers: Object.assign({ 'Content-Type': 'application/json' }, token ? { Authorization: 'Bearer ' + token } : {}),
            body: JSON.stringify(body || {}),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
            const err = new Error(data.error || 'chat server answered ' + res.status);
            err.retryAfter = res.status === 429 ? data.retry_after_ms || 60000 : 0;
            throw err;
        }
        return data;
    }

    async function signInWithDrive() {
        const { p, card } = page('Opening Conversations', 'Signing you in with your Drive account…');
        try {
            if (sessionStorage.getItem(WIPE)) {
                await wipe();
                sessionStorage.removeItem(WIPE);
            }
            const s = await askDrive();
            const login = await matrix('/_matrix/client/v3/login', {
                type: 'org.matrix.login.jwt',
                token: s.token,
                initial_device_display_name: 'vaultdrive sign-in',
            });
            // Synapse hands out one login token per person a minute: a second browser signing in
            // within that minute waits for it.
            let loginToken;
            for (let tries = 0; !loginToken; tries++) {
                try {
                    loginToken = (await matrix('/_matrix/client/v1/login/get_token', {}, login.access_token)).login_token;
                } catch (e) {
                    if (!e.retryAfter || tries >= 2) {
                        throw e;
                    }
                    p.textContent = 'Almost there: signing you in again in a moment…';
                    await new Promise((r) => setTimeout(r, Math.min(e.retryAfter, 65000) + 500));
                }
            }
            await matrix('/_matrix/client/v3/logout', {}, login.access_token).catch(() => {});
            localStorage.setItem('mx_sso_hs_url', location.origin);
            location.replace(location.pathname + '?loginToken=' + encodeURIComponent(loginToken) + (location.hash || '#/home'));
        } catch (e) {
            log('sign-in failed', e);
            p.textContent = 'Conversations could not sign you in with your Drive account (' + (e && e.message) + ').';
            const again = el(card, 'button', 'Try again', button);
            again.onclick = () => location.reload();
        }
    }

    if (framed) {
        if (sessionStorage.getItem(WIPE) || !signedIn()) {
            signInWithDrive();
            return;
        }
        // Signed in already: make sure it is as the Drive account.
        askDrive().then((s) => {
            const user = localStorage.getItem('mx_user_id') || '';
            if (s.localpart && user && !user.startsWith('@' + s.localpart + ':')) {
                log('chat is signed in as', user, 'not the Drive account; switching');
                wipeAndReload();
            }
        }, (e) => log('could not check the chat account', e && e.message));
        return;
    }

    if (signedIn() || (SSO && params.get('vd') === 'sso')) {
        return; // Element as usual (with vd=sso it goes straight to company SSO)
    }
    const { card } = page('Conversations', 'Conversations is part of vaultdrive. Open it in Drive and you are signed in with your Drive account.');
    if (DRIVE.startsWith('http')) {
        const open = el(card, 'a', 'Open Conversations in Drive', button);
        open.href = DRIVE + '/u/0/chat';
    }
    if (SSO) {
        const sso = el(card, 'a', 'Sign in with company SSO instead', 'display:inline-block;margin-top:16px;color:#2563eb;font-size:14px');
        sso.href = location.pathname + '?vd=sso' + location.hash;
    }
})();
