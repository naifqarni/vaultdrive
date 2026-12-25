// vaultdrive: FSS parts of the account menu (web/fss-parts/README.md), in every app.
//   - FssOrgIdentity: who you are inside the organization ("Al Noor Holding · Administrator"),
//     where Proton showed the plan name and "Upgrade".
//   - FssAccountMenuLinks: "Take the tour" outside Drive (Drive's own menu has "Take the tour
//     again" from web/scripts/first-use.mjs; this opens Drive with ?tour, which starts it), "Help",
//     the help site on the Drive host (/help/, or /help/ar/ in Arabic), and "Source code" (/source,
//     where the server sends the source of the running release: the AGPL notice). The server has no IT contact field for an organization, so there is no
//     "Contact IT" entry (README: "Contact IT").
// Copied by web/scripts/fss-parts.mjs to packages/components/components/fss.
import { c } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

const isArabic = () => typeof document !== 'undefined' && /^ar\b/i.test(document.documentElement.lang || '');

/** The help site, on the Drive host, in the page's language. */
export const fssHelpHref = () => {
    let base = '/help';
    try {
        base = getAppHref('/help', APPS.PROTONDRIVE);
    } catch {
        // Not on a sibling host (a test page): the same host.
    }
    return `${base}/${isArabic() ? 'ar/' : ''}`;
};

export const FssOrgIdentity = ({ organizationName, className }: { organizationName?: string; className?: string }) => {
    const [user] = useUser();
    if (!organizationName) {
        return null;
    }
    const role = user?.isAdmin ? c('vd:Parts').t`Administrator` : c('vd:Parts').t`Member`;
    return (
        <span className={clsx('fss-org-identity', className)} data-testid="userdropdown:label:org-identity">
            <span className="fss-org-identity-name text-ellipsis" title={organizationName}>
                <bdi>{organizationName}</bdi>
            </span>
            <span className="fss-org-identity-sep" aria-hidden="true">
                ·
            </span>
            <span className="fss-org-identity-role">{role}</span>
        </span>
    );
};

const driveHref = (path: string) => {
    try {
        return getAppHref(path, APPS.PROTONDRIVE);
    } catch {
        return path;
    }
};

export const FssAccountMenuLinks = ({ onClose, app }: { onClose?: () => void; app?: string }) => {
    const inDrive = app === APPS.PROTONDRIVE;
    return (
        <nav className="fss-menu-links" aria-label={c('vd:Parts').t`Help`}>
            {inDrive ? null : (
                <a
                    className="fss-menu-link"
                    href={driveHref('/?tour')}
                    data-testid="userdropdown:link:tour"
                    onClick={() => onClose?.()}
                >
                    {c('vd:Parts').t`Take the tour`}
                </a>
            )}
            <a
                className="fss-menu-link"
                href={fssHelpHref()}
                target="_blank"
                rel="noopener noreferrer"
                data-testid="userdropdown:link:help"
                onClick={() => onClose?.()}
            >
                {c('vd:Parts').t`Help`}
            </a>
            <a
                className="fss-menu-link fss-menu-link-quiet"
                href="/source"
                target="_blank"
                rel="noopener noreferrer"
                data-testid="userdropdown:link:source"
                onClick={() => onClose?.()}
            >
                {c('vd:Parts').t`Source code`}
            </a>
        </nav>
    );
};
