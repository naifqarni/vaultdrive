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

/** "Before you type your password, check the address bar": the host the page is really on. */
export const LedgerHostCheck = () => {
    const host = typeof window === 'undefined' ? '' : window.location.host;
    const value = (
        <bdi key="host" dir="ltr" className="ledger-v">
            {host}
        </bdi>
    );
    return (
        <p className="ledger-host-check" data-testid="ledger-host-check">
            <svg viewBox="0 0 20 20" width="16" height="16" aria-hidden="true" className="shrink-0">
                <circle cx="10" cy="10" r="7.25" fill="none" stroke="currentColor" strokeWidth="1.5" />
                <path d="M10 9v5M10 6.1v.3" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            </svg>
            <span>{c('vd:Ledger').jt`Before you type your password, check that your browser's address bar shows ${value}.`}</span>
        </p>
    );
};

export default LedgerAuthFooter;
