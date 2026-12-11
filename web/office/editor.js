// vaultdrive office editor. SPDX-License-Identifier: AGPL-3.0-or-later
//
// Runs ONLYOFFICE's editors with no document server, the way CryptPad does
// (https://github.com/cryptpad/cryptpad, www/common/onlyoffice/inner.js, AGPL-3.0, whose
// approach and message formats this follows):
//
//   - x2t, ONLYOFFICE's converter compiled to WebAssembly, turns the .xlsx/.docx/.pptx into the
//     editor's internal "Editor.bin" format, and back again when saving;
//   - the editor's server connection is replaced by a mock (connectMockServer in CryptPad's
//     build of api.js). Its lock and change messages go through a transport that orders them:
//     the server's co-editing relay (docs/office-relay.md), with every message encrypted under
//     a key the parent derives from the file's content key, or, for one editor alone, a loop
//     in this page. Every editor applies the ordered messages the same way, so they agree on
//     who holds which lock; one of them (the lowest connection id) saves for all;
//   - the file comes from, and goes back to, the parent page (the Drive app) over postMessage.
//     The Drive app decrypts it before and encrypts it after; this page never talks to the
//     server and never sees a key.
//
// Security (web/office/README.md, "Security"): this page holds the decrypted file, so it runs on
// a host of its own (office.<domain>) in a sandboxed frame, under a CSP that lets it load and
// send nothing outside that host. It answers only the Drive page named in its URL
// (#parent=<origin>), and only if that is drive.<the same domain> (or its own origin, on a
// single-host setup). Links in documents open through Drive, which asks first. What the editor
// keeps in this origin's storage is wiped when it starts and when it closes.
//
// Messages, all {vdOffice: <type>, ...}, only from and to that parent:
//   parent -> editor  open {name, bytes, readOnly, user: {id, name}, lang, dark,
//                           rev, collab: {url, key}}   rev: the revision bytes are from;
//                                             collab: the relay's websocket URL and AES key
//                     save                      save now (a Save button, or before leaving)
//                     saved {id, rev} / saveFailed {id, message}
//                     revision {rev, bytes} / revisionFailed {rev, message}
//                     close                     leave the relay
//   editor -> parent  loaded                    this page is ready for "open"
//                     ready                     the document is open
//                     dirty {dirty}             there are changes not yet handed back
//                     save {id, bytes, name}    the edited file; answer with saved/saveFailed
//                     idle                      nothing for this editor to store
//                     needRevision {rev}        the other editors started from revision rev
//                     members {members}         who has the file open
//                     offline                   the relay connection was lost
//                     openLink {url}            the person clicked a link in the document
//                     error {message}
(function () {
    'use strict';

    var TYPES = {
        xlsx: { documentType: 'cell', kind: 'sheet' },
        xlsm: { documentType: 'cell', kind: 'sheet', saveAs: 'xlsx' },
        xls: { documentType: 'cell', kind: 'sheet', saveAs: 'xlsx' },
        ods: { documentType: 'cell', kind: 'sheet', saveAs: 'xlsx' },
        csv: { documentType: 'cell', kind: 'sheet' },
        docx: { documentType: 'word', kind: 'doc' },
        doc: { documentType: 'word', kind: 'doc', saveAs: 'docx' },
        odt: { documentType: 'word', kind: 'doc', saveAs: 'docx' },
        rtf: { documentType: 'word', kind: 'doc', saveAs: 'docx' },
        txt: { documentType: 'word', kind: 'doc' },
        pptx: { documentType: 'slide', kind: 'presentation' },
        ppt: { documentType: 'slide', kind: 'presentation', saveAs: 'pptx' },
        odp: { documentType: 'slide', kind: 'presentation', saveAs: 'pptx' },
    };
    // The ?v=... this script was loaded with, passed on to x2t for cache busting.
    var versionQuery = document.currentScript ? new URL(document.currentScript.src).search : '';
    // How long after the last change the file is handed back to be saved.
    var AUTOSAVE_MS = 4000;

    var state = {
        doc: null, // {name, ext, type, readOnly}
        docEditor: null,
        media: {}, // image name -> {bytes: Uint8Array, url}
        dirty: false,
        saving: null, // id of the save in flight
        saveAgain: false,
        autosaveTimer: null,
        pendingSaves: {},
        saveSeq: 0,
    };

    // The Drive page that frames this one: drive.<domain> for office.<domain> (Drive on localhost
    // frames office.localhost), or this page's own origin on a single-host setup.
    var parentOrigin = (function () {
        var asked = new URLSearchParams(location.hash.slice(1)).get('parent') || '';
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
    // On its own origin, everything in this origin's storage is the editor's.
    var isolated = parentOrigin !== location.origin;

    var post = function (msg, transfer) {
        msg.vdOffice = msg.vdOffice || msg.type;
        delete msg.type;
        window.parent.postMessage(msg, parentOrigin, transfer || []);
    };

    // Storage --------------------------------------------------------------------------------
    //
    // ONLYOFFICE keeps settings and a few recent items (symbols, fonts, zoom) in localStorage. On
    // its own origin all of the origin's storage is wiped; framed by Drive on Drive's origin, only
    // the keys that were not there when this page started (Drive's own stay).
    var keysAtStart = {};
    [window.localStorage, window.sessionStorage].forEach(function (store, i) {
        try {
            keysAtStart[i] = Object.keys(store);
        } catch (e) {
            keysAtStart[i] = [];
        }
    });
    var wipeStorage = function () {
        [window.localStorage, window.sessionStorage].forEach(function (store, i) {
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
            return Promise.resolve();
        }
        var jobs = [];
        try {
            if (window.indexedDB && indexedDB.databases) {
                jobs.push(
                    indexedDB.databases().then(function (dbs) {
                        dbs.forEach(function (db) {
                            indexedDB.deleteDatabase(db.name);
                        });
                    })
                );
            }
            if (window.caches) {
                jobs.push(
                    caches.keys().then(function (keys) {
                        return Promise.all(keys.map(function (k) {
                            return caches.delete(k);
                        }));
                    })
                );
            }
            if (navigator.serviceWorker) {
                jobs.push(
                    navigator.serviceWorker.getRegistrations().then(function (regs) {
                        return Promise.all(regs.map(function (r) {
                            return r.unregister();
                        }));
                    })
                );
            }
        } catch (e) {
            /* not available */
        }
        return Promise.all(jobs).catch(function () {});
    };
    if (isolated) {
        wipeStorage(); // left over from a tab that crashed
    }
    window.addEventListener('pagehide', function () {
        wipeStorage();
    });

    // Links in the document open through Drive, which asks the person first: this frame may not
    // open windows itself (no allow-popups in its sandbox).
    var openLink = function (url) {
        try {
            var u = new URL(String(url), location.href);
            if (u.protocol === 'http:' || u.protocol === 'https:' || u.protocol === 'mailto:') {
                post({ vdOffice: 'openLink', url: u.href });
            }
        } catch (e) {
            /* ignore */
        }
        return null;
    };
    var guardWindow = function (w) {
        try {
            w.open = openLink;
        } catch (e) {
            /* ignore */
        }
    };
    guardWindow(window);
    var status = function (text) {
        var el = document.getElementById('status');
        if (el) {
            el.textContent = text || '';
        }
    };
    var fail = function (message, err) {
        if (err) {
            console.error(err);
        }
        status(message);
        post({ vdOffice: 'error', message: message });
    };

    // x2t -------------------------------------------------------------------------------------

    var x2tPromise = null;
    var getX2T = function () {
        if (x2tPromise) {
            return x2tPromise;
        }
        x2tPromise = new Promise(function (resolve, reject) {
            // x2t.js is an Emscripten build that picks up a global Module.
            window.Module = {
                onRuntimeInitialized: function () {
                    var x2t = window.Module;
                    ['/working', '/working/media', '/working/fonts', '/working/themes'].forEach(function (d) {
                        try {
                            x2t.FS.mkdir(d);
                        } catch (e) {
                            /* exists */
                        }
                    });
                    resolve(x2t);
                },
            };
            var s = document.createElement('script');
            // x2t.js reads its own src attribute as an absolute URL.
            s.src = new URL('x2t/x2t.js' + versionQuery, location.href).href;
            s.onerror = function () {
                reject(new Error('could not load the converter'));
            };
            document.head.appendChild(s);
        });
        return x2tPromise;
    };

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

    // Converts bytes of `from` (a file extension, or "bin") to `to`. Media are written in for
    // exports; on imports the extracted media are returned.
    var convert = function (bytes, from, to, media) {
        return getX2T().then(function (x2t) {
            clearDir(x2t, '/working/media');
            clearDir(x2t, '/working');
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
            // Leave no copy of the file in the converter's memory.
            clearDir(x2t, '/working/media');
            clearDir(x2t, '/working');
            return { bytes: result, images: images };
        });
    };

    // Inline strings -----------------------------------------------------------------------------
    //
    // x2t imports spreadsheet cells stored as inline strings (<c t="inlineStr"><is>...</is></c>,
    // as written by openpyxl, pandas and many exporters) wrongly: each shows the sheet's first
    // string. Shared strings import fine, so such files are rewritten to use them first.

    var u16 = function (b, o) {
        return b[o] | (b[o + 1] << 8);
    };
    var u32 = function (b, o) {
        return (b[o] | (b[o + 1] << 8) | (b[o + 2] << 16) | (b[o + 3] << 24)) >>> 0;
    };
    var inflate = function (data) {
        var ds = new DecompressionStream('deflate-raw');
        return new Response(new Blob([data]).stream().pipeThrough(ds)).arrayBuffer().then(function (b) {
            return new Uint8Array(b);
        });
    };
    // Reads a zip file: [{name, data}] in order.
    var readZip = function (buf) {
        var eocd = buf.length - 22;
        while (eocd >= 0 && u32(buf, eocd) !== 0x06054b50) {
            eocd--;
        }
        if (eocd < 0) {
            return Promise.reject(new Error('not a zip file'));
        }
        var count = u16(buf, eocd + 10);
        var p = u32(buf, eocd + 16);
        var jobs = [];
        var dec = new TextDecoder();
        for (var i = 0; i < count; i++) {
            var method = u16(buf, p + 10);
            var size = u32(buf, p + 20);
            var nameLen = u16(buf, p + 28);
            var local = u32(buf, p + 42);
            var name = dec.decode(buf.subarray(p + 46, p + 46 + nameLen));
            var start = local + 30 + u16(buf, local + 26) + u16(buf, local + 28);
            var data = buf.subarray(start, start + size);
            jobs.push(
                (function (name, data, method) {
                    if (method === 0) {
                        return Promise.resolve({ name: name, data: data });
                    }
                    if (method !== 8) {
                        return Promise.reject(new Error('unsupported zip method ' + method));
                    }
                    return inflate(data).then(function (d) {
                        return { name: name, data: d };
                    });
                })(name, data, method)
            );
            p += 46 + nameLen + u16(buf, p + 30) + u16(buf, p + 32);
        }
        return Promise.all(jobs);
    };
    var crcTable = null;
    var crc32 = function (data) {
        if (!crcTable) {
            crcTable = new Uint32Array(256);
            for (var n = 0; n < 256; n++) {
                var c = n;
                for (var k = 0; k < 8; k++) {
                    c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
                }
                crcTable[n] = c >>> 0;
            }
        }
        var crc = 0xffffffff;
        for (var i = 0; i < data.length; i++) {
            crc = crcTable[(crc ^ data[i]) & 0xff] ^ (crc >>> 8);
        }
        return (crc ^ 0xffffffff) >>> 0;
    };
    // Writes a zip file with the entries stored (x2t reads it straight away; nothing keeps it).
    var writeZip = function (entries) {
        var enc = new TextEncoder();
        var parts = [];
        var central = [];
        var offset = 0;
        var w16 = function (a, v) {
            a.push(v & 0xff, (v >>> 8) & 0xff);
        };
        var w32 = function (a, v) {
            a.push(v & 0xff, (v >>> 8) & 0xff, (v >>> 16) & 0xff, (v >>> 24) & 0xff);
        };
        entries.forEach(function (e) {
            var name = enc.encode(e.name);
            var crc = crc32(e.data);
            var h = [];
            w32(h, 0x04034b50); w16(h, 20); w16(h, 0x0800); w16(h, 0); w16(h, 0); w16(h, 0x21);
            w32(h, crc); w32(h, e.data.length); w32(h, e.data.length); w16(h, name.length); w16(h, 0);
            parts.push(new Uint8Array(h), name, e.data);
            var c = [];
            w32(c, 0x02014b50); w16(c, 20); w16(c, 20); w16(c, 0x0800); w16(c, 0); w16(c, 0); w16(c, 0x21);
            w32(c, crc); w32(c, e.data.length); w32(c, e.data.length); w16(c, name.length);
            w16(c, 0); w16(c, 0); w16(c, 0); w16(c, 0); w32(c, 0); w32(c, offset);
            central.push(new Uint8Array(c), name);
            offset += h.length + name.length + e.data.length;
        });
        var size = central.reduce(function (n, a) {
            return n + a.length;
        }, 0);
        var end = [];
        w32(end, 0x06054b50); w16(end, 0); w16(end, 0); w16(end, entries.length); w16(end, entries.length);
        w32(end, size); w32(end, offset); w16(end, 0);
        var all = parts.concat(central, [new Uint8Array(end)]);
        var out = new Uint8Array(offset + size + end.length);
        var at = 0;
        all.forEach(function (a) {
            out.set(a, at);
            at += a.length;
        });
        return out;
    };

    var SST_TYPE = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings';
    var SST_CT = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml';
    var INLINE_CELL = /<c\b([^>]*?)\s+t="inlineStr"([^>/]*)>([\s\S]*?)<\/c>/g;

    // Rewrites inline-string cells as shared strings. Resolves to the bytes to open: the input
    // itself when it has none, or when anything about it is unexpected.
    var fixInlineStrings = function (bytes) {
        return readZip(bytes)
            .then(function (entries) {
                var dec = new TextDecoder();
                var enc = new TextEncoder();
                var byName = {};
                entries.forEach(function (e) {
                    byName[e.name] = e;
                });
                var sheets = entries.filter(function (e) {
                    return /^xl\/worksheets\/[^/]+\.xml$/.test(e.name);
                });
                var texts = {};
                var any = false;
                sheets.forEach(function (e) {
                    var t = dec.decode(e.data);
                    texts[e.name] = t;
                    if (t.indexOf('t="inlineStr"') !== -1) {
                        any = true;
                    }
                });
                if (!any) {
                    return bytes;
                }
                var rels = byName['xl/_rels/workbook.xml.rels'];
                var types = byName['[Content_Types].xml'];
                if (!rels || !types) {
                    return bytes;
                }
                var relsText = dec.decode(rels.data);
                var sstPath = 'xl/sharedStrings.xml';
                var m = relsText.match(new RegExp('<Relationship\\b[^>]*Type="' + SST_TYPE + '"[^>]*>'));
                if (m) {
                    var target = (m[0].match(/Target="([^"]+)"/) || [])[1] || 'sharedStrings.xml';
                    sstPath = target.charAt(0) === '/' ? target.slice(1) : 'xl/' + target;
                }
                var sst = byName[sstPath];
                var sstText = sst
                    ? dec.decode(sst.data)
                    : '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
                      '<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"></sst>';
                if (/<sst\b[^>]*\/>/.test(sstText)) {
                    sstText = sstText.replace(/<sst\b([^>]*)\/>/, '<sst$1></sst>');
                }
                var count = (sstText.match(/<si[\s>]/g) || []).length;
                var added = [];
                sheets.forEach(function (e) {
                    var t = texts[e.name];
                    if (t.indexOf('t="inlineStr"') === -1) {
                        return;
                    }
                    t = t.replace(INLINE_CELL, function (all, a1, a2, inner) {
                        var is = inner.match(/<is>([\s\S]*?)<\/is>/);
                        if (!is) {
                            return all;
                        }
                        added.push('<si>' + is[1] + '</si>');
                        return '<c' + a1 + ' t="s"' + a2 + '><v>' + (count + added.length - 1) + '</v></c>';
                    });
                    e.data = enc.encode(t);
                });
                sstText = sstText
                    .replace(/(<sst\b[^>]*?)\s+(count|uniqueCount)="\d+"/g, '$1')
                    .replace(/(<sst\b[^>]*?)\s+(count|uniqueCount)="\d+"/g, '$1')
                    .replace('</sst>', added.join('') + '</sst>');
                if (sst) {
                    sst.data = enc.encode(sstText);
                } else {
                    entries.push({ name: sstPath, data: enc.encode(sstText) });
                    rels.data = enc.encode(
                        relsText.replace(
                            '</Relationships>',
                            '<Relationship Id="rIdVdSst" Type="' + SST_TYPE + '" Target="sharedStrings.xml"/></Relationships>'
                        )
                    );
                    var typesText = dec.decode(types.data);
                    if (typesText.indexOf('/' + sstPath + '"') === -1) {
                        types.data = enc.encode(
                            typesText.replace(
                                '</Types>',
                                '<Override PartName="/' + sstPath + '" ContentType="' + SST_CT + '"/></Types>'
                            )
                        );
                    }
                }
                return writeZip(entries);
            })
            .catch(function (e) {
                console.warn('inline strings not rewritten', e);
                return bytes;
            });
    };

    // External links ---------------------------------------------------------------------------
    //
    // An office file can point outside itself: pictures, templates, frames, embedded objects and
    // media "linked" by address (relationships with TargetMode="External", or an address as target). The editor's CSP keeps
    // it from fetching any of them, but x2t hangs for good on a linked picture, so a hostile file
    // would freeze the tab. They are dropped before the import; hyperlinks stay, and open only
    // when the person clicks one (through Drive, which asks first).

    // The relationship parts (*.rels) are parsed as XML, not matched as text: quotes of either
    // kind, character references ("&#69;xternal") and entities are all the same to x2t.
    var EMPTY_RELS =
        '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
        '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>';
    // The text of a relationships part without its external links, or null when it has none.
    var cleanRels = function (text) {
        var doc = new DOMParser().parseFromString(text, 'application/xml');
        var root = doc.documentElement;
        if (!root || root.localName !== 'Relationships' || doc.getElementsByTagName('parsererror').length) {
            // Not a relationships part: nothing a reader should follow.
            return EMPTY_RELS;
        }
        var dropped = false;
        Array.prototype.slice.call(root.getElementsByTagNameNS('*', 'Relationship')).forEach(function (rel) {
            var mode = (rel.getAttribute('TargetMode') || '').trim().toLowerCase();
            var type = (rel.getAttribute('Type') || '').trim();
            var target = (rel.getAttribute('Target') || '').trim();
            // An address (http:, file:, //host, \\host) is external whatever TargetMode says.
            var outside = mode === 'external' || /^([a-z][a-z0-9+.-]*:|\/\/|\\\\)/i.test(target);
            if (outside && !/\/hyperlink$/.test(type)) {
                rel.parentNode.removeChild(rel);
                dropped = true;
            }
        });
        if (doc.doctype) {
            // No entity declarations for x2t to read differently.
            doc.removeChild(doc.doctype);
            dropped = true;
        }
        return dropped ? '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' + new XMLSerializer().serializeToString(root) : null;
    };
    var dropExternalLinks = function (bytes) {
        return readZip(bytes)
            .then(function (entries) {
                var dec = new TextDecoder();
                var enc = new TextEncoder();
                var changed = false;
                entries.forEach(function (e) {
                    if (!/\.rels$/i.test(e.name)) {
                        return;
                    }
                    var out = cleanRels(dec.decode(e.data));
                    if (out !== null) {
                        e.data = enc.encode(out);
                        changed = true;
                    }
                });
                return changed ? writeZip(entries) : bytes;
            })
            .catch(function (e) {
                console.warn('external links not checked', e);
                return bytes;
            });
    };

    // The editor -------------------------------------------------------------------------------

    var getEditorWindow = function () {
        var iframe = state.docEditor && state.docEditor.getIframe();
        return iframe && iframe.contentWindow;
    };
    var getEditor = function () {
        var w = getEditorWindow();
        return w && (w.editor || w.editorCell);
    };

    var mimeOf = function (name) {
        var ext = name.split('.').pop().toLowerCase();
        return (
            { png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif', svg: 'image/svg+xml', bmp: 'image/bmp', emf: 'image/x-emf', wmf: 'image/x-wmf' }[ext] ||
            'application/octet-stream'
        );
    };
    var addMedia = function (name, bytes) {
        var url = URL.createObjectURL(new Blob([bytes], { type: mimeOf(name) }));
        state.media[name] = { bytes: bytes, url: url };
        return url;
    };
    var uniqueName = function (name) {
        var clean = (name || 'image.png').replace(/[^A-Za-z0-9._-]/g, '_');
        var n = clean;
        var i = 1;
        while (state.media[n]) {
            n = clean.replace(/(\.[^.]*)?$/, '-' + i++ + '$1');
        }
        return n;
    };

    // Asked by the editor for the URL of an image of the document.
    var getImageURL = function (name) {
        var key = (name || '').replace(/^media\//, '');
        var m = state.media[key];
        if (m) {
            try {
                var urls = getEditorWindow().AscCommon.g_oDocumentUrls;
                if (!(key in urls.getUrls())) {
                    urls.addImageUrl(key, m.url);
                }
            } catch (e) {
                /* not ready yet */
            }
            return Promise.resolve(m.url);
        }
        return Promise.resolve('');
    };

    // Images inserted by the user (Insert > Image > From file, paste, drop).
    window.APP.UploadImageFiles = function (files, type, id, jwt, cb) {
        var list = Array.prototype.slice.call(files || []);
        Promise.all(
            list.map(function (file) {
                return file.arrayBuffer().then(function (buf) {
                    var name = uniqueName(file.name);
                    var url = addMedia(name, new Uint8Array(buf));
                    try {
                        getEditorWindow().AscCommon.g_oDocumentUrls.addImageUrl(name, url);
                    } catch (e) {
                        /* ignore */
                    }
                    return url;
                });
            })
        ).then(
            function (urls) {
                cb(null, urls);
            },
            function (e) {
                console.error(e);
                cb(null, []);
            }
        );
    };
    window.APP.AddImage = function (onSuccess, onError) {
        var input = document.createElement('input');
        input.type = 'file';
        input.accept = 'image/png,image/jpeg,image/gif';
        input.onchange = function () {
            var file = input.files && input.files[0];
            if (!file) {
                return onError && onError();
            }
            file.arrayBuffer().then(function (buf) {
                var name = uniqueName(file.name);
                var url = addMedia(name, new Uint8Array(buf));
                getEditorWindow().AscCommon.g_oDocumentUrls.addImageUrl(name, url);
                onSuccess({ name: name, url: url });
            });
        };
        input.click();
    };
    window.APP.openURL = openLink;

    // Sessions ---------------------------------------------------------------------------------
    //
    // Everything the editor would send to its document server goes through a "transport", which
    // gives each message a place in one order that every editor of the file sees:
    //   - alone: a local loop that hands each message straight back;
    //   - together: the server's relay (docs/office-relay.md). Messages are encrypted here with
    //     AES-GCM under a key the Drive app derives from the file's content key, so the server
    //     only orders opaque blobs. Its frames: welcome, m (ordered, echoed to the sender too),
    //     p (passing, to the others), join, leave, cp (a saved revision), error.
    //
    // Every editor applies the ordered messages the same way, so they agree on who holds which
    // lock without asking the server. The messages (k):
    //   base {rev}                   the revision a new room starts from
    //   lock {uid, lock}             a lock request; granted unless another user holds that block
    //   unlock {uids}                locks given back
    //   changes {changes, excel, end} a batch of edits; gives back the sender's locks
    // and, passing, cursor {cursor}.

    var now = function () {
        return Date.now();
    };
    var HISTORY_INDEX = 1; // a member that is always there, so the editor stays in co-editing mode

    var session = {
        transport: null,
        me: 0, // this connection's id
        write: false,
        members: {}, // id -> {id, user, name, write}
        locks: {}, // uid -> {lock: {time, user, block}, owner: member id}
        lastSeq: 0, // the last message applied
        changeSeq: 0, // the last message with edits
        cpSeq: 0, // the last message the saved revision has
        pending: {}, // nonce -> true: our messages not yet back in the order
        ready: false, // the editor has the document
        queue: [], // messages that came before that
        initialChanges: [],
        nonce: 0,
    };

    var ooUser = function (id) {
        return String(1000 + Number(id));
    };
    var ooUnique = function (id) {
        return ooUser(id) + (Number(id) + 2);
    };
    var send = function (obj) {
        state.docEditor.sendMessageToOO(obj);
    };
    var isSheet = function () {
        return state.doc.type.kind === 'sheet';
    };

    var lockList = function () {
        var uids = Object.keys(session.locks);
        if (isSheet()) {
            return uids.map(function (u) {
                return session.locks[u].lock;
            });
        }
        var res = {};
        uids.forEach(function (u) {
            res[u] = session.locks[u].lock;
        });
        return res;
    };
    var locksOf = function (owner) {
        return Object.keys(session.locks).filter(function (u) {
            return session.locks[u].owner === owner;
        });
    };
    var releaseLocks = function (uids, tell) {
        var released = uids
            .filter(function (u) {
                return session.locks[u];
            })
            .map(function (u) {
                var l = session.locks[u].lock;
                delete session.locks[u];
                return l;
            });
        if (tell && released.length && session.ready) {
            send({ type: 'releaseLock', locks: released });
        }
        return released;
    };

    var participants = function () {
        var list = [
            {
                id: 'h0',
                idOriginal: 'h0',
                username: 'History',
                indexUser: HISTORY_INDEX,
                connectionId: 'h0',
                isCloseCoAuthoring: false,
                view: false,
            },
        ];
        Object.keys(session.members).forEach(function (k) {
            var m = session.members[k];
            list.push({
                id: ooUnique(m.id),
                idOriginal: ooUser(m.id),
                username: m.name || 'Guest',
                indexUser: Number(m.id) + 2,
                connectionId: 'c' + m.id,
                isCloseCoAuthoring: false,
                view: !m.write,
            });
        });
        return list;
    };
    var postMembers = function () {
        post({
            vdOffice: 'members',
            me: session.me,
            members: Object.keys(session.members).map(function (k) {
                var m = session.members[k];
                return { id: m.id, name: m.name, write: m.write, me: m.id === session.me };
            }),
        });
    };
    var membersChanged = function () {
        postMembers();
        if (session.ready) {
            send({ type: 'connectState', participantsTimestamp: now(), participants: participants(), waitAuth: false });
        }
        scheduleAutosave();
    };

    // The writer with the lowest id saves the file for everyone.
    var isSaver = function () {
        if (!session.write) {
            return false;
        }
        var ids = Object.keys(session.members)
            .map(function (k) {
                return session.members[k];
            })
            .filter(function (m) {
                return m.write;
            })
            .map(function (m) {
                return Number(m.id);
            });
        return ids.length > 0 && Math.min.apply(null, ids) === Number(session.me);
    };

    // Applies one message of the order. `from` is the member id that sent it.
    var apply = function (seq, from, msg) {
        session.lastSeq = Math.max(session.lastSeq, seq);
        var mine = from === session.me;
        if (mine && msg.n) {
            delete session.pending[msg.n];
        }
        switch (msg.k) {
            case 'base':
                break;
            case 'lock': {
                var key = JSON.stringify(msg.lock.block);
                var taken = Object.keys(session.locks).some(function (u) {
                    var l = session.locks[u];
                    return l.owner !== from && JSON.stringify(l.lock.block) === key;
                });
                if (!taken) {
                    session.locks[msg.uid] = { lock: msg.lock, owner: from };
                }
                // The asking editor learns whether it got the lock from whose name is on the block.
                if (session.ready && (mine || !taken)) {
                    send({ type: 'getLock', locks: lockList() });
                }
                break;
            }
            case 'unlock':
                releaseLocks(
                    (msg.uids || []).filter(function (u) {
                        return session.locks[u] && session.locks[u].owner === from;
                    }),
                    !mine
                );
                break;
            case 'changes': {
                session.changeSeq = Math.max(session.changeSeq, seq);
                var theirs = locksOf(from);
                if (mine) {
                    releaseLocks(theirs, false);
                    if (session.ready) {
                        if (msg.end === false) {
                            send({ type: 'savePartChanges', changesIndex: -1, time: now() });
                        } else {
                            send({ type: 'unSaveLock', index: seq, time: now() });
                        }
                    }
                } else if (session.ready) {
                    var released = theirs.map(function (u) {
                        return session.locks[u].lock;
                    });
                    send({
                        type: 'saveChanges',
                        changes: msg.changes,
                        changesIndex: seq,
                        locks: released,
                        excelAdditionalInfo: msg.excel,
                        // The editor buffers a message until one says it ends the set.
                        startSaveChanges: msg.start !== false,
                        endSaveChanges: msg.end !== false,
                    });
                    releaseLocks(theirs, true);
                } else {
                    Array.prototype.push.apply(session.initialChanges, msg.changes || []);
                    releaseLocks(theirs, false);
                }
                if (!mine) {
                    setDirty(true);
                }
                scheduleAutosave();
                break;
            }
        }
    };

    var publish = function (msg) {
        msg.n = String(++session.nonce);
        session.pending[msg.n] = true;
        session.transport.send(msg);
    };

    // A transport for one editor alone: every message comes straight back.
    var localTransport = function (handlers) {
        var seq = 0;
        var t = {
            send: function (msg) {
                var s = ++seq;
                Promise.resolve().then(function () {
                    handlers.message(s, 1, msg);
                });
            },
            passing: function () {},
            checkpoint: function () {},
            close: function () {},
        };
        setTimeout(function () {
            handlers.welcome({ you: 1, write: true, members: [{ id: 1, name: myName, write: true }], cp: { rev: '', seq: 0 }, log: [], seq: 0 });
        });
        return t;
    };

    // The relay: a websocket, with every message encrypted.
    var b64 = function (bytes) {
        var s = '';
        for (var i = 0; i < bytes.length; i += 0x8000) {
            s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
        }
        return btoa(s);
    };
    var unb64 = function (s) {
        var bin = atob(s);
        var out = new Uint8Array(bin.length);
        for (var i = 0; i < bin.length; i++) {
            out[i] = bin.charCodeAt(i);
        }
        return out;
    };
    var seal = function (key, obj) {
        var iv = crypto.getRandomValues(new Uint8Array(12));
        return crypto.subtle
            .encrypt({ name: 'AES-GCM', iv: iv }, key, new TextEncoder().encode(JSON.stringify(obj)))
            .then(function (ct) {
                var out = new Uint8Array(12 + ct.byteLength);
                out.set(iv, 0);
                out.set(new Uint8Array(ct), 12);
                return b64(out);
            });
    };
    var open_ = function (key, s) {
        var data = unb64(s);
        return crypto.subtle
            .decrypt({ name: 'AES-GCM', iv: data.subarray(0, 12) }, key, data.subarray(12))
            .then(function (pt) {
                return JSON.parse(new TextDecoder().decode(pt));
            });
    };

    var relayTransport = function (opts, handlers) {
        var key = opts.key;
        var ws = new WebSocket(opts.url);
        // Frames are handled one at a time, in order: decryption is asynchronous.
        var chain = Promise.resolve();
        var outChain = Promise.resolve();
        var t = {
            send: function (msg) {
                outChain = outChain.then(function () {
                    return seal(key, msg).then(function (d) {
                        ws.send(JSON.stringify({ t: 'm', d: d }));
                    });
                });
            },
            passing: function (msg) {
                seal(key, msg).then(function (d) {
                    if (ws.readyState === 1) {
                        ws.send(JSON.stringify({ t: 'p', d: d }));
                    }
                });
            },
            checkpoint: function (rev, seq) {
                ws.send(JSON.stringify({ t: 'cp', rev: rev, seq: seq }));
            },
            close: function () {
                ws.close();
            },
        };
        var decryptLog = function (log) {
            return Promise.all(
                (log || []).map(function (e) {
                    return open_(key, e.d).then(
                        function (msg) {
                            return { seq: e.seq, from: e.from, msg: msg };
                        },
                        function () {
                            return { seq: e.seq, from: e.from, msg: { k: 'unreadable' } };
                        }
                    );
                })
            );
        };
        ws.onmessage = function (ev) {
            var f;
            try {
                f = JSON.parse(ev.data);
            } catch (e) {
                return;
            }
            chain = chain.then(function () {
                switch (f.t) {
                    case 'welcome':
                        return decryptLog(f.log).then(function (log) {
                            f.log = log;
                            return handlers.welcome(f);
                        });
                    case 'm':
                        return open_(key, f.d).then(
                            function (msg) {
                                return handlers.message(f.seq, f.from, msg);
                            },
                            function () {
                                handlers.message(f.seq, f.from, { k: 'unreadable' });
                            }
                        );
                    case 'p':
                        return open_(key, f.d).then(
                            function (msg) {
                                handlers.passing(f.from, msg);
                            },
                            function () {}
                        );
                    case 'join':
                        return handlers.join(f.member);
                    case 'leave':
                        return handlers.leave(f.id);
                    case 'cp':
                        return handlers.checkpoint(f.rev, f.seq);
                    case 'error':
                        console.warn('relay:', f.code, f.message || '');
                        return handlers.error(f.code);
                }
            }).catch(function (e) {
                console.error(e);
            });
        };
        ws.onclose = function () {
            handlers.closed();
        };
        return t;
    };

    // The editor's messages to its server.
    var fromOO = function (obj) {
        switch (obj.type) {
            case 'auth':
                break; // answered by the build's connectMockServer
            case 'isSaveLock':
                send({ type: 'saveLock', saveLock: false });
                break;
            case 'getLock': {
                var b = obj.block && obj.block[0];
                var uid = session.me + '-' + now() + '-' + Math.random().toString(36).slice(2);
                publish({ k: 'lock', uid: uid, lock: { time: now(), user: ooUnique(session.me), block: b } });
                break;
            }
            case 'getMessages':
                send({ type: 'message' });
                break;
            case 'saveChanges': {
                var list = [];
                try {
                    list = JSON.parse(obj.changes);
                } catch (e) {
                    /* none */
                }
                var changes = list.map(function (c) {
                    return {
                        docid: 'fresh',
                        change: '"' + c + '"',
                        time: now(),
                        user: ooUnique(session.me),
                        useridoriginal: ooUser(session.me),
                    };
                });
                publish({ k: 'changes', changes: changes, excel: obj.excelAdditionalInfo, start: obj.startSaveChanges, end: obj.endSaveChanges });
                setDirty(true);
                break;
            }
            case 'unLockDocument':
                if (obj.releaseLocks) {
                    var mine = locksOf(session.me);
                    if (mine.length) {
                        publish({ k: 'unlock', uids: mine });
                    }
                }
                if (obj.isSave) {
                    send({ type: 'unSaveLock', time: -1, index: -1 });
                }
                break;
            case 'cursor':
                session.transport.passing({ k: 'cursor', cursor: obj.cursor });
                break;
            case 'forceSaveStart':
                save().catch(function () {});
                break;
            case 'openDocument': {
                // Asked for image URLs, e.g. when a slide is duplicated.
                var m = obj.message;
                if (m && m.c === 'imgurls') {
                    var names = Array.isArray(m.data) ? m.data : [];
                    Promise.all(
                        names.map(function (n) {
                            return getImageURL(n).then(function (url) {
                                return { path: n, url: url };
                            });
                        })
                    ).then(function (urls) {
                        send({
                            type: 'documentOpen',
                            data: { type: 'imgurls', status: 'ok', data: { urls: urls, error: 0 } },
                        });
                    });
                }
                break;
            }
        }
    };

    // Saving -----------------------------------------------------------------------------------

    var setDirty = function (dirty) {
        if (state.dirty !== dirty) {
            state.dirty = dirty;
            post({ vdOffice: 'dirty', dirty: dirty });
        }
    };

    // Only the saver writes revisions, and only when the order has moved on since the last one.
    var scheduleAutosave = function () {
        clearTimeout(state.autosaveTimer);
        if (!session.ready || !isSaver() || session.changeSeq <= session.cpSeq) {
            if (session.ready && !isSaver() && Object.keys(session.pending).length === 0) {
                // Someone else saves; our edits are in the relay's order already.
                setDirty(false);
            }
            return;
        }
        state.autosaveTimer = setTimeout(function () {
            save().catch(function () {});
        }, AUTOSAVE_MS);
    };

    // Collects the images the document refers to, by name, for the export.
    var collectMedia = function () {
        var out = {};
        var urls = {};
        try {
            urls = getEditorWindow().AscCommon.g_oDocumentUrls.getUrls() || {};
        } catch (e) {
            /* none */
        }
        var jobs = [];
        Object.keys(state.media).forEach(function (name) {
            out[name] = state.media[name].bytes;
        });
        Object.keys(urls).forEach(function (key) {
            var name = key.replace(/^media\//, '');
            if (out[name] || /\.bin$/.test(name) || /^(https?:|data:)/.test(name)) {
                return;
            }
            var url = urls[key];
            if (typeof url !== 'string' || !/^(blob:|data:)/.test(url)) {
                return;
            }
            jobs.push(
                fetch(url)
                    .then(function (r) {
                        return r.arrayBuffer();
                    })
                    .then(function (buf) {
                        out[name] = new Uint8Array(buf);
                    })
                    .catch(function () {})
            );
        });
        return Promise.all(jobs).then(function () {
            return out;
        });
    };

    var exportFile = function () {
        var editor = getEditor();
        if (!editor) {
            return Promise.reject(new Error('the editor is not ready'));
        }
        var bin = editor.asc_nativeGetFile();
        var target = state.doc.type.saveAs || state.doc.ext;
        return collectMedia().then(function (media) {
            var data = typeof bin === 'string' ? new TextEncoder().encode(bin) : bin;
            return convert(data, 'bin', target, media).then(function (r) {
                return r.bytes;
            });
        });
    };


    var waitIdle = function () {
        return new Promise(function (resolve) {
            var tries = 0;
            (function check() {
                var ed = getEditor();
                var busy =
                    Object.keys(session.pending).length > 0 ||
                    !!(ed && typeof ed.isDocumentModified === 'function' && ed.isDocumentModified());
                if (!busy || tries++ > 150) {
                    resolve();
                } else {
                    setTimeout(check, 100);
                }
            })();
        });
    };

    // Hands the file back to the Drive app to store as a new revision, if this editor is the one
    // that saves. Resolves once it is stored, or at once when there is nothing to store here.
    var save = function () {
        if (!state.doc || state.doc.readOnly || !session.ready) {
            return Promise.resolve();
        }
        clearTimeout(state.autosaveTimer);
        if (!isSaver() || session.changeSeq <= session.cpSeq) {
            return waitIdle().then(function () {
                if (Object.keys(session.pending).length === 0 && (!isSaver() || session.changeSeq <= session.cpSeq)) {
                    setDirty(false);
                    post({ vdOffice: 'idle' });
                }
            });
        }
        if (state.saving) {
            state.saveAgain = true;
            return state.saving.promise;
        }
        var id = String(++state.saveSeq);
        var entry = {};
        entry.promise = new Promise(function (resolve, reject) {
            entry.resolve = resolve;
            entry.reject = reject;
        });
        state.saving = entry;
        state.pendingSaves[id] = entry;
        var seq = 0;
        waitIdle()
            .then(function () {
                // Everything up to here is in the file: nothing of ours is in flight and the
                // editor has applied what it received.
                seq = session.lastSeq;
                return exportFile();
            })
            .then(function (bytes) {
                var buf = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
                post({ vdOffice: 'save', id: id, bytes: buf, name: state.doc.name }, [buf]);
            })
            .catch(function (e) {
                delete state.pendingSaves[id];
                fail('Could not save: ' + e.message, e);
                entry.reject(e);
            });
        return entry.promise.then(
            function (rev) {
                state.saving = null;
                session.cpSeq = Math.max(session.cpSeq, seq);
                if (rev) {
                    session.transport.checkpoint(rev, seq);
                }
                if (session.changeSeq <= session.cpSeq && Object.keys(session.pending).length === 0) {
                    setDirty(false);
                }
                if (state.saveAgain || session.changeSeq > session.cpSeq) {
                    state.saveAgain = false;
                    scheduleAutosave();
                }
            },
            function (e) {
                state.saving = null;
                setDirty(true);
                throw e;
            }
        );
    };

    // Opening ----------------------------------------------------------------------------------

    var revisionWaiters = {};
    var requestRevision = function (rev) {
        return new Promise(function (resolve, reject) {
            revisionWaiters[rev] = { resolve: resolve, reject: reject };
            post({ vdOffice: 'needRevision', rev: rev });
        });
    };

    var myName = 'Me';

    var startEditor = function (msg, bytes) {
        var ext = state.doc.ext;
        var type = state.doc.type;
        return (/^(docx|xlsx|xlsm|pptx)$/.test(ext) ? dropExternalLinks(bytes) : Promise.resolve(bytes))
            .then(function (b) {
                return ext === 'xlsx' || ext === 'xlsm' ? fixInlineStrings(b) : b;
            })
            .then(function (b) {
                return convert(b, ext, 'bin');
            })
            .then(function (r) {
                Object.keys(r.images).forEach(function (n) {
                    addMedia(n, r.images[n]);
                });
                var url = URL.createObjectURL(new Blob([r.bytes], { type: 'application/octet-stream' }));
                var lang = (msg.lang || 'en').replace('_', '-');
                var readOnly = state.doc.readOnly;
                var config = {
                    document: {
                        fileType: ext,
                        key: 'vd' + now(),
                        title: state.doc.name,
                        url: url,
                        permissions: {
                            download: false,
                            // No printing when prints must carry a watermark (docs/watermark.md).
                            print: !state.doc.noPrint,
                            edit: !readOnly,
                            comment: !readOnly,
                        },
                    },
                    documentType: type.documentType,
                    width: '100%',
                    height: '100%',
                    editorConfig: {
                        mode: readOnly ? 'view' : 'edit',
                        lang: lang,
                        user: { id: ooUser(session.me), name: myName, firstname: myName },
                        plugins: { autostart: [], pluginsData: [] },
                        coEditing: { mode: 'fast', change: false },
                        customization: {
                            compactHeader: true,
                            chat: false,
                            comments: !readOnly,
                            hideRightMenu: true,
                            forcesave: true,
                            // Nothing that loads code or content from elsewhere, or sends any.
                            plugins: false,
                            macros: false,
                            macrosMode: 'disable',
                            help: false,
                            feedback: false,
                            goback: false,
                            about: false,
                            mentionShare: false,
                            uiTheme: msg.dark ? 'theme-dark' : 'theme-classic-light',
                        },
                    },
                    events: {
                        onAppReady: function () {
                            guardWindow(getEditorWindow());
                            try {
                                state.docEditor.injectCSS(
                                    '#title-user-name, #fm-btn-info, #panel-info, #left-btn-about, ' +
                                        '#image-button-from-url, #textart-button-from-url, .cp-from-url, ' +
                                        'div.btn-users.dropdown-toggle { display: none !important; }'
                                );
                            } catch (e) {
                                /* ignore */
                            }
                        },
                        onDocumentReady: function () {
                            session.ready = true;
                            var queued = session.queue;
                            session.queue = [];
                            queued.forEach(function (q) {
                                apply(q.seq, q.from, q.msg);
                            });
                            if (Object.keys(session.locks).length) {
                                send({ type: 'getLock', locks: lockList() });
                            }
                            status('');
                            post({ vdOffice: 'ready' });
                            membersChanged();
                        },
                        onError: function (e) {
                            fail('The editor reported an error.', e);
                        },
                    },
                };
                session.started = true;
                state.docEditor = new window.DocsAPI.DocEditor('placeholder', config);
                state.docEditor.connectMockServer({
                    onMessage: fromOO,
                    getParticipants: function () {
                        return { index: Number(session.me) + 2, list: participants() };
                    },
                    getImageURL: getImageURL,
                    getInitialChanges: function () {
                        var c = session.initialChanges;
                        session.initialChanges = [];
                        return c;
                    },
                    onAuth: function () {},
                });
            });
    };

    var open = function (msg) {
        if (state.doc) {
            return;
        }
        var name = msg.name || 'document.docx';
        var ext = name.split('.').pop().toLowerCase();
        var type = TYPES[ext];
        if (!type) {
            return fail('This kind of file cannot be edited here.');
        }
        myName = (msg.user && msg.user.name) || 'Me';
        state.doc = { name: name, ext: ext, type: type, readOnly: !!msg.readOnly, noPrint: !!msg.noPrint };
        status('Opening…');
        var given = new Uint8Array(msg.bytes);
        var handlers = {
            welcome: function (f) {
                session.me = f.you;
                session.write = !!f.write && !state.doc.readOnly;
                (f.members || []).forEach(function (m) {
                    session.members[m.id] = m;
                });
                if (!session.members[f.you]) {
                    session.members[f.you] = { id: f.you, name: myName, write: session.write };
                }
                session.cpSeq = (f.cp && f.cp.seq) || 0;
                session.lastSeq = session.cpSeq;
                var log = f.log || [];
                var baseRev = f.cp && f.cp.rev;
                if (!baseRev && log.length && log[0].msg.k === 'base') {
                    baseRev = log[0].msg.rev;
                }
                if (!baseRev && f.seq === 0 && session.write && msg.rev && msg.collab) {
                    // A new room: it starts from the revision we have.
                    publish({ k: 'base', rev: msg.rev });
                }
                var bytes =
                    !baseRev || baseRev === msg.rev
                        ? Promise.resolve(given)
                        : requestRevision(baseRev).then(function (b) {
                              return new Uint8Array(b);
                          });
                return bytes
                    .then(function (b) {
                        if (!b.byteLength) {
                            throw new Error('the file is empty');
                        }
                        log.forEach(function (e) {
                            apply(e.seq, e.from, e.msg);
                        });
                        session.lastSeq = Math.max(session.lastSeq, f.seq || 0);
                        return startEditor(msg, b);
                    })
                    .catch(function (e) {
                        fail('Could not open this file: ' + e.message, e);
                    });
            },
            message: function (seq, from, m) {
                if (m.k === 'base' && from === session.me && session.cpSeq === 0 && session.transport) {
                    // Our base is in the order: the room's first checkpoint is the revision we have.
                    session.transport.checkpoint(m.rev, seq);
                }
                if (session.started && !session.ready) {
                    session.queue.push({ seq: seq, from: from, msg: m });
                    return;
                }
                apply(seq, from, m);
            },
            passing: function (from, m) {
                if (session.ready && m.k === 'cursor') {
                    send({
                        type: 'cursor',
                        messages: [{ cursor: m.cursor, time: now(), user: ooUnique(from), useridoriginal: ooUser(from) }],
                    });
                }
            },
            join: function (m) {
                session.members[m.id] = m;
                membersChanged();
            },
            leave: function (id) {
                delete session.members[id];
                releaseLocks(locksOf(id), true);
                membersChanged();
            },
            checkpoint: function (rev, seq) {
                session.cpSeq = Math.max(session.cpSeq, seq);
                if (!isSaver() && Object.keys(session.pending).length === 0) {
                    setDirty(false);
                }
            },
            error: function (code) {
                if (code === 'log-full' || code === 'too-large') {
                    fail('This change is too large to share with the other editors.');
                }
            },
            closed: function () {
                if (!state.closing) {
                    try {
                        var ed = getEditor();
                        if (ed && ed.asc_setViewMode) {
                            ed.asc_setViewMode(true);
                        }
                    } catch (e) {
                        /* ignore */
                    }
                    post({ vdOffice: 'offline' });
                }
            },
        };
        session.transport = msg.collab ? relayTransport(msg.collab, handlers) : localTransport(handlers);
    };

    window.addEventListener('message', function (ev) {
        if (ev.source !== window.parent || ev.origin !== parentOrigin) {
            return;
        }
        var msg = ev.data || {};
        switch (msg.vdOffice) {
            case 'open':
                open(msg);
                break;
            case 'save':
                save().catch(function () {});
                break;
            case 'close':
                state.closing = true;
                if (session.transport) {
                    session.transport.close();
                }
                wipeStorage();
                break;
            case 'revision':
            case 'revisionFailed': {
                var w = revisionWaiters[msg.rev];
                if (w) {
                    delete revisionWaiters[msg.rev];
                    if (msg.vdOffice === 'revision') {
                        w.resolve(msg.bytes);
                    } else {
                        w.reject(new Error(msg.message || 'could not load the saved version'));
                    }
                }
                break;
            }
            case 'saved':
            case 'saveFailed': {
                var entry = state.pendingSaves[msg.id];
                if (!entry) {
                    return;
                }
                delete state.pendingSaves[msg.id];
                if (msg.vdOffice === 'saved') {
                    entry.resolve(msg.rev);
                } else {
                    entry.reject(new Error(msg.message || 'save failed'));
                }
                break;
            }
        }
    });

    // Exposed for the end-to-end tests and for debugging.
    window.vdOffice = {
        save: save,
        exportFile: exportFile,
        convert: convert,
        fixInlineStrings: fixInlineStrings,
        dropExternalLinks: dropExternalLinks,
        getEditor: getEditor,
        state: state,
        session: session,
    };

    // Warm up the converter while the parent fetches the file.
    getX2T().catch(function (e) {
        fail('Could not load the converter.', e);
    });
    if (window.parent !== window) {
        post({ vdOffice: 'loaded' });
    }
})();
