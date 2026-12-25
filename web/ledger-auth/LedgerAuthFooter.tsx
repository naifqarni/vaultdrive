// vaultdrive: the signed-out pages' footer and the address check under the sign-in card (Ledger,
// FINAL.md "Sign-in"). Copied by web/scripts/ledger-auth.mjs into the Account app's public pages.
// Presentation only: it reads nothing from the server.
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
 * "Before you type your password, check the address bar." The domain is fixed at build time
 * (BRAND_DOMAIN, filled in by web/scripts/ledger-auth.mjs), never read from the page's own
 * address: a copied page on another host then still names the real domain, which won't match its
 * address bar. Without a build domain the advice is given without one.
 */
const LEDGER_DOMAIN: string = '__VD_LEDGER_DOMAIN__';

export const LedgerHostCheck = () => {
    const domain = LEDGER_DOMAIN.startsWith('__') ? '' : LEDGER_DOMAIN;
    const value = (
        <bdi key="domain" dir="ltr" className="ledger-v">
            {domain}
        </bdi>
    );
    return (
        <p className="ledger-host-check" data-testid="ledger-host-check">
            <svg viewBox="0 0 20 20" width="16" height="16" aria-hidden="true" className="shrink-0">
                <path
                    d="M10 2.5 4 4.75v4.6c0 3.7 2.55 6.75 6 8.15 3.45-1.4 6-4.45 6-8.15v-4.6L10 2.5Z"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinejoin="round"
                />
            </svg>
            <span>
                {domain
                    ? c('vd:Ledger').jt`Your password never leaves this device. Before you type it, check that the address in your browser's address bar ends in ${value}.`
                    : c('vd:Ledger').t`Your password never leaves this device. Before you type it, check the address in your browser's address bar.`}
            </span>
        </p>
    );
};

export default LedgerAuthFooter;
