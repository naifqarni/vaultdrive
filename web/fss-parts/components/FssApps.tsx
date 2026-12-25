// vaultdrive: Drive's Computers page when it is empty, and the "Get the apps" dialog
// (web/fss-parts/README.md). Proton's offered its desktop and mobile apps, downloaded from proton.me
// (the page asked proton.me for the latest versions); those apps have their API host compiled in
// and cannot connect to this server (docs/self-hosting.md), so nothing here links to them and
// nothing is fetched.
// Copied by web/scripts/fss-parts.mjs to packages/components/components/fss.
import { c } from 'ttag';

import ModalTwo from '../modalTwo/Modal';
import ModalTwoContent from '../modalTwo/ModalContent';
import ModalTwoHeader from '../modalTwo/ModalHeader';
import { ledgerHost } from '../ledger/LedgerHostChip';

const BrowserNote = () => {
    const host = (
        <span className="ledger-v" key="host">
            {ledgerHost()}
        </span>
    );
    return (
        <p className="fss-apps-note">
            {c('vd:Parts').jt`FSS works in an up-to-date browser on any computer, tablet or phone, at ${host}.`}
        </p>
    );
};

export const FssComputersEmpty = () => (
    <div className="fss-empty" data-testid="fss-computers-empty">
        <h2 className="fss-empty-title">{c('vd:Parts').t`No synced computers`}</h2>
        <p className="fss-empty-text">
            {c('vd:Parts')
                .t`There is no desktop sync app for this server. Add files from your browser with New, then Upload.`}
        </p>
        <BrowserNote />
    </div>
);

export const FssAppsModal = (props: { open?: boolean; onClose?: () => void; onExit?: () => void }) => (
    <ModalTwo {...props} size="small">
        <ModalTwoHeader title={c('vd:Parts').t`Apps`} />
        <ModalTwoContent className="mb-8">
            <p className="mt-0">
                {c('vd:Parts').t`There are no desktop or mobile apps for this server. Use FSS in your browser.`}
            </p>
            <BrowserNote />
        </ModalTwoContent>
    </ModalTwo>
);
