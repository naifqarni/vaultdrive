// vaultdrive: Docs, the office suite's home, reached from the app switcher (VdAppSwitcher.tsx).
// Laid out the way CryptPad's office home is: start a blank document, spreadsheet or presentation
// with one click, and below it every office file the person has, newest first, to filter, search
// and open. The design follows CryptPad's; no CryptPad code is used here (web/office/README.md).
//
// The server lists ids only (GET /drive/v2/office/files, internal/server/office_files.go); names
// are decrypted here with the Drive SDK, as in every other view. Files open in the office editor
// (OfficeContainer.tsx), which comes back here when closed. New and uploaded files go to the top
// of My files. A page of the Drive app at /docs, outside Drive's window, like Contacts at /people;
// web/scripts/office.mjs places it.
import type { ChangeEvent, KeyboardEvent, ReactNode } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { VdAppFrame, VdPageHead, VdSideItem } from '@proton/components/containers/app/vaultdrive/VdAppFrame';
import { VdAppIcon } from '@proton/components/containers/app/vaultdrive/VdAppIcon';
import useAppTitle from '@proton/components/hooks/useAppTitle';
import { MimeDoc } from '@proton/file-icons/icons/MimeDoc';
import { MimePpt } from '@proton/file-icons/icons/MimePpt';
import { MimeXls } from '@proton/file-icons/icons/MimeXls';
import { IcArrowOutSquare } from '@proton/icons/icons/IcArrowOutSquare';
import { IcArrowUpLine } from '@proton/icons/icons/IcArrowUpLine';
import { IcGrid2 } from '@proton/icons/icons/IcGrid2';
import { IcClock } from '@proton/icons/icons/IcClock';
import { IcFileLines } from '@proton/icons/icons/IcFileLines';
import { IcPlus } from '@proton/icons/icons/IcPlus';
import { IcPresentationScreen } from '@proton/icons/icons/IcPresentationScreen';
import { IcFolder } from '@proton/icons/icons/IcFolder';
import { IcGrid3 } from '@proton/icons/icons/IcGrid3';
import { IcListBullets } from '@proton/icons/icons/IcListBullets';
import { IcMagnifier } from '@proton/icons/icons/IcMagnifier';
import { getDrive } from '@proton/drive/sdk';
import { APPS } from '@proton/shared/lib/constants';
import { splitExtension } from '@proton/shared/lib/helpers/file';
import humanSize from '@proton/shared/lib/helpers/humanSize';
import { dateLocale } from '@proton/shared/lib/i18n';
import clsx from '@proton/utils/clsx';

import useDriveNavigation from '../legacy/hooks/drive/useNavigate';
import {
    OFFICE_UPLOAD_ACCEPT,
    type OfficeKind,
    createOfficeFile,
    myFilesRootUid,
    officeKindOf,
    openInOffice,
    uploadOfficeFiles,
} from '../utils/officeFiles';
import type { VdRow } from './VdNodeList';
import { vdDecryptListed } from './VdNodeList';
import { vdFriendlyDate } from './vdDate';

import './VdDocsApp.scss';

type Filter = 'all' | OfficeKind;
type Layout = 'grid' | 'list';

const KINDS: OfficeKind[] = ['document', 'spreadsheet', 'presentation'];
const ICONS: Record<OfficeKind, typeof MimeDoc> = { document: MimeDoc, spreadsheet: MimeXls, presentation: MimePpt };

const kindLabel = (kind: OfficeKind) =>
    ({
        document: c('vd:Docs').t`Document`,
        spreadsheet: c('vd:Docs').t`Spreadsheet`,
        presentation: c('vd:Docs').t`Presentation`,
    })[kind];

const newLabel = (kind: OfficeKind) =>
    ({
        document: c('vd:Docs').t`New document`,
        spreadsheet: c('vd:Docs').t`New spreadsheet`,
        presentation: c('vd:Docs').t`New presentation`,
    })[kind];

const filterLabel = (f: Filter) =>
    ({
        all: c('vd:Docs').t`All`,
        document: c('vd:Docs').t`Documents`,
        spreadsheet: c('vd:Docs').t`Spreadsheets`,
        presentation: c('vd:Docs').t`Presentations`,
    })[f];

const SIDE_ICONS: Record<Filter, ReactNode> = {
    all: <IcClock />,
    document: <IcFileLines />,
    spreadsheet: <IcGrid2 />,
    presentation: <IcPresentationScreen />,
};

const LAYOUT_KEY = 'vd-docs-layout';
const readLayout = (): Layout => {
    try {
        return window.localStorage.getItem(LAYOUT_KEY) === 'grid' ? 'grid' : 'list';
    } catch {
        return 'list';
    }
};

type Row = VdRow & { kind: OfficeKind };

const onEnter = (action: () => void) => (e: KeyboardEvent) => {
    if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        action();
    }
};

// The file-name rule (Ledger, decision 16): the base in its own direction and truncating, the
// extension a dimmer left-to-right unit that never truncates.
const Name = ({ name }: { name: string }) => {
    const [base, ext] = splitExtension(name);
    return (
        <span className="vd-fn" title={name}>
            <bdi dir="auto" className="vd-fn-base">
                {base}
            </bdi>
            {ext && (
                <bdi dir="ltr" className="vd-fn-ext">
                    .{ext}
                </bdi>
            )}
        </span>
    );
};

const Modified = ({ date }: { date: Date }) => (
    <time dateTime={date.toISOString()} title={date.toLocaleString(dateLocale.code)}>
        {vdFriendlyDate(date)}
    </time>
);

const ShowInFolder = ({ uid }: { uid: string }) => {
    const { navigateToNodeUid } = useDriveNavigation();
    const label = c('vd:Docs').t`Show in folder`;
    return (
        <button
            type="button"
            className="vd-docs-folder-button"
            title={label}
            aria-label={label}
            onClick={(e) => {
                e.stopPropagation();
                // The folder the file is in, not the file (which would open Drive's previewer).
                const drive = getDrive();
                void drive
                    .getNode(uid)
                    .then((node) => (node.parentUid ? navigateToNodeUid(node.parentUid, drive) : undefined))
                    .catch(() => undefined);
            }}
            data-testid="vd-docs-show-in-folder"
        >
            <IcFolder />
        </button>
    );
};

const Grid = ({ rows }: { rows: Row[] }) => (
    <ul className="vd-docs-grid unstyled m-0" data-testid="vd-docs-files">
        {rows.map((r) => {
            const Icon = ICONS[r.kind];
            const open = () => openInOffice(r.uid);
            return (
                <li key={r.uid}>
                    <div
                        role="link"
                        tabIndex={0}
                        className={clsx('vd-docs-card', `is-${r.kind}`)}
                        onClick={open}
                        onKeyDown={onEnter(open)}
                        data-testid="vd-docs-file"
                    >
                        <span className="vd-docs-card-preview" aria-hidden="true">
                            <Icon size={12} />
                        </span>
                        <span className="vd-docs-card-name flex flex-nowrap items-center">
                            <Icon size={4} className="shrink-0" alt={kindLabel(r.kind)} />
                            <Name name={r.name} />
                        </span>
                        <span className="vd-docs-card-meta flex flex-nowrap items-center">
                            <Modified date={r.modified} />
                            <span className="flex-1" />
                            <ShowInFolder uid={r.uid} />
                        </span>
                    </div>
                </li>
            );
        })}
    </ul>
);

const List = ({ rows }: { rows: Row[] }) => (
    <table className="vd-docs-table w-full" data-testid="vd-docs-files">
        <thead>
            <tr>
                <th className="vd-docs-col-name">{c('Label').t`Name`}</th>
                <th className="vd-docs-col-kind">{c('vd:Docs').t`Type`}</th>
                <th className="vd-docs-col-modified">{c('Label').t`Modified`}</th>
                <th className="vd-docs-col-size">{c('Label').t`Size`}</th>
                <th className="vd-docs-col-action" aria-hidden="true" />
            </tr>
        </thead>
        <tbody>
            {rows.map((r) => {
                const Icon = ICONS[r.kind];
                const open = () => openInOffice(r.uid);
                return (
                    <tr key={r.uid} tabIndex={0} onClick={open} onKeyDown={onEnter(open)} data-testid="vd-docs-file">
                        <td className="vd-docs-col-name">
                            <span className="flex flex-nowrap items-center min-w-0">
                                <Icon size={5} className="shrink-0" alt="" />
                                <Name name={r.name} />
                            </span>
                        </td>
                        <td className="vd-docs-col-kind">{kindLabel(r.kind)}</td>
                        <td className="vd-docs-col-modified">
                            <Modified date={r.modified} />
                        </td>
                        <td className="vd-docs-col-size">{r.size !== undefined ? humanSize({ bytes: r.size }) : ''}</td>
                        <td className="vd-docs-col-action">
                            <ShowInFolder uid={r.uid} />
                        </td>
                    </tr>
                );
            })}
        </tbody>
    </table>
);

const Empty = ({ icon, title, text }: { icon: ReactNode; title: string; text: string }) => (
    <div className="vd-docs-empty" data-testid="vd-docs-empty">
        <div className="vd-docs-empty-icon">{icon}</div>
        <h3 className="vd-docs-empty-title">{title}</h3>
        <p className="vd-docs-empty-text">{text}</p>
    </div>
);

export const VdDocsApp = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const title = c('vd:Apps').t`Docs`;
    useAppTitle(title);

    const [rows, setRows] = useState<Row[]>();
    const [filter, setFilter] = useState<Filter>('all');
    const [query, setQuery] = useState('');
    const [layout, setLayoutState] = useState<Layout>(readLayout);
    const [busy, setBusy] = useState<OfficeKind | 'upload'>();
    const upload = useRef<HTMLInputElement>(null);
    const [newOpen, setNewOpen] = useState(false);
    const newMenuRef = useRef<HTMLDivElement>(null);
    useEffect(() => {
        if (!newOpen) {
            return;
        }
        const onDown = (e: MouseEvent) => {
            if (!newMenuRef.current?.contains(e.target as Node)) {
                setNewOpen(false);
            }
        };
        const onKey = (e: globalThis.KeyboardEvent) => e.key === 'Escape' && setNewOpen(false);
        document.addEventListener('mousedown', onDown);
        document.addEventListener('keydown', onKey);
        return () => {
            document.removeEventListener('mousedown', onDown);
            document.removeEventListener('keydown', onKey);
        };
    }, [newOpen]);
    // Drive sends opening an old Proton document here (web/scripts/office.mjs).
    const [oldDoc, setOldDoc] = useState(() => new URLSearchParams(window.location.search).has('old-doc'));

    const load = useCallback(() => {
        let live = true;
        void api<{ Items: { VolumeID: string; LinkID: string; Time: number }[] }>({ url: 'drive/v2/office/files', method: 'get' })
            .then((r) => vdDecryptListed(r.Items))
            .then((out) => {
                if (!live) {
                    return;
                }
                const next: Row[] = [];
                for (const r of out) {
                    const kind = officeKindOf(r.mediaType, r.name);
                    if (kind) {
                        next.push({ ...r, kind });
                    }
                }
                setRows(next);
            })
            .catch(() => live && setRows([]));
        return () => {
            live = false;
        };
    }, [api]);
    useEffect(load, [load]);

    const setLayout = (l: Layout) => {
        setLayoutState(l);
        try {
            window.localStorage.setItem(LAYOUT_KEY, l);
        } catch {
            // Kept for this visit only.
        }
    };

    const create = (kind: OfficeKind) => {
        if (busy) {
            return;
        }
        setBusy(kind);
        myFilesRootUid()
            .then((root) => createOfficeFile(root, kind))
            .catch((e) => {
                console.error(e);
                createNotification({ type: 'error', text: c('vd:Office').t`The file could not be created.` });
            })
            .finally(() => setBusy(undefined));
    };

    const onUpload = (e: ChangeEvent<HTMLInputElement>) => {
        const files = [...(e.target.files || [])];
        e.target.value = '';
        if (!files.length) {
            return;
        }
        setBusy('upload');
        myFilesRootUid()
            .then((root) => uploadOfficeFiles(root, files))
            .then((uids) => {
                if (uids.length < files.length) {
                    createNotification({
                        type: 'warning',
                        text: c('vd:Docs').t`Only documents, spreadsheets and presentations can be added here.`,
                    });
                }
                if (uids.length === 1 && files.length === 1) {
                    openInOffice(uids[0]);
                } else {
                    load();
                }
            })
            .catch((err) => {
                console.error(err);
                createNotification({ type: 'error', text: c('vd:Docs').t`The upload failed.` });
                load();
            })
            .finally(() => setBusy(undefined));
    };

    const shown = useMemo(() => {
        const q = query.trim().toLocaleLowerCase();
        return (rows || []).filter((r) => (filter === 'all' || r.kind === filter) && (!q || r.name.toLocaleLowerCase().includes(q)));
    }, [rows, filter, query]);

    const head = filter === 'all' ? c('vd:Docs').t`Recent` : filterLabel(filter);
    const count = rows ? rows.length : 0;
    const countText = rows
        ? filter === 'all' && !query
            ? c('vd:Docs').t`${count} files in your Drive that Docs can open`
            : c('vd:Docs').t`${shown.length} of ${count} files in your Drive that Docs can open`
        : '';

    const sidebar = (
        <>
            {(['all', ...KINDS] as Filter[]).map((f) => (
                <VdSideItem
                    key={f}
                    icon={SIDE_ICONS[f]}
                    label={f === 'all' ? c('vd:Docs').t`Recent` : filterLabel(f)}
                    current={filter === f}
                    onClick={() => setFilter(f)}
                    data-testid={`vd-docs-filter-${f}`}
                />
            ))}
            <div className="vd-side-sep" aria-hidden="true" />
            <VdSideItem icon={<IcFolder />} label={c('vd:Docs').t`Open in Drive`} href="/" end={<IcArrowOutSquare size={3.5} />} />
            <p className="vd-side-note">
                {c('vd:Docs')
                    .t`Docs shows the documents, spreadsheets and presentations in your Drive. Moving or sharing one here changes it in Drive too.`}
            </p>
        </>
    );

    const search = (
        <label className="vd-frame-field">
            <IcMagnifier className="shrink-0" alt="" />
            <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={c('vd:Docs').t`Search documents, spreadsheets and presentations`}
                aria-label={c('vd:Docs').t`Search documents`}
                data-testid="vd-docs-search"
            />
        </label>
    );

    return (
        <VdAppFrame
            app={APPS.PROTONDOCS}
            home="/docs"
            search={search}
            sidebar={sidebar}
            className="vd-docs-app"
            data-testid="vd-docs-app"
        >
            <VdPageHead
                title={head}
                buttons={
                    <>
                        <div className="vd-docs-new-wrap" ref={newMenuRef}>
                            <button
                                type="button"
                                className="vd-btn"
                                aria-haspopup="menu"
                                aria-expanded={newOpen}
                                onClick={() => setNewOpen((v) => !v)}
                                disabled={!!busy}
                                data-testid="vd-docs-new"
                            >
                                <IcPlus alt="" />
                                {c('vd:Docs').t`New`}
                            </button>
                            {newOpen && (
                                <ul className="vd-docs-new-menu unstyled m-0" role="menu">
                                    {KINDS.map((kind) => {
                                        const Icon = ICONS[kind];
                                        return (
                                            <li key={kind} role="none">
                                                <button
                                                    type="button"
                                                    role="menuitem"
                                                    onClick={() => {
                                                        setNewOpen(false);
                                                        create(kind);
                                                    }}
                                                    data-testid={`vd-docs-menu-new-${kind}`}
                                                >
                                                    <Icon size={5} alt="" />
                                                    {newLabel(kind)}
                                                </button>
                                            </li>
                                        );
                                    })}
                                    <li role="none" className="vd-docs-new-menu-sep">
                                        <button
                                            type="button"
                                            role="menuitem"
                                            onClick={() => {
                                                setNewOpen(false);
                                                upload.current?.click();
                                            }}
                                        >
                                            <IcArrowUpLine size={5} alt="" />
                                            {c('vd:Docs').t`Upload a file`}
                                        </button>
                                    </li>
                                </ul>
                            )}
                        </div>
                        <button
                            type="button"
                            className="vd-btn vd-btn-primary"
                            onClick={() => upload.current?.click()}
                            disabled={!!busy}
                            aria-busy={busy === 'upload'}
                            data-testid="vd-docs-upload"
                        >
                            {busy === 'upload' ? <CircleLoader size="small" /> : <IcArrowUpLine alt="" />}
                            {c('vd:Docs').t`Upload`}
                        </button>
                    </>
                }
                actions={
                    <div className="vd-docs-layout flex flex-nowrap" role="group" aria-label={c('vd:Docs').t`View`}>
                        <button
                            type="button"
                            className={clsx(layout === 'list' && 'is-current')}
                            aria-pressed={layout === 'list'}
                            title={c('vd:Docs').t`List`}
                            onClick={() => setLayout('list')}
                            data-testid="vd-docs-layout-list"
                        >
                            <IcListBullets alt={c('vd:Docs').t`List`} />
                        </button>
                        <button
                            type="button"
                            className={clsx(layout === 'grid' && 'is-current')}
                            aria-pressed={layout === 'grid'}
                            title={c('vd:Docs').t`Grid`}
                            onClick={() => setLayout('grid')}
                            data-testid="vd-docs-layout-grid"
                        >
                            <IcGrid3 alt={c('vd:Docs').t`Grid`} />
                        </button>
                    </div>
                }
                sub={
                    <>
                        {KINDS.map((kind) => {
                            const Icon = ICONS[kind];
                            return (
                                <button
                                    key={kind}
                                    type="button"
                                    className={clsx('vd-btn vd-docs-tile', `is-${kind}`)}
                                    onClick={() => create(kind)}
                                    disabled={!!busy}
                                    aria-busy={busy === kind}
                                    data-testid={`vd-docs-new-${kind}`}
                                >
                                    {busy === kind ? <CircleLoader size="small" /> : <Icon size={5} alt="" />}
                                    {newLabel(kind)}
                                </button>
                            );
                        })}
                        <input
                            ref={upload}
                            type="file"
                            multiple
                            accept={OFFICE_UPLOAD_ACCEPT}
                            className="sr-only"
                            tabIndex={-1}
                            aria-label={c('vd:Docs').t`Upload a file`}
                            onChange={onUpload}
                            data-testid="vd-docs-upload-input"
                        />
                        <span className="vd-docs-saved-in">{c('vd:Docs').t`New files are saved in My files.`}</span>
                    </>
                }
            />
            {oldDoc && (
                <div className="vd-docs-notice flex flex-nowrap items-start" role="alert" data-testid="vd-docs-old-doc">
                    <p className="m-0 flex-1">
                        {c('vd:Docs')
                            .t`That file was made in the previous Docs editor, which is no longer available, so it can't be opened here. It is still in your Drive, unchanged. New documents, spreadsheets and presentations are made below.`}
                    </p>
                    <button
                        type="button"
                        className="vd-docs-notice-close"
                        onClick={() => setOldDoc(false)}
                        aria-label={c('Action').t`Close`}
                        title={c('Action').t`Close`}
                    >
                        ×
                    </button>
                </div>
            )}
            <section className="vd-docs-files" aria-label={head}>
                {!rows && (
                    <div className="flex justify-center py-8">
                        <CircleLoader size="medium" />
                    </div>
                )}
                {rows && shown.length > 0 && (layout === 'grid' ? <Grid rows={shown} /> : <List rows={shown} />)}
                {rows && rows.length === 0 && (
                    <Empty
                        icon={<VdAppIcon app="docs" size={48} />}
                        title={c('vd:Docs').t`No documents yet`}
                        text={c('vd:Docs')
                            .t`Start a blank file above, or upload a Word, Excel or PowerPoint file. Files are encrypted on this device before they are uploaded.`}
                    />
                )}
                {rows && rows.length > 0 && shown.length === 0 && (
                    <Empty
                        icon={<IcMagnifier size={8} />}
                        title={c('vd:Docs').t`Nothing matches`}
                        text={c('vd:Docs').t`Try another name or filter.`}
                    />
                )}
                {rows && rows.length > 0 && <p className="vd-docs-count" data-testid="vd-docs-count">{countText}</p>}
            </section>
        </VdAppFrame>
    );
};

export default VdDocsApp;
