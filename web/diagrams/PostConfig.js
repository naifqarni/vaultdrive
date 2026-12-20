// vaultdrive: replaces draw.io's js/PostConfig.js (web/diagrams/install.sh). Loaded by draw.io's
// bootstrap.js after app.min.js, before the editor starts. SPDX-License-Identifier: Apache-2.0
window.ICONSEARCH_PATH = null;
window.ICON_SERVICE_PATH = null;

// Never a service worker (the file is not installed either).
Editor.enableServiceWorker = false;

// Links in a diagram open through the Drive page, which shows the address and asks first (this
// frame may not open windows). Links to another page of the diagram stay here.
(function () {
    var openLink = Graph.prototype.openLink;
    Graph.prototype.openLink = function (href, target, allowOpener) {
        if (typeof href === 'string' && href.substring(0, 5) === 'data:') {
            return openLink.apply(this, arguments);
        }
        if (window.vdPost) {
            window.vdPost({ event: 'vdOpenLink', url: String(href) });
        }
        return null;
    };
})();

// No printing when the file's watermark policy covers prints: the editor's print output cannot
// be stamped (docs/watermark.md).
if (urlParams['vdnoprint'] == '1') {
    (function () {
        var init = EditorUi.prototype.init;
        EditorUi.prototype.init = function () {
            init.apply(this, arguments);
            var print = this.actions.get('print');
            if (print != null) {
                print.setEnabled(false);
                print.isEnabled = function () {
                    return false;
                };
            }
            window.addEventListener('beforeprint', function () {
                document.body.style.visibility = 'hidden';
            });
            window.addEventListener('afterprint', function () {
                document.body.style.visibility = '';
            });
        };
    })();
}

// No way to take the diagram out of the editor when the file's watermark policy covers downloads:
// exports (Drive refuses them anyway), copying as an image or SVG, the diagram's source and the
// embed and publish dialogs (docs/watermark.md). The frame gets no clipboard access then either.
if (urlParams['vdnodownload'] == '1') {
    (function () {
        var names = ['exportAs', 'exportPng', 'exportJpg', 'exportWebp', 'exportSvg', 'exportPdf', 'exportXml',
            'exportHtml', 'exportJson', 'exportVsdx', 'exportUrl', 'exportAnimatedGif', 'simpleExport', 'lastExport',
            'copyAsImage', 'copyAsSvg', 'copyAsText', 'editDiagram', 'embed', 'embedHtml', 'embedIframe', 'embedImage',
            'embedNotion', 'embedSvg', 'publish', 'publishLink', 'liveImage', 'print'];
        var init = EditorUi.prototype.init;
        EditorUi.prototype.init = function () {
            init.apply(this, arguments);
            for (var i = 0; i < names.length; i++) {
                var action = this.actions.get(names[i]);
                if (action != null) {
                    action.setEnabled(false);
                    action.isEnabled = function () {
                        return false;
                    };
                }
            }
        };
    })();
}
