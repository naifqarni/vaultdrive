// vaultdrive: Nextcloud's app bar across the top of Drive: the apps on the left (Dashboard, Files,
// Activity, Conversations, Calendar, Contacts, Photos, Shared), search on the right. The account menu stays where Proton puts it.
// Outline icons, each with its name. Conversations is its own app (deploy/chat): its entry opens it
// in a new tab, and is left out when the server has no chat address.
import { NavLink, useLocation } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { Tooltip } from '@proton/atoms/Tooltip/Tooltip';
import { useApi } from '@proton/app-context/useApi';
import useDrawer from '@proton/components/hooks/drawer/useDrawer';
import { IcBolt } from '@proton/icons/icons/IcBolt';
import { IcCalendarGrid } from '@proton/icons/icons/IcCalendarGrid';
import { IcGrid2 } from '@proton/icons/icons/IcGrid2';
import { IcCardIdentity } from '@proton/icons/icons/IcCardIdentity';
import { IcFolder } from '@proton/icons/icons/IcFolder';
import { IcImage } from '@proton/icons/icons/IcImage';
import { IcLink } from '@proton/icons/icons/IcLink';
import { IcMagnifier } from '@proton/icons/icons/IcMagnifier';
import { IcSpeechBubble } from '@proton/icons/icons/IcSpeechBubble';
import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import { useChatOrigin } from '../containers/chatLink';
import { DRAWER_NATIVE_APPS } from '@proton/shared/lib/drawer/interfaces';
import clsx from '@proton/utils/clsx';

type Icon = typeof IcImage;

const AppLink = ({
    to,
    title,
    icon: Icon,
    active,
}: {
    to: string;
    title: string;
    icon: Icon;
    active?: boolean;
}) => (
    <Tooltip title={title} originalPlacement="bottom">
        <NavLink
            to={to}
            className={({ isActive }) => clsx('vd-appbar-item relative', (active ?? isActive) && 'is-active')}
        >
            <Icon size={5} />
            <span className="vd-appbar-label">{title}</span>
        </NavLink>
    </Tooltip>
);

/** Conversations, its own app: a link out (a new tab), none when chat is not set up. */
const ChatAppLink = () => {
    const origin = useChatOrigin(useApi());
    const title = c('vd:Chat').t`Conversations`;
    if (!origin) {
        return null;
    }
    return (
        <Tooltip title={title} originalPlacement="bottom">
            <a href={`${origin}/`} target="_blank" rel="noopener noreferrer" className="vd-appbar-item relative" data-testid="vd-chat-app-link">
                <IcSpeechBubble size={5} />
                <span className="vd-appbar-label">{title}</span>
            </a>
        </Tooltip>
    );
};

export const VdAppBar = () => {
    const { toggleDrawerApp } = useDrawer();
    const { pathname } = useLocation();
    // My files: the root opens the Dashboard (web/scripts/dashboard.mjs).
    const { defaultShareRoot } = useActiveShare();
    const filesHome = `/${defaultShareRoot.shareId}/folder/${defaultShareRoot.linkId}`;
    // Files is every page that is not one of the other apps.
    const inOtherApp = /\/(dashboard|activity|cal|photos|shared-urls)(\/|$)/.test(pathname);
    const files = c('vd:Files').t`Files`;
    const contacts = c('Title').t`Contacts`;
    const search = c('Action').t`Search`;
    return (
        <nav className="vd-appbar flex flex-nowrap items-center w-full" aria-label={c('vd:Files').t`Apps`}>
            <AppLink to="/dashboard" title={c('vd:Dashboard').t`Dashboard`} icon={IcGrid2} active={/\/dashboard(\/|$)/.test(pathname)} />
            <AppLink to={filesHome} title={files} icon={IcFolder} active={!inOtherApp} />
            <AppLink to="/activity" title={c('vd:Activity').t`Activity`} icon={IcBolt} active={/\/activity(\/|$)/.test(pathname)} />
            <ChatAppLink />
            <AppLink to="/cal" title={c('vd:Calendar').t`Calendar`} icon={IcCalendarGrid} active={/\/cal(\/|$)/.test(pathname)} />
            <Tooltip title={contacts} originalPlacement="bottom">
                <button
                    type="button"
                    className="vd-appbar-item"
                    onClick={() => toggleDrawerApp({ app: DRAWER_NATIVE_APPS.CONTACTS })()}
                >
                    <IcCardIdentity size={5} />
                    <span className="vd-appbar-label">{contacts}</span>
                </button>
            </Tooltip>
            <AppLink to="/photos" title={c('Link').t`Photos`} icon={IcImage} active={/\/photos(\/|$)/.test(pathname)} />
            <AppLink to="/shared-urls" title={c('Link').t`Shared`} icon={IcLink} active={/\/shared-urls(\/|$)/.test(pathname)} />
            <span className="flex-1" />
            <Tooltip title={search} originalPlacement="bottom">
                <button
                    type="button"
                    className="vd-appbar-item"
                    onClick={() => document.querySelector<HTMLInputElement>('.vd-sidebar-search input')?.focus()}
                >
                    <IcMagnifier size={5} />
                    <span className="sr-only">{search}</span>
                </button>
            </Tooltip>
        </nav>
    );
};

/** Chat on phones, beside the search field (the app bar is for wider screens). */
export const VdChatLink = ChatAppLink;
