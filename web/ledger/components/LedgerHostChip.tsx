// vaultdrive: the host chip (Ledger, decision 6): the server this page talks to, in mono, and an
// optional status beside it (Drive passes its upload state, web/files-look/components/VdHostChip).
// Every app is served on a sibling host of one domain (drive.<domain>, account.<domain>, ...) and
// sends its API calls to its own origin (/api), so the chip shows that domain; the full host is in
// the tooltip. Nothing here is read from the server or from the page's content.
// Copied by web/scripts/ledger.mjs to packages/components/components/ledger.
import type { ReactNode } from 'react';

import { c } from 'ttag';

import clsx from '@proton/utils/clsx';

const APP_HOSTS = /^(drive|account|calendar|docs|docs-editor|verify|office)\./;

/** The deployment's domain: this page's host without the app's own label. */
export const ledgerHost = () => {
    const host = typeof window === 'undefined' ? '' : window.location.host;
    const bare = host.replace(APP_HOSTS, '');
    // Keep the app label when stripping it would leave a single label (drive.localhost).
    return bare.includes('.') ? bare : host;
};

export const LedgerHostChip = ({ status, className }: { status?: ReactNode; className?: string }) => {
    const host = typeof window === 'undefined' ? '' : window.location.host;
    return (
        <span
            className={clsx('vd-host-chip', className)}
            title={c('vd:Ledger').t`Connected to ${host}`}
            data-testid="vd-host-chip"
        >
            <span className="vd-host-chip-host ledger-v">{ledgerHost()}</span>
            {status ? <span className="vd-host-chip-status">{status}</span> : null}
        </span>
    );
};

export default LedgerHostChip;
