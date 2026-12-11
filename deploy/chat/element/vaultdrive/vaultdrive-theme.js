// vaultdrive Chat: inside Drive, chat looks like the rest of Drive. Loaded by index.html.
//
// Drive (the page framing chat, web/chat/ChatContainer.tsx) sends its theme whenever it
// loads chat or the person changes it:
//
//   Drive -> chat  vd-chat-theme {dark, lang, dir, colors: {bg, bgWeak, bgStrong, text,
//                                 textWeak, border, primary, primaryHover, font}}
//
// Chat switches Element to its light or dark theme to match, paints Element's colour tokens
// with Drive's own colours, and takes Drive's language (Arabic is right to left). Inside
// Drive, Element's space bar is hidden: Drive's own bars are the navigation. Chat opened on
// its own is left as it is.
(() => {
    'use strict';
    const DRIVE = '@DRIVE_URL@';
    if (window.parent === window || !DRIVE.startsWith('http')) {
        return;
    }
    const root = document.documentElement;
    root.classList.add('vd-framed');
    const log = (...a) => console.info('[vaultdrive-theme]', ...a);
    const KEY = 'vd-chat-theme';

    // A colour Drive sent: CSS colour syntax only, nothing that could close the rule.
    const safe = (v) => (typeof v === 'string' && /^[#(),.%\w\s-]{1,64}$/.test(v) ? v.trim() : '');
    const font = (v) => (typeof v === 'string' && /^[\w\s,'"-]{1,200}$/.test(v) ? v.trim() : '');

    function paint(t) {
        const c = (t && t.colors) || {};
        const v = (name, value) => (safe(value) ? `${name}: ${safe(value)} !important;` : '');
        const rules = [
            v('--cpd-color-bg-canvas-default', c.bg),
            v('--cpd-color-bg-subtle-secondary', c.bgWeak),
            v('--cpd-color-bg-subtle-primary', c.bgStrong),
            v('--cpd-color-text-primary', c.text),
            v('--cpd-color-icon-primary', c.text),
            v('--cpd-color-text-secondary', c.textWeak),
            v('--cpd-color-icon-secondary', c.textWeak),
            v('--cpd-color-border-interactive-secondary', c.border),
            v('--cpd-color-separator-primary', c.border),
            v('--vd-jade', c.primary),
            v('--cpd-color-bg-accent-rest', c.primary),
            v('--cpd-color-bg-accent-hovered', c.primaryHover || c.primary),
            v('--cpd-color-text-action-accent', c.primary),
            v('--cpd-color-icon-accent-primary', c.primary),
            v('--cpd-color-border-accent', c.primary),
            v('--cpd-color-border-focused', c.primary),
            font(c.font) ? `--cpd-font-family-sans: ${font(c.font)} !important;` : '',
        ].join('\n    ');
        let style = document.getElementById('vd-drive-theme');
        if (!style) {
            style = document.createElement('style');
            style.id = 'vd-drive-theme';
            (document.head || root).appendChild(style);
        }
        // Element's theme sheets set the tokens on the page and on themed elements; !important
        // on each of them wins over those rules.
        style.textContent = `html, body, [class*="cpd-theme-"] {\n    ${rules}\n}`;
        root.classList.toggle('vd-dark', !!t.dark);
        if (t.dir === 'rtl' || t.dir === 'ltr') {
            root.dir = t.dir;
        }
    }

    const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
    async function settings() {
        for (let i = 0; i < 240; i++) {
            if (window.mxSettingsStore && window.mxSettingsStore.setValue) {
                return window.mxSettingsStore;
            }
            await sleep(250);
        }
        return null;
    }

    async function apply(t) {
        paint(t);
        localStorage.setItem(KEY, JSON.stringify(t));
        const store = await settings();
        if (!store) {
            return;
        }
        const want = t.dark ? 'dark' : 'light';
        try {
            if (store.getValue('use_system_theme')) {
                await store.setValue('use_system_theme', null, 'device', false);
            }
            if (store.getValue('theme') !== want) {
                await store.setValue('theme', null, 'device', want);
            }
        } catch (e) {
            log('theme not set', e && e.message);
        }
        // Element takes a new language on reload; do it once per change.
        const lang = typeof t.lang === 'string' ? t.lang.toLowerCase().split(/[-_]/)[0] : '';
        try {
            const current = String(store.getValue('language') || '').toLowerCase().split(/[-_]/)[0];
            if (/^[a-z]{2,3}$/.test(lang) && current && current !== lang && sessionStorage.getItem('vd-chat-lang') !== lang) {
                sessionStorage.setItem('vd-chat-lang', lang);
                await store.setValue('language', null, 'device', lang);
                log('language now', lang);
                location.reload();
            }
        } catch (e) {
            log('language not set', e && e.message);
        }
    }

    // "Open in full window" in the room list header, beside Element's own buttons: chat on its
    // own page (same site, so the same session).
    const FULL = 'vd-open-full';
    function addFullWindow() {
        const header = document.querySelector('[data-testid="room-list-header"]');
        const first = header && header.querySelector('button');
        if (!first || header.querySelector('.' + FULL)) {
            return;
        }
        const b = document.createElement('button');
        b.type = 'button';
        b.className = first.className + ' ' + FULL;
        const label = (document.documentElement.lang || '').startsWith('ar') ? 'فتح في نافذة كاملة' : 'Open in full window';
        b.title = label;
        b.setAttribute('aria-label', label);
        b.innerHTML =
            '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" ' +
            'stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 4h6v6"/><path d="M20 4l-8 8"/>' +
            '<path d="M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/></svg>';
        b.style.cssText = 'display:inline-grid;place-items:center;color:var(--cpd-color-icon-secondary)';
        b.onclick = () => window.open(location.origin + '/' + location.hash, '_blank', 'noopener');
        first.parentElement.insertBefore(b, first);
    }
    new MutationObserver(addFullWindow).observe(root, { childList: true, subtree: true });

    // The last theme Drive sent, at once, so chat does not flash the other one while loading.
    try {
        const last = JSON.parse(localStorage.getItem(KEY) || 'null');
        if (last) {
            paint(last);
        }
    } catch (e) {
        // ignore
    }

    window.addEventListener('message', (event) => {
        const msg = event.data;
        if (event.origin !== DRIVE || event.source !== window.parent || !msg || msg.type !== 'vd-chat-theme') {
            return;
        }
        apply(msg).catch((e) => log('failed', e));
    });
    window.parent.postMessage({ type: 'vd-chat-theme-request' }, DRIVE);
})();
