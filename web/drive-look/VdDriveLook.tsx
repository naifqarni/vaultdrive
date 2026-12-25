// vaultdrive: small pieces of the Ledger Drive pages (web/scripts/drive-look.mjs copies this to
// applications/drive/src/app/vaultdrive/): the empty-state mark, the facts line of a public link
// page and the facts block of an error page. Presentation only; nothing here talks to the server.
import { useState } from 'react';

import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';
import { ledgerHost } from '@proton/components/components/ledger/LedgerHostChip';
import { textToClipboard } from '@proton/shared/lib/helpers/browser';

/** The FSS sheet, drawn in ink with its fold in the signal blue: the mark of every empty state. */
export const VdEmptyMark = ({ size = 64 }: { size?: number }) => (
    <svg className="vd-empty-mark" width={size} height={size * 1.4} viewBox="0 0 40 56" aria-hidden="true" focusable="false">
        <path className="vd-empty-mark-sheet" d="M3 3h22l12 12v38H3z" />
        <path className="vd-empty-mark-fold" d="M25 3v12h12z" />
        <path className="vd-empty-mark-lines" d="M10 27h20M10 33h20M10 39h13" />
    </svg>
);

/** The host the visitor's browser talks to, as a mono value. */
const Host = () => (
    <bdi className="ledger-v" dir="ltr">
        {ledgerHost()}
    </bdi>
);

/**
 * The plain facts under a public link's content. True for every public link: the content and
 * its name are decrypted in this page, and the key's part of the link (after the #) is never sent
 * by a browser. With a password the visitor typed, the server checks it by SRP without learning it.
 */
export const VdPublicFacts = ({ withPassword }: { withPassword?: boolean }) => {
    const host = <Host key="host" />;
    return (
        <div className="vd-public-facts" data-testid="vd-public-facts">
            <p className="m-0">
                {withPassword
                    ? c('vd:Drive')
                          .jt`Decrypted in your browser. The part of the link after # and the password you typed are never sent to ${host}.`
                    : c('vd:Drive')
                          .jt`Decrypted in your browser. The key is in the part of the link after #, and that part never reaches ${host}.`}
            </p>
            <p className="m-0 vd-public-facts-check">
                {c('vd:Drive').jt`Check that the address bar shows ${host} before you download anything.`}
            </p>
        </div>
    );
};

const pad = (n: number) => String(n).padStart(2, '0');
/** 2026-12-24 14:18:07 +03: local time, 24-hour, with the UTC offset. */
export const vdStamp = (d: Date) => {
    const off = -d.getTimezoneOffset();
    const sign = off >= 0 ? '+' : '-';
    const oh = pad(Math.floor(Math.abs(off) / 60));
    const om = Math.abs(off) % 60;
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())} ${sign}${oh}${om ? pad(om) : ''}`;
};

/**
 * An error's facts as a key-value list, for support: what we know (a code, when it happened, the
 * page's host) and a copy button. Contains nothing from the file.
 */
export const VdErrorFacts = ({ code, at }: { code?: string | number; at: Date }) => {
    const [copied, setCopied] = useState(false);
    const host = ledgerHost();
    const stamp = vdStamp(at);
    const lines = [
        code !== undefined && code !== '' ? `${c('vd:Drive').t`Code`}: ${code}` : '',
        `${c('vd:Drive').t`Time`}: ${stamp}`,
        `${c('vd:Drive').t`Server`}: ${host}`,
    ].filter(Boolean);
    return (
        <div className="vd-error-facts" data-testid="vd-error-facts">
            <dl className="vd-error-facts-list">
                {code !== undefined && code !== '' && (
                    <>
                        <dt>{c('vd:Drive').t`Code`}</dt>
                        <dd className="ledger-v" dir="ltr">{code}</dd>
                    </>
                )}
                <dt>{c('vd:Drive').t`Time`}</dt>
                <dd className="ledger-v" dir="ltr">{stamp}</dd>
                <dt>{c('vd:Drive').t`Server`}</dt>
                <dd className="ledger-v" dir="ltr">{host}</dd>
            </dl>
            <Button
                shape="outline"
                size="small"
                className="vd-error-facts-copy"
                onClick={(e) => {
                    textToClipboard(lines.join('\n'), e.currentTarget);
                    setCopied(true);
                }}
            >
                {copied ? c('vd:Drive').t`Copied` : c('vd:Drive').t`Copy for support`}
            </Button>
            <p className="vd-error-facts-note m-0">
                {c('vd:Drive').t`These lines contain nothing from the file. Send them to your IT team if you need help.`}
            </p>
        </div>
    );
};

// The last error a public link page met, for its error page (set by usePublicLink, read by
// PublicPageError). A module variable: the page shows one link.
let lastPublicError: { code?: string | number; at: Date } | undefined;
export const vdNotePublicError = (e: unknown) => {
    const err = e as { code?: number | string; statusCode?: number } | undefined;
    lastPublicError = { code: err?.code ?? err?.statusCode, at: new Date() };
};
export const vdLastPublicError = () => lastPublicError ?? { at: new Date() };
