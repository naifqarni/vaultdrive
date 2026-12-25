// vaultdrive: the logo at the start of Drive's top bar: the FSS lockup (Ledger, decision 3): the
// mark, "FSS" and "Drive", drawn by LedgerLockup (web/ledger/components, placed by
// web/scripts/ledger.mjs). Collapsed, the mark alone.
import { Link } from 'react-router-dom-v5-compat';

import { useConfig } from '@proton/app-context/useConfig';
import { LedgerLockup } from '@proton/components/components/ledger/LedgerLockup';
import { getAppName } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';

export const VdLogo = ({ collapsed }: { collapsed: boolean }) => {
    const { APP_NAME } = useConfig();
    // Collapsed, the mark alone has no visible text: name the link (WCAG 2.5.3, 4.1.2).
    return (
        <Link
            to="/"
            className="vd-logo flex items-center flex-nowrap w-full"
            data-testid="main-logo"
            aria-label={collapsed ? getAppName(APP_NAME) : undefined}
        >
            <LedgerLockup app={APPS.PROTONDRIVE} glyphOnly={collapsed} />
        </Link>
    );
};
