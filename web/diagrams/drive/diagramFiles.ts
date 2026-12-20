// Which files the diagram editor opens, and new empty ones. A vaultdrive addition, copied into the
// Drive app by web/scripts/diagrams.mjs. See DiagramContainer.tsx and web/diagrams/README.md.
import { c } from 'ttag';

import { NodeType, getDrive, splitNodeUid } from '@proton/drive/sdk';

import { officeEditorOrigin } from './officeFiles';
import { bufferToStream } from './stream';

// draw.io runs on the office editor's host (office.<domain>, or Drive's own origin where there is
// none), under /assets/office/drawio: the same sandbox origin and policy as the office editor.
export const diagramEditorOrigin = officeEditorOrigin;

// Only where the editor gets an origin of its own: framed from Drive's own origin (a single-host
// setup), a bug in draw.io would run with Drive's session and keys, so diagrams open as plain
// files there (web/diagrams/README.md, "Security").
export const diagramsAvailable = () => diagramEditorOrigin() !== window.location.origin;

// A hash of our files around draw.io, filled in by web/scripts/diagrams.mjs, so that a new build
// is a new address.
const editorVersion = '@DIAGRAM_EDITOR_VERSION@';

// The editor page. It answers only the Drive origin named here (guard.js checks it is ours).
export const diagramEditorURL = (opts: { lang?: string; dark?: boolean; noPrint?: boolean; noDownload?: boolean }) => {
    const q = new URLSearchParams({ v: editorVersion, vdparent: window.location.origin });
    if (opts.lang) {
        q.set('lang', opts.lang.split(/[-_]/)[0]);
    }
    if (opts.dark) {
        q.set('dark', '1');
    }
    if (opts.noPrint) {
        q.set('vdnoprint', '1');
    }
    if (opts.noDownload) {
        q.set('vdnodownload', '1');
    }
    return `${diagramEditorOrigin()}/assets/office/drawio/editor.html?${q.toString()}`;
};

export const DIAGRAM_MIME_TYPE = 'application/vnd.jgraph.mxfile';

// .drawio is draw.io's own format (uncompressed XML, as draw.io writes it); .dio is its older name.
const EXTENSIONS = ['drawio', 'dio'];

const extOf = (name?: string) => (name || '').split('.').pop()?.toLowerCase() || '';

// Whether a file opens in the diagram editor instead of the previewer.
export const isDiagramFile = (mimeType?: string, name?: string) =>
    diagramsAvailable() && (mimeType === DIAGRAM_MIME_TYPE || EXTENSIONS.includes(extOf(name)));

// The editor page's path for a file, coming back to the current page when closed.
export const diagramPath = (nodeUid: string) => {
    const { volumeId, nodeId } = splitNodeUid(nodeUid);
    const back = window.location.pathname.replace(/^\/u\/\d+/, '') + window.location.search;
    return `/diagram/${volumeId}/${nodeId}?r=${encodeURIComponent(back)}`;
};

export const openInDiagram = (nodeUid: string) => {
    window.history.pushState({}, '', diagramPath(nodeUid));
    window.dispatchEvent(new PopStateEvent('popstate'));
};

export const newDiagramName = () => c('vd:Diagram').t`New diagram`;

// An empty diagram with one page, as draw.io writes it.
const BLANK =
    '<mxfile><diagram id="page-1" name="Page-1"><mxGraphModel grid="1" gridSize="10" guides="1" tooltips="1" ' +
    'connect="1" arrows="1" fold="1" page="1" pageScale="1" pageWidth="850" pageHeight="1100" math="0" shadow="0">' +
    '<root><mxCell id="0" /><mxCell id="1" parent="0" /></root></mxGraphModel></diagram></mxfile>\n';

// Creates an empty diagram in a folder, encrypted like any upload, and opens it.
export async function createDiagramFile(parentUid: string) {
    const bytes = new TextEncoder().encode(BLANK);
    const drive = getDrive();
    const name = await drive.getAvailableName(parentUid, `${newDiagramName()}.drawio`, NodeType.File);
    const uploader = await drive.getFileUploader(parentUid, name, {
        mediaType: DIAGRAM_MIME_TYPE,
        expectedSize: bytes.byteLength,
        modificationTime: new Date(),
    });
    const controller = await uploader.uploadFromStream(bufferToStream([bytes]), []);
    const { nodeUid } = await controller.completion();
    openInDiagram(nodeUid);
    return nodeUid;
}
