/*
 * vaultdrive office editor: runs x2t, ONLYOFFICE's converter compiled to WebAssembly, in a Web
 * Worker, so that converting a document (on opening it, and on every save) does not hold up the
 * page's main thread, which the editor needs for typing. See web/office/README.md.
 *
 * Messages in:  {id, bytes: Uint8Array, from, to, media: {name: Uint8Array}}
 * Messages out: {id, bytes, images} or {id, error}
 *
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */
(function () {
    'use strict';

    // The ?v=... this worker was started with, passed on to x2t for cache busting.
    var versionQuery = self.location.search;
    // x2t.js is an Emscripten build that picks up a global Module. Its own locateFile (CryptPad's
    // build) would fetch x2t.wasm next to this script with no version query, so the worker
    // fetches it itself, with the query, and hands it over as wasmBinary. install.sh puts this
    // worker in the x2t/ directory, next to x2t.js and x2t.wasm.
    var x2tPromise = fetch('x2t.wasm' + versionQuery, { credentials: 'same-origin' })
        .then(function (r) {
            if (!r.ok) {
                throw new Error('could not load the converter (' + r.status + ')');
            }
            return r.arrayBuffer();
        })
        .then(function (wasm) {
            return new Promise(function (resolve, reject) {
                self.Module = {
                    wasmBinary: wasm,
                    onRuntimeInitialized: function () {
                        var x2t = self.Module;
                        ['/working', '/working/media', '/working/fonts', '/working/themes'].forEach(function (d) {
                            try {
                                x2t.FS.mkdir(d);
                            } catch (e) {
                                /* exists */
                            }
                        });
                        resolve(x2t);
                    },
                    onAbort: function (what) {
                        reject(new Error('could not load the converter (' + what + ')'));
                    },
                };
                importScripts('x2t.js' + versionQuery);
            });
        });

    var clearDir = function (x2t, dir) {
        try {
            x2t.FS.readdir(dir).forEach(function (f) {
                if (f !== '.' && f !== '..') {
                    try {
                        x2t.FS.unlink(dir + '/' + f);
                    } catch (e) {
                        /* a directory */
                    }
                }
            });
        } catch (e) {
            /* missing */
        }
    };

    var convert = function (x2t, bytes, from, to, media) {
        clearDir(x2t, '/working/media');
        clearDir(x2t, '/working');
        try {
            var input = '/working/in.' + from;
            var output = '/working/out.' + to;
            x2t.FS.writeFile(input, bytes);
            Object.keys(media || {}).forEach(function (name) {
                x2t.FS.writeFile('/working/media/' + name, media[name]);
            });
            var params =
                '<?xml version="1.0" encoding="utf-8"?>' +
                '<TaskQueueDataConvert xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">' +
                '<m_sFileFrom>' + input + '</m_sFileFrom>' +
                '<m_sThemeDir>/working/themes</m_sThemeDir>' +
                '<m_sFileTo>' + output + '</m_sFileTo>' +
                '<m_bIsNoBase64>false</m_bIsNoBase64>' +
                '</TaskQueueDataConvert>';
            x2t.FS.writeFile('/working/params.xml', params);
            var code = x2t.ccall('main1', 'number', ['string'], ['/working/params.xml']);
            var result;
            try {
                result = x2t.FS.readFile(output);
            } catch (e) {
                throw new Error('conversion ' + from + ' to ' + to + ' failed (x2t ' + code + ')');
            }
            var images = {};
            if (to === 'bin') {
                x2t.FS.readdir('/working/media').forEach(function (f) {
                    if (f !== '.' && f !== '..') {
                        images[f] = x2t.FS.readFile('/working/media/' + f);
                    }
                });
            }
            return { bytes: result, images: images };
        } finally {
            // Leave no copy of the file in the converter's memory.
            clearDir(x2t, '/working/media');
            clearDir(x2t, '/working');
        }
    };

    self.onmessage = function (ev) {
        var m = ev.data || {};
        x2tPromise
            .then(function (x2t) {
                var r = convert(x2t, m.bytes, m.from, m.to, m.media);
                var transfer = [r.bytes.buffer];
                Object.keys(r.images).forEach(function (n) {
                    transfer.push(r.images[n].buffer);
                });
                self.postMessage({ id: m.id, bytes: r.bytes, images: r.images }, transfer);
            })
            .catch(function (e) {
                self.postMessage({ id: m.id, error: String((e && e.message) || e) });
            });
    };
})();
