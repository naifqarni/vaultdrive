// vaultdrive: the FSS file-type icons (Ledger, decision 17). Copied to packages/file-icons/ by
// web/scripts/drive-look.mjs, which makes getFileIcon() return these instead of Proton's.
//
// One shape for every file: the FSS sheet with a fold in the family colour (doc, sheet, slide,
// pdf, image, other) and a mono band with the real extension (PDF, DOCX, XLSX...). Folders are a
// warm grey folder. Presentation only: the icon is chosen from the file's media type, as before.
import React from 'react';

import clsx from '@proton/utils/clsx';

import type { MimeIconComponent, MimeIconComponentProps } from './component';

type Family = 'doc' | 'sheet' | 'slide' | 'pdf' | 'image' | 'other';

// The band's label for the common media types; anything else gets its family's short label.
const LABELS: Record<string, [Family, string]> = {
    'application/pdf': ['pdf', 'PDF'],
    'application/msword': ['doc', 'DOC'],
    'application/vnd.openxmlformats-officedocument.wordprocessingml.document': ['doc', 'DOCX'],
    'application/vnd.oasis.opendocument.text': ['doc', 'ODT'],
    'application/rtf': ['doc', 'RTF'],
    'application/vnd.apple.pages': ['doc', 'PAGES'],
    'application/vnd.ms-excel': ['sheet', 'XLS'],
    'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet': ['sheet', 'XLSX'],
    'application/vnd.oasis.opendocument.spreadsheet': ['sheet', 'ODS'],
    'application/vnd.apple.numbers': ['sheet', 'NUM'],
    'text/csv': ['sheet', 'CSV'],
    'application/vnd.ms-powerpoint': ['slide', 'PPT'],
    'application/vnd.openxmlformats-officedocument.presentationml.presentation': ['slide', 'PPTX'],
    'application/vnd.oasis.opendocument.presentation': ['slide', 'ODP'],
    'application/vnd.apple.keynote': ['slide', 'KEY'],
    'application/zip': ['other', 'ZIP'],
    'application/x-zip-compressed': ['other', 'ZIP'],
    'application/x-rar-compressed': ['other', 'RAR'],
    'application/vnd.rar': ['other', 'RAR'],
    'application/x-7z-compressed': ['other', '7Z'],
    'application/gzip': ['other', 'GZ'],
    'application/x-gzip': ['other', 'GZ'],
    'text/plain': ['doc', 'TXT'],
    'text/markdown': ['doc', 'MD'],
    'text/html': ['other', 'HTML'],
    'application/json': ['other', 'JSON'],
    'application/xml': ['other', 'XML'],
    'text/xml': ['other', 'XML'],
    'text/calendar': ['other', 'ICS'],
    'application/pgp-keys': ['other', 'KEY'],
    'image/jpeg': ['image', 'JPG'],
    'image/png': ['image', 'PNG'],
    'image/gif': ['image', 'GIF'],
    'image/webp': ['image', 'WEBP'],
    'image/heic': ['image', 'HEIC'],
    'image/svg+xml': ['image', 'SVG'],
    'image/tiff': ['image', 'TIFF'],
};

export const vdFileFamily = (mimeType: string): [Family, string] => {
    const known = LABELS[mimeType];
    if (known) {
        return known;
    }
    const [kind, sub = ''] = mimeType.split('/');
    if (kind === 'image') {
        return ['image', sub.replace(/^x-/, '').slice(0, 4).toUpperCase() || 'IMG'];
    }
    if (kind === 'video') {
        return ['image', sub.replace(/^x-/, '').slice(0, 4).toUpperCase() || 'VID'];
    }
    if (kind === 'audio') {
        return ['other', sub.replace(/^x-/, '').slice(0, 4).toUpperCase() || 'AUD'];
    }
    if (/spreadsheet|excel/.test(mimeType)) {
        return ['sheet', 'SHEET'];
    }
    if (/presentation|powerpoint/.test(mimeType)) {
        return ['slide', 'SLIDE'];
    }
    if (/wordprocessing|document/.test(mimeType)) {
        return ['doc', 'DOC'];
    }
    if (kind === 'text') {
        return ['doc', 'TXT'];
    }
    return ['other', ''];
};

const sizeClass = (size: number | undefined, className?: string) =>
    clsx('vd-ficon', `icon-size-${size ?? 4}`, className);

const Sheet = ({ family, label, alt, title, size = 4, className, ...rest }: MimeIconComponentProps & { family: Family; label: string }) => (
    <svg
        role="img"
        viewBox="0 0 26 28"
        focusable="false"
        aria-hidden={alt ? undefined : true}
        aria-label={alt || undefined}
        direction="ltr"
        className={sizeClass(size, clsx(className, `vd-ficon--${family}`))}
        data-vd-ficon={family}
        {...rest}
    >
        {title ? <title>{title}</title> : null}
        <path className="vd-ficon-sheet" d="M4.5 1.5h10.5L21.5 8v18.5h-17z" />
        <path className="vd-ficon-fold" d="M15 1.5V8h6.5z" />
        {label ? (
            <>
                <rect className="vd-ficon-band" x="1" y="14" width="24" height="9.5" rx="1.5" />
                <text
                    className="vd-ficon-label"
                    x="13"
                    y="21.4"
                    textAnchor="middle"
                    textLength={label.length > 4 ? 21 : undefined}
                    lengthAdjust="spacingAndGlyphs"
                >
                    {label}
                </text>
            </>
        ) : (
            <path className="vd-ficon-lines" d="M8 14.5h10M8 18h10M8 21.5h6" />
        )}
    </svg>
);

const cache = new Map<string, MimeIconComponent>();

/** The FSS icon component for a media type ("Folder" and "Album" too, as Proton's getFileIcon takes them). */
export const getVdFileIcon = (mimeType: string): MimeIconComponent => {
    const hit = cache.get(mimeType);
    if (hit) {
        return hit;
    }
    let Icon: MimeIconComponent;
    if (mimeType === 'Folder' || mimeType === 'Album') {
        Icon = ({ alt, title, size = 4, className, ...rest }: MimeIconComponentProps) => (
            <svg
                role="img"
                viewBox="0 0 26 28"
                focusable="false"
                aria-hidden={alt ? undefined : true}
                aria-label={alt || undefined}
                className={sizeClass(size, clsx(className, 'vd-ficon--folder'))}
                data-vd-ficon="folder"
                {...rest}
            >
                {title ? <title>{title}</title> : null}
                <path className="vd-ficon-tab" d="M2 6.5h7.5l2 2.25H24V22H2z" />
                <path className="vd-ficon-folder" d="M2 10.25h22V23H2z" />
            </svg>
        );
    } else {
        const [family, label] = vdFileFamily(mimeType);
        Icon = (props: MimeIconComponentProps) => <Sheet family={family} label={label} {...props} />;
    }
    cache.set(mimeType, Icon);
    return Icon;
};
