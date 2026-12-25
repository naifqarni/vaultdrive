// vaultdrive: Contacts as an app of its own, reached from the app switcher (VdAppSwitcher.tsx).
// Proton has contacts only as a side panel inside its apps; here the same contacts, groups and teams
// (Proton's contact components, end-to-end encrypted as before) fill the Ledger frame's sheet
// (VdAppFrame.tsx: the top bar, then the page title on the ink rule), with no Drive around it. It
// is served by the Drive app at /people (/contacts is the API's path) so that it needs no other
// build or host. web/scripts/app-switcher.mjs places it.
import { c } from 'ttag';

import ContactsTabImportDropdown from '@proton/activation/src/components/ContactsTabImportDropdown/ContactsTabImportDropdown';
import { VdAppFrame, VdPageHead } from '@proton/components/containers/app/vaultdrive/VdAppFrame';
import DrawerContactModals from '@proton/contacts/drawer/DrawerContactModals';
import DrawerContactView from '@proton/contacts/drawer/DrawerContactView';

export const VdContactsApp = () => {
    const title = c('vd:Apps').t`Contacts`;
    return (
        <VdAppFrame app="contacts" home="/people" className="vd-contacts-app" data-testid="vd-contacts-app">
            <VdPageHead
                title={title}
                sub={
                    <p className="vd-contacts-lead">
                        {c('vd:Contacts')
                            .t`Your contacts' details are encrypted on this device. The server reads only names, email addresses and groups, to list and search them.`}
                    </p>
                }
            />
            <div className="vd-contacts-panel flex flex-column flex-nowrap">
                <DrawerContactView importDropdown={<ContactsTabImportDropdown />} />
            </div>
            <DrawerContactModals />
        </VdAppFrame>
    );
};

export default VdContactsApp;
