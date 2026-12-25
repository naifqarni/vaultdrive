// vaultdrive: the FSS lockup (Ledger, decision 3): the mark, then "FSS" (Plex 600), then the app's
// name (Plex 400), in one text colour. "FSS Drive" and "FSS Docs" stay a Latin left-to-right unit
// in both languages; Calendar and Settings are translated and follow the page's direction.
// Copied by web/scripts/ledger.mjs to packages/components/components/ledger; Proton's Logo
// (sidebars, the sign-in pages) and Drive's VdLogo draw this. The look is ledger.scss.
import { c } from 'ttag';

import { useConfig } from '@proton/app-context/useConfig';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

export const LEDGER_PRODUCT = 'FSS';

/** The mark: a white sheet with its fold in the signal blue, on an ink tile. */
export const LedgerMark = ({ size = 28 }: { size?: number }) => (
    <svg className="ledger-mark" width={size} height={size} viewBox="0 0 36 36" aria-hidden="true" focusable="false">
        <rect className="ledger-mark-tile" x=".5" y=".5" width="35" height="35" rx="7" />
        <path className="ledger-mark-sheet" d="M10.5 7h8.75L25.5 13.25V29h-15z" />
        <path className="ledger-mark-fold" d="M19.25 7v6.25h6.25z" />
    </svg>
);

/** The app's name in the lockup, or '' for the bare product (the sign-in pages). */
export const ledgerAppName = (app?: string): { name: string; latin: boolean } => {
    switch (app) {
        case APPS.PROTONDRIVE:
            return { name: 'Drive', latin: true };
        case APPS.PROTONDOCS:
        case APPS.PROTONDOCSEDITOR:
            return { name: 'Docs', latin: true };
        case APPS.PROTONCALENDAR:
            return { name: c('vd:Ledger').t`Calendar`, latin: false };
        case 'contacts':
            return { name: c('vd:Ledger').t`Contacts`, latin: false };
        case APPS.PROTONACCOUNT:
            return { name: c('vd:Ledger').t`Settings`, latin: false };
        default:
            return { name: '', latin: true };
    }
};

interface Props {
    app?: string;
    /** The mark only (a collapsed sidebar). */
    glyphOnly?: boolean;
    size?: number;
    className?: string;
}

export const LedgerLockup = ({ app, glyphOnly = false, size = 28, className }: Props) => {
    const { APP_NAME } = useConfig();
    // In the Account app every page is a settings page, whichever app it is opened for
    // (account.<domain>/drive/...): the lockup says Settings. The sign-in pages pass no app.
    const { name, latin } = ledgerAppName(app && APP_NAME === APPS.PROTONACCOUNT ? APPS.PROTONACCOUNT : app);
    const label = name ? `${LEDGER_PRODUCT} ${name}` : LEDGER_PRODUCT;
    return (
        <span className={clsx('ledger-lockup', className)} role="img" aria-label={label}>
            <LedgerMark size={size} />
            {!glyphOnly && (
                <span className="ledger-wm" dir={latin ? 'ltr' : undefined} aria-hidden="true">
                    <b>{LEDGER_PRODUCT}</b>
                    {name && <span>{name}</span>}
                </span>
            )}
        </span>
    );
};

export default LedgerLockup;
