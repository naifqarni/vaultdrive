// Which files the office editor opens, and new empty ones. A vaultdrive addition, copied into the
// Drive app by web/scripts/office.mjs. See OfficeContainer.tsx.
import { c } from 'ttag';

import { NodeType, getDrive, splitNodeUid } from '@proton/drive/sdk';

import { bufferToStream } from './stream';

// The editor runs on a host of its own, office.<domain> next to drive.<domain>, so that the page
// holding decrypted files shares no storage, cookies or keys with Drive (web/office/README.md,
// "Security"). Drive on localhost uses office.localhost. Any other host has no office host and
// frames the editor from its own origin.
export const officeEditorOrigin = () => {
    const { protocol, hostname, port, origin } = window.location;
    const p = port ? `:${port}` : '';
    if (hostname.startsWith('drive.')) {
        return `${protocol}//office.${hostname.slice('drive.'.length)}${p}`;
    }
    if (hostname === 'localhost') {
        return `${protocol}//office.localhost${p}`;
    }
    return origin;
};

// A hash of the editor's own files, filled in by web/scripts/office.mjs. Browsers that kept an
// older editor.html (builds before it was served no-cache kept it for a year) fetch it anew
// when the address changes.
const editorVersion = '@OFFICE_EDITOR_VERSION@';

// The editor page; it answers only the Drive origin named here (editor.js checks it is ours).
export const officeEditorURL = () =>
    `${officeEditorOrigin()}/assets/office/editor.html?v=${editorVersion}#parent=${encodeURIComponent(window.location.origin)}`;

// What the editor may ask Drive to open in a new tab: web and mail links, after the person agrees.
export const openOfficeLink = (url: unknown) => {
    let u: URL;
    try {
        u = new URL(String(url));
    } catch {
        return;
    }
    if (!['http:', 'https:', 'mailto:'].includes(u.protocol)) {
        return;
    }
    // eslint-disable-next-line no-alert
    if (window.confirm(c('vd:Office').t`Open this link from the document?` + `\n\n${u.href}`)) {
        window.open(u.href, '_blank', 'noopener,noreferrer');
    }
};

export type OfficeKind = 'spreadsheet' | 'document' | 'presentation';

const TEMPLATES: Record<OfficeKind, { ext: string; mimeType: string }> = {
    spreadsheet: { ext: 'xlsx', mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' },
    document: { ext: 'docx', mimeType: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' },
    presentation: { ext: 'pptx', mimeType: 'application/vnd.openxmlformats-officedocument.presentationml.presentation' },
};

// Files the editor saves back in place.
const EDITABLE = ['xlsx', 'docx', 'pptx'];
// Files it can show (read only: saving them would change their format).
const VIEWABLE = [...EDITABLE, 'xls', 'ods', 'doc', 'odt', 'rtf', 'ppt', 'odp'];
const MIME_TYPES = new Set([
    ...Object.values(TEMPLATES).map((t) => t.mimeType),
    'application/vnd.ms-excel',
    'application/msword',
    'application/vnd.ms-powerpoint',
    'application/vnd.oasis.opendocument.spreadsheet',
    'application/vnd.oasis.opendocument.text',
    'application/vnd.oasis.opendocument.presentation',
]);

const extOf = (name?: string) => (name || '').split('.').pop()?.toLowerCase() || '';

export const isOfficeEditable = (name?: string) => EDITABLE.includes(extOf(name));

// Whether a file opens in the office editor instead of the previewer.
export const isOfficeFile = (mimeType?: string, name?: string) =>
    (!!mimeType && MIME_TYPES.has(mimeType)) || (!!name && VIEWABLE.includes(extOf(name)));

// The editor page's path for a file, coming back to the current page when closed.
export const officePath = (nodeUid: string) => {
    const { volumeId, nodeId } = splitNodeUid(nodeUid);
    const back = window.location.pathname.replace(/^\/u\/\d+/, '') + window.location.search;
    return `/office/${volumeId}/${nodeId}?r=${encodeURIComponent(back)}`;
};

export const openInOffice = (nodeUid: string) => {
    window.history.pushState({}, '', officePath(nodeUid));
    window.dispatchEvent(new PopStateEvent('popstate'));
};

export const officeKindName = (kind: OfficeKind) =>
    ({
        spreadsheet: c('vd:Office').t`New spreadsheet`,
        document: c('vd:Office').t`New document`,
        presentation: c('vd:Office').t`New presentation`,
    })[kind];

// Creates an empty .xlsx, .docx or .pptx in a folder, encrypted like any upload, and opens it.
export async function createOfficeFile(parentUid: string, kind: OfficeKind) {
    const { ext, mimeType } = TEMPLATES[kind];
    const response = await fetch(`/assets/office/templates/blank.${ext}`);
    if (!response.ok) {
        throw new Error(`template blank.${ext}: ${response.status}`);
    }
    const bytes = new Uint8Array(await response.arrayBuffer());
    const drive = getDrive();
    const name = await drive.getAvailableName(parentUid, `${officeKindName(kind)}.${ext}`, NodeType.File);
    const uploader = await drive.getFileUploader(parentUid, name, {
        mediaType: mimeType,
        expectedSize: bytes.byteLength,
        modificationTime: new Date(),
    });
    const controller = await uploader.uploadFromStream(bufferToStream([bytes]), []);
    const { nodeUid } = await controller.completion();
    openInOffice(nodeUid);
    return nodeUid;
}
