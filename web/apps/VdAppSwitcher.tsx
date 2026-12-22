// vaultdrive: the app switcher, the 9-dot button in the top bar of every app (Drive, Docs,
// Calendar, account settings), the way Google Workspace and Proton move between their apps.
// Chat, Calendar, Docs and Contacts are separate apps on the same account; this is the way between
// them. The current app opens in the same tab, the others in a new one, as in Proton's own
// switcher, which this replaces (web/scripts/app-switcher.mjs).
//
// Every address comes from the app's own host (getAppHref: drive.<domain>, calendar.<domain>)
// or from the server's configuration (chat, GET /chat/v1/config), never from anything a page or
// a link supplies. Docs is the office suite's home, a page of the Drive app (/docs), so it is
// always there. Calendar is listed only when the server says it has it (GET /core/v4/users/apps,
// as for Proton's switcher), so a server without it never links to a host next to its own that
// may belong to someone else.
import { c } from 'ttag';

import { useAvailableApps } from '@proton/account/availableApps/hooks';
import { useUser } from '@proton/account/user/hooks';
import { useApi } from '@proton/app-context/useApi';
import { useConfig } from '@proton/app-context/useConfig';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

import SimpleDropdown from '../../../components/dropdown/SimpleDropdown';
import useAuthentication from '../../../hooks/useAuthentication';
import type { VdApp } from './VdAppIcon';
import { VdAppIcon } from './VdAppIcon';
import { useChatOrigin } from './chatLink';

import './VdAppSwitcher.scss';

/** Drive's path of the Contacts app (/contacts itself is the API's). */
export const VD_CONTACTS_PATH = '/people';

const isContactsPath = (pathname: string) => /^(\/u\/\d+)?\/people(\/|$)/.test(pathname);

/** Docs, the office suite's home: a page of the Drive app (web/office/drive/VdDocsApp.tsx). */
export const VD_DOCS_PATH = '/docs';

// The Docs page, and the office editor it opens files in.
const isDocsPath = (pathname: string) => /^(\/u\/\d+)?\/(docs|office)(\/|$)/.test(pathname);

const DOTS = (
    <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false">
        {[5, 12, 19].map((y) => [5, 12, 19].map((x) => <circle key={`${x}-${y}`} cx={x} cy={y} r="1.9" />))}
    </svg>
);

interface Entry {
    app: VdApp;
    title: string;
    href: string;
    current: boolean;
}

/** The current app's own host: the switcher's entries for it stay in this tab. */
const sameOrigin = (href: string) => {
    try {
        return new URL(href, window.location.href).origin === window.location.origin;
    } catch {
        return false;
    }
};

/** The popover's content: built when it opens, so "current" follows the page the person is on. */
const VdAppSwitcherBody = ({ title, chatOrigin }: { title: string; chatOrigin: string }) => {
    const { APP_NAME } = useConfig();
    const authentication = useAuthentication();
    const localID = authentication.getLocalID?.();
    const [user] = useUser();
    const served = useAvailableApps();
    const account = user?.Email || user?.Name || '';

    // The apps use different routers (and Docs a different version), so the path is read from
    // the address bar rather than from a router hook.
    const inDrive = APP_NAME === APPS.PROTONDRIVE;
    const inContacts = inDrive && isContactsPath(window.location.pathname);
    const inDocs = inDrive && isDocsPath(window.location.pathname);
    // A page of this app is linked on this very host (Drive may be served on a host of its own,
    // such as localhost or an organization's domain, not only at drive.<domain>).
    const driveHref = (path: string) =>
        inDrive
            ? `${window.location.origin}${localID !== undefined ? `/u/${localID}` : ''}${path}`
            : getAppHref(path, APPS.PROTONDRIVE, localID);
    const entries = [
        {
            app: 'drive',
            title: c('vd:Apps').t`Drive`,
            href: driveHref('/'),
            current: inDrive && !inContacts && !inDocs,
        },
        {
            app: 'docs',
            title: c('vd:Apps').t`Docs`,
            href: driveHref(VD_DOCS_PATH),
            current: inDocs,
        },
        ...(chatOrigin
            ? [{ app: 'chat' as const, title: c('vd:Apps').t`Chat`, href: `${chatOrigin}/`, current: false }]
            : []),
        served.includes(APPS.PROTONCALENDAR) && {
            app: 'calendar',
            title: c('vd:Apps').t`Calendar`,
            href: getAppHref('/', APPS.PROTONCALENDAR, localID),
            current: APP_NAME === APPS.PROTONCALENDAR,
        },
        {
            app: 'contacts',
            title: c('vd:Apps').t`Contacts`,
            href: driveHref(VD_CONTACTS_PATH),
            current: inContacts,
        },
    ].filter((e): e is Entry => !!e);

    return (
        <div className="vd-switcher-body">
            <h2 className="vd-switcher-title">{title}</h2>
            <ul className="vd-switcher-apps unstyled m-0">
                {entries.map(({ app, title, href, current }) => {
                    const here = sameOrigin(href);
                    return (
                        <li key={app}>
                            <a
                                href={href}
                                className={clsx('vd-switcher-app', current && 'is-current')}
                                aria-current={current ? 'page' : undefined}
                                data-testid={`vd-app-switcher-${app}`}
                                target={here ? '_self' : '_blank'}
                                rel={here ? undefined : 'noopener noreferrer'}
                            >
                                <VdAppIcon app={app} className="vd-app-icon" />
                                <span>{title}</span>
                            </a>
                        </li>
                    );
                })}
            </ul>
            <div className="vd-switcher-foot">
                <span className="text-ellipsis" title={account}>
                    {account}
                </span>
                <a
                    href={getAppHref('/', APPS.PROTONACCOUNT, localID)}
                    target={APP_NAME === APPS.PROTONACCOUNT ? '_self' : '_blank'}
                    rel="noopener noreferrer"
                    data-testid="vd-app-switcher-account"
                >
                    {c('vd:Apps').t`Manage account`}
                </a>
            </div>
        </div>
    );
};

export const VdAppSwitcher = ({ className }: { className?: string }) => {
    // Asked once per page load (chatLink.ts); the Chat entry is left out when chat is not set up.
    const chatOrigin = useChatOrigin(useApi());
    const title = c('vd:Apps').t`Apps`;

    return (
        <SimpleDropdown
            as="button"
            type="button"
            hasCaret={false}
            content={DOTS}
            className={clsx('vd-switcher-button apps-dropdown-button shrink-0', className)}
            dropdownClassName="vd-switcher"
            originalPlacement="bottom-end"
            title={title}
            aria-label={title}
            data-testid="vd-app-switcher"
        >
            <VdAppSwitcherBody title={title} chatOrigin={chatOrigin} />
        </SimpleDropdown>
    );
};

export default VdAppSwitcher;
