// vaultdrive: the logo at the start of Drive's top bar: the FSS lockup (Ledger, decision 3): the
// mark, "FSS" and "Drive", drawn by LedgerLockup (web/ledger/components, placed by
// web/scripts/ledger.mjs). Collapsed, the mark alone.
import { Link } from 'react-router-dom-v5-compat';

import { LedgerLockup } from '@proton/components/components/ledger/LedgerLockup';
import { APPS } from '@proton/shared/lib/constants';

export const VdLogo = ({ collapsed }: { collapsed: boolean }) => (
    <Link to="/" className="vd-logo flex items-center flex-nowrap w-full" data-testid="main-logo">
        <LedgerLockup app={APPS.PROTONDRIVE} glyphOnly={collapsed} />
    </Link>
);
