// vaultdrive: FSS parts of the account menu (web/fss-parts/README.md), in every app.
//   - FssOrgIdentity: who you are inside the organization ("Al Noor Holding · Administrator"),
//     where Proton showed the plan name and "Upgrade".
//   - FssAccountMenuLinks: "Guided start" (only when the first-run guide registered its opener,
//     window.__fssOpenGuidedStart) and "Help", the help site on the Drive host (/help/, or /help/ar/
//     in Arabic). The server has no IT contact field for an organization, so there is no
//     "Contact IT" entry (README: "Contact IT").
// Copied by web/scripts/fss-parts.mjs to packages/components/components/fss.
import { c } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

declare global {
    interface Window {
        /** Set by the first-run guide when it can be opened again (web/first-run). */
        __fssOpenGuidedStart?: () => void;
    }
}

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

export const FssAccountMenuLinks = ({ onClose }: { onClose?: () => void }) => {
    const openGuidedStart = typeof window !== 'undefined' ? window.__fssOpenGuidedStart : undefined;
    return (
        <nav className="fss-menu-links" aria-label={c('vd:Parts').t`Help`}>
            {typeof openGuidedStart === 'function' ? (
                <button
                    type="button"
                    className="fss-menu-link"
                    data-testid="userdropdown:button:guided-start"
                    onClick={() => {
                        onClose?.();
                        openGuidedStart();
                    }}
                >
                    {c('vd:Parts').t`Guided start`}
                </button>
            ) : null}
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
        </nav>
    );
};
