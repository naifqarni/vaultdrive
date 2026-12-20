// vaultdrive: replaces draw.io's js/PreConfig.js (web/diagrams/install.sh). Loaded by draw.io's
// bootstrap.js before app.min.js. SPDX-License-Identifier: Apache-2.0
//
// Everything draw.io could reach outside this host is switched off: no export server, no viewer,
// lightbox or icon services, no logging. The Content-Security-Policy blocks them anyway.
window.DRAWIO_PUBLIC_BUILD = true;
window.EXPORT_URL = null; // PDF export goes through the browser's print dialog
window.PLANTUML_URL = null;
window.DRAWIO_BASE_URL = window.location.origin + window.location.pathname.replace(/\/[^/]*$/, '');
window.DRAWIO_VIEWER_URL = null;
window.DRAWIO_LIGHTBOX_URL = window.DRAWIO_BASE_URL;
window.DRAW_MATH_URL = 'math4/es5';
window.DRAWIO_LOG_URL = null;
window.DRAWIO_CONFIG = {
    // No custom libraries, templates or fonts from addresses.
    enableCustomLibraries: false,
    customFonts: [],
};
// No local storage for settings, drafts or recent files (guard.js passes local=1 as well).
window.isLocalStorage = false;
urlParams['sync'] = 'manual';
