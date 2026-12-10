// vaultdrive: the parts of Drive's sidebar laid out as Nextcloud's: the search field at the top,
// and "Deleted files" and "Files settings" at the bottom around the storage meter.
import { c } from 'ttag';

import useDrawer from '@proton/components/hooks/drawer/useDrawer';
import { IcCogWheel } from '@proton/icons/icons/IcCogWheel';
import { IcTrash } from '@proton/icons/icons/IcTrash';
import { DRAWER_NATIVE_APPS } from '@proton/shared/lib/drawer/interfaces';
import clsx from '@proton/utils/clsx';

import { SearchField } from '../sections/search/searchField';
import { DriveSidebarListItem } from '../sections/sidebar/DriveSidebarListItem';
import isSearchFeatureEnabled from '../utils/isSearchFeatureEnabled';

export const VdSidebarSearch = ({ collapsed }: { collapsed: boolean }) => {
    if (collapsed || !isSearchFeatureEnabled()) {
        return null;
    }
    return (
        <div className="vd-sidebar-search">
            <SearchField />
        </div>
    );
};

export const VdDeletedFiles = ({ shareId, collapsed }: { shareId?: string; collapsed: boolean }) => (
    <ul className="unstyled my-0 navigation-list vd-sidebar-bottom">
        <DriveSidebarListItem to="/trash" icon={IcTrash} shareId={shareId} collapsed={collapsed}>
            <span className={clsx('text-ellipsis', collapsed && 'sr-only')}>{c('vd:Files').t`Deleted files`}</span>
        </DriveSidebarListItem>
    </ul>
);

export const VdFilesSettings = ({ collapsed }: { collapsed: boolean }) => {
    const { toggleDrawerApp } = useDrawer();
    return (
        <button
            type="button"
            className="vd-files-settings navigation-link w-full flex items-center flex-nowrap"
            onClick={() => toggleDrawerApp({ app: DRAWER_NATIVE_APPS.QUICK_SETTINGS })()}
            aria-controls="drawer-app-proton-settings"
        >
            <IcCogWheel className="navigation-icon shrink-0" />
            <span className={clsx('text-ellipsis', collapsed && 'sr-only')}>{c('vd:Files').t`Files settings`}</span>
        </button>
    );
};
