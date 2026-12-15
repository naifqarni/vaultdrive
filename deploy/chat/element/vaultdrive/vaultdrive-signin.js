// vaultdrive Conversations: sign in with the account. Loaded by index.html before Element starts,
// after vaultdrive-bridge.js.
//
//  - Not signed in to chat yet in this browser: Element is not started. The page asks the
//    connector (vaultdrive-bridge.js, Drive's /chat-connect) for a one-minute sign-in token
//    (POST /chat/v1/session, docs/chat.md), trades it with Synapse for a login token
//    (org.matrix.login.jwt, then login/get_token) and reloads into Element with it, so the
//    person is signed in as their account with no second password.
//  - Not signed in to their account either: a page with a Sign in button. It opens the
//    account's own sign-in (the organization's, with its company sign-in where it has one) in a
//    new tab, and this page goes on by itself once the connector answers.
//  - Signed in to chat already: when the account signed in in this browser is another one, chat
//    signs out first.
//  - Everywhere: Element's "download the mobile app" page is skipped; chat works in phone
//    browsers.
(() => {
    'use strict';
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
    const drive = window.vdDrive;
    const signedIn = () => localStorage.getItem('mx_has_access_token') === 'true' || !!localStorage.getItem('mx_access_token');
    const WIPE = 'vd-chat-wipe';
    const PATIENT = 'vd-chat-patient';

    // A page of our own in place of Element: the rest of index.html (Element's scripts) is
    // never loaded.
    function takeOver() {
        window.stop();
        const dark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
        const body = document.body || document.documentElement.appendChild(document.createElement('body'));
        // Everything but the connector's hidden frame (vaultdrive-bridge.js).
        for (const child of [...body.children]) {
            if (child.tagName !== 'IFRAME') {
                child.remove();
            }
        }
        body.style.cssText =
            `margin:0;height:100%;display:flex;align-items:center;justify-content:center;background:${dark ? '#15171a' : '#f7f9f8'};` +
            `font:16px/1.5 Inter,system-ui,-apple-system,"Segoe UI",sans-serif;color:${dark ? '#e8eaed' : '#1b1d1c'}`;
        const card = document.createElement('main');
        card.style.cssText = `max-width:380px;margin:24px;padding:32px 28px;background:${dark ? '#1f2226' : '#fff'};border-radius:16px;` +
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

    // Asks the connector for a sign-in token: {token, localpart, displayName}.
    function askDrive() {
        return new Promise((resolve, reject) => {
            let done = false;
            const timer = setTimeout(() => {
                done = true;
                reject(new Error('your account did not answer'));
            }, 20000);
            drive.listen((msg) => {
                if (done || msg.type !== 'vd-chat-session') {
                    return;
                }
                done = true;
                clearTimeout(timer);
                msg.token ? resolve(msg) : reject(new Error(msg.error || 'could not sign you in'));
            });
            drive.send({ type: 'vd-chat-session-request' });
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

    // Signing in happens in another tab, the account's own; this page carries on by itself
    // once the person is signed in there.
    function signInPage() {
        const { card, p } = page('Conversations', 'Sign in with your account to open your conversations.');
        const go = el(card, 'a', 'Sign in', button);
        go.href = drive.signInUrl;
        go.target = '_blank';
        go.rel = 'noopener';
        go.addEventListener('click', () => {
            p.textContent = 'Sign in in the new tab. Conversations opens here once you are signed in.';
        });
        // Up after all (signed in meanwhile, or just slow): start again, and this time give the
        // connector its whole wait, so a slow one does not bring this page back here for ever.
        drive.whenUp(() => {
            sessionStorage.setItem(PATIENT, '1');
            location.reload();
        });
        if (SSO) {
            const sso = el(card, 'a', 'Sign in with company SSO instead', 'display:inline-block;margin-top:16px;color:#2563eb;font-size:14px');
            sso.href = location.origin + '/?vd=sso' + location.hash;
        }
    }

    async function signIn() {
        const { p, card } = page('Opening Conversations', 'Signing you in with your account…');
        try {
            if (sessionStorage.getItem(WIPE)) {
                await wipe();
                sessionStorage.removeItem(WIPE);
            }
            // A signed-out connector never says so (the account's sign-in page takes its place),
            // so Sign in is offered after a few seconds; should the connector come up after all,
            // the page goes on by itself (whenUp).
            const patient = sessionStorage.getItem(PATIENT) === '1';
            sessionStorage.removeItem(PATIENT);
            const quick = patient
                ? await drive.ready
                : await Promise.race([drive.ready, new Promise((r) => setTimeout(() => r(null), 6000))]);
            if (quick !== true) {
                signInPage();
                return;
            }
            const s = await askDrive();
            const login = await matrix('/_matrix/client/v3/login', {
                type: 'org.matrix.login.jwt',
                token: s.token,
                initial_device_display_name: 'vaultdrive sign-in',
            });
            if (typeof login.access_token !== 'string' || !login.access_token) {
                throw new Error('the chat server did not sign you in');
            }
            // Synapse hands out one login token per person a minute: a second browser signing in
            // within that minute waits for it.
            let loginToken;
            for (let tries = 0; !loginToken; tries++) {
                try {
                    loginToken = (await matrix('/_matrix/client/v1/login/get_token', {}, login.access_token)).login_token;
                    if (typeof loginToken !== 'string' || !loginToken) {
                        throw new Error('the chat server gave no sign-in token');
                    }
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
            // Always this origin's root: a path such as //evil.example would otherwise make the
            // address another site's and hand it the token.
            location.replace(location.origin + '/?loginToken=' + encodeURIComponent(loginToken) + (location.hash || '#/home'));
        } catch (e) {
            log('sign-in failed', e);
            p.textContent = 'Conversations could not sign you in with your account (' + (e && e.message) + ').';
            const again = el(card, 'button', 'Try again', button);
            again.onclick = () => location.reload();
        }
    }

    if (SSO && params.get('vd') === 'sso') {
        return; // Element straight to company SSO
    }
    if (!drive) {
        return; // no account to sign in with: Element as it is
    }
    if (sessionStorage.getItem(WIPE) || !signedIn()) {
        signIn();
        return;
    }
    // Signed in already: make sure it is as the account signed in in this browser. When the
    // person is signed out of their account, chat keeps its own session (it is its own app).
    drive.ready
        .then((ok) => (ok ? askDrive() : null))
        .then((s) => {
            const user = localStorage.getItem('mx_user_id') || '';
            if (s && s.localpart && user && !user.startsWith('@' + s.localpart + ':')) {
                log('chat is signed in as', user, 'not the account signed in here; switching');
                wipeAndReload();
            }
        })
        .catch((e) => log('could not check the chat account', e && e.message));
})();
