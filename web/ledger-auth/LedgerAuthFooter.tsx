// vaultdrive: the signed-out pages' footer and the address check under the sign-in card (Ledger,
// FINAL.md "Sign-in"). Copied by web/scripts/ledger-auth.mjs into the Account app's public pages.
// Presentation only: it reads nothing from the server.
import type { ReactNode } from 'react';

import { c } from 'ttag';

import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

const isArabic = () => typeof document !== 'undefined' && document.documentElement.lang.startsWith('ar');

/** The help pages live on the Drive host (web/help); /source is answered on every host. */
const helpHref = () => getAppHref(isArabic() ? '/help/ar/' : '/help/', APPS.PROTONDRIVE);

export const LedgerAuthFooter = ({ className }: { className?: string }) => (
    <footer className={clsx('ledger-auth-footer', className)} data-testid="ledger-auth-footer">
        <span className="ledger-auth-footer-claim">
            <bdi dir="ltr">FSS</bdi>
            <span aria-hidden="true"> · </span>
            {c('vd:Ledger').t`End-to-end encrypted`}
        </span>
        <span className="ledger-auth-footer-links">
            <a href={helpHref()} target="_blank" rel="noopener noreferrer">
                {c('vd:Ledger').t`Help`}
            </a>
            <span aria-hidden="true"> · </span>
            <a href="/source" target="_blank" rel="noopener noreferrer">
                {c('vd:Ledger').t`Source code`}
            </a>
        </span>
    </footer>
);

/**
 * "Check that the site in your browser's address bar ends in .<domain>" (with the dot, which
 * "evil<domain>" does not have, and no full stop after it, which in Arabic would sit beside
 * that dot and read as ".."): short, under the card, lined up with
 * its form. The domain is fixed at build time
 * (BRAND_DOMAIN, filled in by web/scripts/ledger-auth.mjs), never read from the page's own
 * address: a copied page on another host then still names the real domain, which won't match its
 * address bar. Without a build domain the advice is given without one.
 */
const LEDGER_DOMAIN: string = '__VD_LEDGER_DOMAIN__';

export const LedgerHostCheck = () => {
    const domain = LEDGER_DOMAIN.startsWith('__') ? '' : LEDGER_DOMAIN;
    const value = (
        <bdi key="domain" dir="ltr" className="ledger-v">
            .{domain}
        </bdi>
    );
    return (
        <p className="ledger-host-check" data-testid="ledger-host-check">
            <span>
                {domain
                    ? c('vd:Ledger').jt`Check that the site in your browser's address bar ends in ${value}`
                    : c('vd:Ledger').t`Check the site in your browser's address bar.`}
            </span>
        </p>
    );
};

/*
 * The sign-in and sign-up journey's side panel (wide screens only): the FSS lockup, one true
 * sentence, and a field of sheets drawn from the mark, one of them sealed. Decorative apart
 * from the sentence; it is the same on every step, so the steps read as one journey.
 */
const SHEETS_COLS = 7;
const SHEETS_ROWS = 6;
const SEALED = 3 * SHEETS_COLS + 4; // the one sheet drawn whole, a little off centre
const FILLED = new Set([2, 9, 12, 17, 26, 30, 33, 38]);

const Sheets = () => {
    const cells = [];
    for (let r = 0; r < SHEETS_ROWS; r++) {
        for (let col = 0; col < SHEETS_COLS; col++) {
            const i = r * SHEETS_COLS + col;
            const x = col * 64 + 14;
            const y = r * 76 + 10;
            const sheet = `M${x} ${y}h24l12 12v40h-36z`;
            const fold = `M${x + 24} ${y}v12h12z`;
            cells.push(
                <g key={i} className={i === SEALED ? 'is-sealed' : FILLED.has(i) ? 'is-filled' : undefined}>
                    <path className="ledger-sheets-sheet" d={sheet} />
                    <path className="ledger-sheets-fold" d={fold} />
                </g>
            );
        }
    }
    return (
        <svg
            className="ledger-sheets"
            viewBox={`0 0 ${SHEETS_COLS * 64} ${SHEETS_ROWS * 76}`}
            aria-hidden="true"
            focusable="false"
        >
            {cells}
        </svg>
    );
};

export const LedgerAuthAside = ({ lockup }: { lockup?: ReactNode }) => (
    <aside className="ledger-auth-aside" data-testid="ledger-auth-aside" aria-label={c('vd:Ledger').t`About FSS`}>
        <div className="ledger-auth-aside-brand">{lockup}</div>
        <Sheets />
        <div className="ledger-auth-aside-words">
            <p className="ledger-auth-aside-line">
                {c('vd:Ledger').t`Your files are encrypted on this device, before they are uploaded.`}
            </p>
            <p className="ledger-auth-aside-meta">
                {c('vd:Ledger').t`End-to-end encrypted`}
                <span aria-hidden="true"> · </span>
                {c('vd:Ledger').t`Open source`}
            </p>
        </div>
    </aside>
);

export default LedgerAuthFooter;
