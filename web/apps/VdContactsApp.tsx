// vaultdrive: Contacts as an app of its own, reached from the app switcher (VdAppSwitcher.tsx).
// Proton has contacts only as a side panel inside its apps; here the same contacts and groups
// (Proton's contact components, end-to-end encrypted as before) fill a page with its own top bar
// and no Drive around it. It is served by the Drive app at /people (/contacts is the API's path)
// so that it needs no other build or host. web/scripts/app-switcher.mjs places it.
//
// Ledger look (web/scripts/calendar-look.mjs, web/calendar-look/contacts-look.scss): the same top
// bar as Drive (lockup, host chip, app switcher, account), then the page template of every Ledger
// page: the title, one line on what the page holds, and the list as a hairline table under the
// one ink rule (the list's toolbar, as a table header).
// The line under the title is true of the server (docs/contacts-and-teams.md): your organization's
// members are listed from the account data the server holds; your own contacts' cards are
// encrypted and signed on your device, and the server reads only their names and addresses.
import { Link } from 'react-router-dom-v5-compat';
import { c } from 'ttag';

import ContactsTabImportDropdown from '@proton/activation/src/components/ContactsTabImportDropdown/ContactsTabImportDropdown';
import { LedgerHostChip } from '@proton/components/components/ledger/LedgerHostChip';
import { LEDGER_PRODUCT, LedgerMark } from '@proton/components/components/ledger/LedgerLockup';
import { VdAppSwitcher } from '@proton/components/containers/app/vaultdrive/VdAppSwitcher';
import UserDropdown from '@proton/components/containers/heading/UserDropdown';
import DrawerContactModals from '@proton/contacts/drawer/DrawerContactModals';
import DrawerContactView from '@proton/contacts/drawer/DrawerContactView';
import { APPS } from '@proton/shared/lib/constants';

export const VdContactsApp = () => {
    const title = c('vd:Apps').t`Contacts`;
    return (
        <div className="vd-contacts-app flex flex-column flex-nowrap h-full w-full" data-testid="vd-contacts-app">
            <header className="vd-contacts-top flex flex-nowrap items-center shrink-0">
                <Link to="/people" className="vd-contacts-lockup flex items-center" aria-label={`${LEDGER_PRODUCT} ${title}`}>
                    <span className="ledger-lockup" aria-hidden="true">
                        <LedgerMark size={28} />
                        <span className="ledger-wm">
                            <b>{LEDGER_PRODUCT}</b>
                            <span>{title}</span>
                        </span>
                    </span>
                </Link>
                <span className="flex-1" />
                <LedgerHostChip className="vd-contacts-host" />
                <VdAppSwitcher />
                <UserDropdown app={APPS.PROTONDRIVE} />
            </header>
            <main className="vd-contacts-main flex-1 flex flex-column flex-nowrap overflow-hidden">
                <div className="vd-contacts-head shrink-0">
                    <h1 className="ledger-page-title">{title}</h1>
                    <p className="vd-contacts-lead">
                        {c('vd:Contacts')
                            .t`Everyone in your organization is listed here, with the contacts you add. Your own contacts' details are encrypted on this device; the server reads only names and addresses, to list and search them.`}
                    </p>
                </div>
                <div className="vd-contacts-panel flex flex-column flex-nowrap flex-1 w-full">
                    <DrawerContactView importDropdown={<ContactsTabImportDropdown />} />
                </div>
            </main>
            <DrawerContactModals />
        </div>
    );
};

export default VdContactsApp;
