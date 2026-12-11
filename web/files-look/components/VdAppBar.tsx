// vaultdrive: Nextcloud's app bar across the top of Drive: the apps on the left (Dashboard, Files,
// Activity, Conversations, Calendar, Contacts, Photos, Shared), search on the right. The account menu stays where Proton puts it.
// Outline icons, each with its name.
import { useEffect, useState } from 'react';
import { NavLink, useLocation } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { Tooltip } from '@proton/atoms/Tooltip/Tooltip';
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
import { DRAWER_NATIVE_APPS } from '@proton/shared/lib/drawer/interfaces';
import clsx from '@proton/utils/clsx';

type Icon = typeof IcImage;

const AppLink = ({
    to,
    title,
    icon: Icon,
    active,
    badge,
}: {
    to: string;
    title: string;
    icon: Icon;
    active?: boolean;
    badge?: number;
}) => (
    <Tooltip title={title} originalPlacement="bottom">
        <NavLink
            to={to}
            className={({ isActive }) => clsx('vd-appbar-item relative', (active ?? isActive) && 'is-active')}
        >
            <Icon size={5} />
            <span className="vd-appbar-label">{title}</span>
            {badge ? (
                <span className={clsx('vd-appbar-badge', badge < 0 && 'is-dot')} aria-label={c('vd:Chat').t`Unread`}>
                    {badge < 0 ? '' : badge > 99 ? '99+' : badge}
                </span>
            ) : null}
        </NavLink>
    </Tooltip>
);

/** Rooms with unread messages, from the chat frame (web/chat/ChatContainer.tsx). */
const useChatUnread = () => {
    const [count, setCount] = useState<number>(() => (window as any).vdChatUnread || 0);
    useEffect(() => {
        const on = (e: Event) => setCount(Number((e as CustomEvent).detail) || 0);
        window.addEventListener('vd-chat-unread', on);
        return () => window.removeEventListener('vd-chat-unread', on);
    }, []);
    return count;
};

export const VdAppBar = () => {
    const { toggleDrawerApp } = useDrawer();
    const unread = useChatUnread();
    const { pathname } = useLocation();
    // My files: the root opens the Dashboard (web/scripts/dashboard.mjs).
    const { defaultShareRoot } = useActiveShare();
    const filesHome = `/${defaultShareRoot.shareId}/folder/${defaultShareRoot.linkId}`;
    // Files is every page that is not one of the other apps.
    const inOtherApp = /\/(dashboard|activity|chat|cal|photos|shared-urls)(\/|$)/.test(pathname);
    const files = c('vd:Files').t`Files`;
    const contacts = c('Title').t`Contacts`;
    const search = c('Action').t`Search`;
    return (
        <nav className="vd-appbar flex flex-nowrap items-center w-full" aria-label={c('vd:Files').t`Apps`}>
            <AppLink to="/dashboard" title={c('vd:Dashboard').t`Dashboard`} icon={IcGrid2} active={/\/dashboard(\/|$)/.test(pathname)} />
            <AppLink to={filesHome} title={files} icon={IcFolder} active={!inOtherApp} />
            <AppLink to="/activity" title={c('vd:Activity').t`Activity`} icon={IcBolt} active={/\/activity(\/|$)/.test(pathname)} />
            <AppLink to="/chat" title={c('vd:Chat').t`Conversations`} icon={IcSpeechBubble} active={/\/chat(\/|$)/.test(pathname)} badge={unread} />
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
export const VdChatLink = () => {
    const { pathname } = useLocation();
    const unread = useChatUnread();
    return <AppLink badge={unread} to="/chat" title={c('vd:Chat').t`Conversations`} icon={IcSpeechBubble} active={/\/chat(\/|$)/.test(pathname)} />;
};
