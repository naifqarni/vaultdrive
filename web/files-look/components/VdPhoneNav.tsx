// vaultdrive: Drive's phone layout (v7), the way the Google Drive and Proton Drive mobile apps are
// laid out: a top bar with the menu, the section's title, the app switcher and the account; the
// search field under it; bottom tabs (Files, Recent, Shared, Photos); and a round + button above
// the tabs that opens the same New menu as the sidebar (upload file or folder, new folder, new
// document). Mounted only below Proton's small breakpoint (680px); wider screens keep the sidebar.
// The look is files-look-phone.scss. Nothing here touches data: links, and Proton's own menu.
import type { ReactNode } from 'react';
import { NavLink, useLocation } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import UserDropdown from '@proton/components/containers/heading/UserDropdown';
import useActiveBreakpoint from '@proton/components/hooks/useActiveBreakpoint';
import { IcClock } from '@proton/icons/icons/IcClock';
import { IcFolder } from '@proton/icons/icons/IcFolder';
import { IcImage } from '@proton/icons/icons/IcImage';
import { IcUsers } from '@proton/icons/icons/IcUsers';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import { ActionMenuButton } from '../sections/sidebar/ActionMenu/ActionMenuButton';
import { VdHostChip } from './VdHostChip';

type Section =
    | 'files'
    | 'recent'
    | 'shared'
    | 'photos'
    | 'starred'
    | 'trash'
    | 'devices'
    | 'search'
    | 'activity'
    | 'shared-drives'
    | 'other';

/** The section a path belongs to. Paths may carry Proton's /u/<n> session prefix. */
export const vdPhoneSection = (pathname: string): Section => {
    const path = pathname.replace(/^\/u\/\d+/, '');
    if (/^\/recent(\/|$)/.test(path)) {
        return 'recent';
    }
    if (/^\/(shared-with-me|shared-urls)(\/|$)/.test(path)) {
        return 'shared';
    }
    if (/^\/photos(\/|$)/.test(path)) {
        return 'photos';
    }
    if (/^\/(favorites|starred)(\/|$)/.test(path)) {
        return 'starred';
    }
    if (/^\/trash(\/|$)/.test(path)) {
        return 'trash';
    }
    if (/^\/devices(\/|$)/.test(path)) {
        return 'devices';
    }
    if (/^\/search(\/|$)/.test(path)) {
        return 'search';
    }
    // Our own pages (web/scripts/activity.mjs, shared-drives.mjs).
    if (/^\/activity(\/|$)/.test(path)) {
        return 'activity';
    }
    if (/^\/shared-drives(\/|$)/.test(path)) {
        return 'shared-drives';
    }
    // A folder or file: /<shareId>/folder/<linkId>, /<shareId>/file/<linkId>, /<volumeId>/<linkId>.
    if (/^\/[^/]+\/(folder|file)\/[^/]+/.test(path) || /^\/[^/]+\/[^/]+\/?$/.test(path)) {
        return 'files';
    }
    return 'other';
};

const sectionTitle = (section: Section) => {
    switch (section) {
        case 'recent':
            return c('vd:Files').t`Recent`;
        case 'shared':
            return c('Link').t`Shared`;
        case 'photos':
            return c('Link').t`Photos`;
        case 'starred':
            return c('vd:Files').t`Starred`;
        case 'trash':
            return c('Link').t`Trash`;
        case 'devices':
            return c('Title').t`Computers`;
        case 'search':
            return c('Title').t`Search results`;
        case 'activity':
            return c('vd:Activity').t`Activity`;
        case 'shared-drives':
            return c('vd:SharedDrives').t`Shared drives`;
        default:
            return c('Title').t`My files`;
    }
};

/** The phone top bar, in the header's action area: title, app switcher, account; search below,
 * then the server's host and the upload state (VdHostChip). */
export const VdPhoneHeader = ({ search, switcher }: { search?: ReactNode; switcher?: ReactNode }) => {
    const { pathname } = useLocation();
    return (
        <div className="vd-phone-header" data-testid="vd-phone-header">
            <h1 className="vd-phone-title text-ellipsis">{sectionTitle(vdPhoneSection(pathname))}</h1>
            {switcher ? <div className="vd-phone-switcher">{switcher}</div> : null}
            <div className="vd-phone-account">
                <UserDropdown app={APPS.PROTONDRIVE} />
            </div>
            {search ? <div className="vd-phone-search">{search}</div> : null}
            <div className="vd-phone-host">
                <VdHostChip className="vd-host-chip--plain" />
            </div>
        </div>
    );
};

const Tab = ({ to, label, icon: Icon, active }: { to: string; label: string; icon: typeof IcFolder; active: boolean }) => (
    <NavLink
        to={to}
        className={clsx('vd-phone-tab', active && 'is-active')}
        aria-current={active ? 'page' : undefined}
        data-testid="vd-phone-tab"
    >
        <span className="vd-phone-tab-pill">
            <Icon size={5} />
        </span>
        <span className="vd-phone-tab-label">{label}</span>
    </NavLink>
);

/** Bottom tabs and the + button. Renders nothing above the small breakpoint. */
export const VdPhoneNav = ({ newDisabled }: { newDisabled?: boolean }) => {
    const { viewportWidth } = useActiveBreakpoint();
    const { pathname } = useLocation();
    const { defaultShareRoot } = useActiveShare();
    if (!viewportWidth['<=small']) {
        return null;
    }
    const section = vdPhoneSection(pathname);
    const filesHome = defaultShareRoot ? `/${defaultShareRoot.shareId}/folder/${defaultShareRoot.linkId}` : '/';
    // Photos has its own upload button; elsewhere new items go to the folder on screen (My files
    // root outside a folder), as the sidebar's New does.
    const showNew = section !== 'photos' && section !== 'trash' && section !== 'devices';
    return (
        <>
            {showNew && (
                <div className="vd-phone-fab" data-testid="vd-phone-new">
                    <ActionMenuButton collapsed disabled={newDisabled} />
                </div>
            )}
            <nav className="vd-phone-tabs" aria-label={c('vd:Files').t`Sections`}>
                <Tab to={filesHome} label={c('vd:Files').t`Files`} icon={IcFolder} active={section === 'files'} />
                <Tab to="/recent" label={c('vd:Files').t`Recent`} icon={IcClock} active={section === 'recent'} />
                <Tab to="/shared-urls" label={c('Link').t`Shared`} icon={IcUsers} active={section === 'shared'} />
                <Tab to="/photos" label={c('Link').t`Photos`} icon={IcImage} active={section === 'photos'} />
            </nav>
        </>
    );
};
