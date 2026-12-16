// vaultdrive: Contacts as an app of its own, reached from the app switcher (VdAppSwitcher.tsx).
// Proton has contacts only as a side panel inside its apps; here the same contacts and groups
// (Proton's contact components, end-to-end encrypted as before) fill a page with its own top bar
// and no Drive around it. It is served by the Drive app at /people (/contacts is the API's path)
// so that it needs no other build or host. web/scripts/app-switcher.mjs places it.
import { c } from 'ttag';

import ContactsTabImportDropdown from '@proton/activation/src/components/ContactsTabImportDropdown/ContactsTabImportDropdown';
import { VdAppIcon } from '@proton/components/containers/app/vaultdrive/VdAppIcon';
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
                <VdAppIcon app="contacts" size={32} />
                <h1 className="vd-contacts-title">{title}</h1>
                <span className="flex-1" />
                <VdAppSwitcher />
                <UserDropdown app={APPS.PROTONDRIVE} />
            </header>
            <main className="vd-contacts-main flex-1 flex flex-nowrap justify-center overflow-hidden">
                <div className="vd-contacts-panel flex flex-column flex-nowrap h-full w-full">
                    <DrawerContactView importDropdown={<ContactsTabImportDropdown />} />
                </div>
            </main>
            <DrawerContactModals />
        </div>
    );
};

export default VdContactsApp;
