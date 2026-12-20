// vaultdrive diagram editor: runs before draw.io in editor.html. SPDX-License-Identifier: Apache-2.0
//
// draw.io (https://github.com/jgraph/drawio) runs here in embed mode: the Drive page frames this
// page, hands it the decrypted diagram over postMessage and gets the edited one (and its changes,
// for co-editing) back the same way. This page never sees a key and never talks to the server.
// See web/diagrams/README.md, "Security".
//
// What this script adds to draw.io's own embed mode:
//   - It answers only the Drive page named in its URL (?vdparent=<origin>), and only if that is
//     drive.<the same domain> (or its own origin, on a single-host setup). draw.io itself takes
//     messages from its parent window whatever its origin; here a message from the parent window
//     with any other origin never reaches it.
//   - Only the URL parameters below reach draw.io: no dev mode, plugins, configuration or file
//     URLs from the address or its fragment.
//   - It runs only in a frame, and connects only to draw.io's own files.
//   - What draw.io keeps in this origin's storage is wiped when it starts and when it closes.
(function () {
    'use strict';

    // Only ever in Drive's frame. Opened on its own (by a link, or window.open from another site,
    // which would make that site its opener, whose messages draw.io prefers), nothing loads.
    if (window.parent === window || window.opener) {
        window.stop();
        document.documentElement.innerHTML = '';
        throw new Error('the diagram editor runs only in Drive');
    }

    var params = new URLSearchParams(location.search);

    // The Drive page that frames this one: drive.<domain> for office.<domain> (Drive on localhost
    // frames office.localhost), or this page's own origin on a single-host setup.
    var parentOrigin = (function () {
        var asked = params.get('vdparent') || '';
        var port = location.port ? ':' + location.port : '';
        var allowed = [location.origin];
        if (location.hostname.indexOf('office.') === 0) {
            var base = location.hostname.slice('office.'.length);
            allowed.push(location.protocol + '//drive.' + base + port);
            if (base === 'localhost') {
                allowed.push(location.protocol + '//localhost' + port);
            }
        }
        return allowed.indexOf(asked) !== -1 ? asked : location.origin;
    })();
    var isolated = parentOrigin !== location.origin;
    window.VD_PARENT_ORIGIN = parentOrigin;

    // draw.io's parameters, all fixed here but the language, the theme and read-only viewing.
    var lang = params.get('lang') || '';
    var clean = new URLSearchParams({
        embed: '1',
        proto: 'json',
        spin: '1',
        libraries: '1',
        noExitBtn: '1',
        saveAndExit: '0',
        // No storage, cloud services, plugins, logging or network features (Init.js, App.js).
        stealth: '1',
        lockdown: '1',
        local: '1',
        plugins: '0',
        pwa: '0',
        sync: 'manual',
    });
    if (/^[a-zA-Z_-]{2,10}$/.test(lang)) {
        clean.set('lang', lang);
    }
    if (params.get('dark') === '1') {
        clean.set('dark', '1');
    }
    if (params.get('vdnoprint') === '1') {
        clean.set('vdnoprint', '1');
    }
    if (params.get('vdnodownload') === '1') {
        clean.set('vdnodownload', '1');
    }
    clean.set('vdparent', parentOrigin);
    // Always, and with no fragment: draw.io also reads parameters from a #P{...} fragment.
    history.replaceState(null, '', location.pathname + '?' + clean.toString());

    // Connections only to draw.io's own files: not to the co-editing relay or anything else on
    // this host, which a compromised editor could otherwise use to send a diagram away (the
    // relay of a file of its own). This policy adds to the host's; both hold.
    var policy = document.createElement('meta');
    policy.httpEquiv = 'Content-Security-Policy';
    policy.content = 'connect-src ' + location.origin + location.pathname.replace(/[^/]*$/, '') + ' blob: data:';
    document.head.appendChild(policy);
    // Messages from the parent window that are not from the Drive page never reach draw.io.
    window.addEventListener(
        'message',
        function (ev) {
            // From the Drive page, or from this origin (draw.io's own frames post to it); nothing
            // else.
            if (ev.source === window.parent ? ev.origin !== parentOrigin : ev.origin !== location.origin) {
                ev.stopImmediatePropagation();
            }
        },
        true
    );

    // Storage: on its own origin all of the origin's storage is the editors' scratch space and is
    // wiped; framed by Drive on Drive's origin, only the keys that were not there at the start.
    var stores = [];
    try {
        stores = [window.localStorage, window.sessionStorage];
    } catch (e) {
        /* storage disabled */
    }
    var keysAtStart = stores.map(function (store) {
        try {
            return Object.keys(store);
        } catch (e) {
            return [];
        }
    });
    var wipe = function () {
        stores.forEach(function (store, i) {
            try {
                if (isolated) {
                    store.clear();
                    return;
                }
                Object.keys(store).forEach(function (k) {
                    if (keysAtStart[i].indexOf(k) === -1) {
                        store.removeItem(k);
                    }
                });
            } catch (e) {
                /* storage disabled */
            }
        });
        if (!isolated) {
            return;
        }
        try {
            if (window.indexedDB && indexedDB.databases) {
                indexedDB.databases().then(function (dbs) {
                    dbs.forEach(function (db) {
                        indexedDB.deleteDatabase(db.name);
                    });
                });
            }
            if (window.caches) {
                caches.keys().then(function (keys) {
                    keys.forEach(function (k) {
                        caches.delete(k);
                    });
                });
            }
            if (navigator.serviceWorker) {
                navigator.serviceWorker.getRegistrations().then(function (regs) {
                    regs.forEach(function (r) {
                        r.unregister();
                    });
                });
            }
        } catch (e) {
            /* not available */
        }
    };
    if (isolated) {
        wipe(); // left over from a tab that crashed
    }
    window.addEventListener('pagehide', wipe);

    // To the Drive page only (PostConfig.js uses it for links).
    window.vdPost = function (msg) {
        window.parent.postMessage(JSON.stringify(msg), parentOrigin);
    };
})();
