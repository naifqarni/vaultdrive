// vaultdrive office editor. SPDX-License-Identifier: AGPL-3.0-or-later
//
// Runs ONLYOFFICE's editors with no document server, the way CryptPad does
// (https://github.com/cryptpad/cryptpad, www/common/onlyoffice/inner.js, AGPL-3.0, whose
// approach and message formats this follows):
//
//   - x2t, ONLYOFFICE's converter compiled to WebAssembly, turns the .xlsx/.docx/.pptx into the
//     editor's internal "Editor.bin" format, and back again when saving;
//   - the editor's server connection is replaced by a mock (connectMockServer in CryptPad's
//     build of api.js) that answers for a single user: locks are granted at once and changes
//     are kept locally;
//   - the file comes from, and goes back to, the parent page (the Drive app) over postMessage.
//     The Drive app decrypts it before and encrypts it after; this page never talks to the
//     server and never sees a key.
//
// Messages, all {vdOffice: <type>, ...}, only from and to the same-origin parent:
//   parent -> editor  open {name, bytes, readOnly, user: {id, name}, lang, dark}
//                     save                      save now (a Save button, or before leaving)
//                     saved {id} / saveFailed {id, message}
//   editor -> parent  loaded                    this page is ready for "open"
//                     ready                     the document is open
//                     dirty {dirty}             there are changes not yet handed back
//                     save {id, bytes, name}    the edited file; answer with saved/saveFailed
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
        locks: {}, // single user: every lock is ours
        dirty: false,
        saving: null, // id of the save in flight
        saveAgain: false,
        autosaveTimer: null,
        pendingSaves: {},
        saveSeq: 0,
    };

    var post = function (msg, transfer) {
        msg.vdOffice = msg.vdOffice || msg.type;
        delete msg.type;
        window.parent.postMessage(msg, location.origin, transfer || []);
    };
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
            return { bytes: result, images: images };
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
    window.APP.openURL = function (url) {
        try {
            var u = new URL(url, location.href);
            if (u.protocol === 'http:' || u.protocol === 'https:' || u.protocol === 'mailto:') {
                window.open(u.href, '_blank', 'noopener,noreferrer');
            }
        } catch (e) {
            /* ignore */
        }
    };

    // The mock server, for one user.
    var send = function (obj) {
        state.docEditor.sendMessageToOO(obj);
    };
    var now = function () {
        return Date.now();
    };
    var myId = '1';
    var myName = 'Me';

    var lockList = function () {
        var all = Object.keys(state.locks).map(function (k) {
            return state.locks[k];
        });
        if (state.doc.type.kind === 'sheet') {
            return all;
        }
        var res = {};
        Object.keys(state.locks).forEach(function (k) {
            res[k] = state.locks[k];
        });
        return res;
    };

    var setDirty = function (dirty) {
        if (state.dirty !== dirty) {
            state.dirty = dirty;
            post({ vdOffice: 'dirty', dirty: dirty });
        }
    };

    var scheduleAutosave = function () {
        clearTimeout(state.autosaveTimer);
        state.autosaveTimer = setTimeout(function () {
            save().catch(function () {});
        }, AUTOSAVE_MS);
    };

    var fromOO = function (obj) {
        switch (obj.type) {
            case 'auth':
                break; // answered by the build's connectMockServer
            case 'isSaveLock':
                send({ type: 'saveLock', saveLock: false });
                break;
            case 'getLock': {
                var b = obj.block && obj.block[0];
                var msg = { time: now(), user: myId, block: b };
                var key = state.doc.type.kind === 'sheet' || typeof b !== 'string' ? 'l' + now() + Math.random() : b;
                state.locks[key] = msg;
                send({ type: 'getLock', locks: lockList() });
                break;
            }
            case 'getMessages':
                send({ type: 'message' });
                break;
            case 'saveChanges':
                state.locks = {};
                if (obj.endSaveChanges === false) {
                    send({ type: 'savePartChanges', changesIndex: -1, time: now() });
                } else {
                    send({ type: 'unSaveLock', index: -1, time: now() });
                }
                setDirty(true);
                scheduleAutosave();
                break;
            case 'unLockDocument':
                if (obj.releaseLocks && Object.keys(state.locks).length) {
                    var mine = Object.keys(state.locks).map(function (k) {
                        return state.locks[k];
                    });
                    state.locks = {};
                    send({ type: 'releaseLock', locks: mine });
                }
                if (obj.isSave) {
                    send({ type: 'unSaveLock', time: -1, index: -1 });
                }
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

    var getParticipants = function () {
        return {
            index: 1,
            list: [
                {
                    id: myId + '1',
                    idOriginal: myId,
                    username: myName,
                    indexUser: 1,
                    connectionId: 'c' + myId,
                    isCloseCoAuthoring: false,
                    view: false,
                },
            ],
        };
    };

    // Saving -----------------------------------------------------------------------------------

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

    // Hands the file back to the Drive app. Resolves once the Drive app says it is stored.
    var save = function () {
        if (!state.doc || state.doc.readOnly) {
            return Promise.resolve();
        }
        clearTimeout(state.autosaveTimer);
        if (state.saving) {
            state.saveAgain = true;
            return state.saving.promise;
        }
        var id = String(++state.saveSeq);
        var hadChanges = state.dirty;
        var entry = {};
        entry.promise = new Promise(function (resolve, reject) {
            entry.resolve = resolve;
            entry.reject = reject;
        });
        state.saving = entry;
        state.pendingSaves[id] = entry;
        setDirty(false);
        exportFile()
            .then(function (bytes) {
                var buf = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
                var name = state.doc.name;
                if (state.doc.type.saveAs) {
                    name = name.replace(/\.[^.]*$/, '') + '.' + state.doc.type.saveAs;
                }
                post({ vdOffice: 'save', id: id, bytes: buf, name: name }, [buf]);
            })
            .catch(function (e) {
                delete state.pendingSaves[id];
                state.saving = null;
                if (hadChanges) {
                    setDirty(true);
                }
                fail('Could not save: ' + e.message, e);
                entry.reject(e);
            });
        return entry.promise.then(
            function () {
                state.saving = null;
                if (state.saveAgain) {
                    state.saveAgain = false;
                    return save();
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
        myId = String((msg.user && msg.user.id) || '1').replace(/[^A-Za-z0-9]/g, '').slice(0, 16) || '1';
        myName = (msg.user && msg.user.name) || 'Me';
        state.doc = { name: name, ext: ext, type: type, readOnly: !!msg.readOnly };
        status('Opening…');
        var bytes = new Uint8Array(msg.bytes);
        var load = bytes.byteLength
            ? convert(bytes, ext, 'bin')
            : Promise.reject(new Error('the file is empty'));
        load.then(function (r) {
            Object.keys(r.images).forEach(function (n) {
                addMedia(n, r.images[n]);
            });
            var url = URL.createObjectURL(new Blob([r.bytes], { type: 'application/octet-stream' }));
            var lang = (msg.lang || 'en').replace('_', '-');
            var config = {
                document: {
                    fileType: ext,
                    key: 'vd' + now(),
                    title: name,
                    url: url,
                    permissions: {
                        download: false,
                        print: true,
                        edit: !msg.readOnly,
                        comment: !msg.readOnly,
                    },
                },
                documentType: type.documentType,
                width: '100%',
                height: '100%',
                editorConfig: {
                    mode: msg.readOnly ? 'view' : 'edit',
                    lang: lang,
                    user: { id: myId, name: myName, firstname: myName },
                    customization: {
                        compactHeader: true,
                        chat: false,
                        comments: !msg.readOnly,
                        hideRightMenu: true,
                        forcesave: true,
                        uiTheme: msg.dark ? 'theme-dark' : 'theme-classic-light',
                    },
                },
                events: {
                    onAppReady: function () {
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
                        status('');
                        post({ vdOffice: 'ready' });
                    },
                    onError: function (e) {
                        fail('The editor reported an error.', e);
                    },
                },
            };
            state.docEditor = new window.DocsAPI.DocEditor('placeholder', config);
            state.docEditor.connectMockServer({
                onMessage: fromOO,
                getParticipants: getParticipants,
                getImageURL: getImageURL,
                getInitialChanges: function () {
                    return [];
                },
                onAuth: function () {},
            });
        }).catch(function (e) {
            fail('Could not open this file: ' + e.message, e);
        });
    };

    window.addEventListener('message', function (ev) {
        if (ev.source !== window.parent || ev.origin !== location.origin) {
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
            case 'saved':
            case 'saveFailed': {
                var entry = state.pendingSaves[msg.id];
                if (!entry) {
                    return;
                }
                delete state.pendingSaves[msg.id];
                if (msg.vdOffice === 'saved') {
                    entry.resolve();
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
        getEditor: getEditor,
        state: state,
    };

    // Warm up the converter while the parent fetches the file.
    getX2T().catch(function (e) {
        fail('Could not load the converter.', e);
    });
    if (window.parent !== window) {
        post({ vdOffice: 'loaded' });
    }
})();
