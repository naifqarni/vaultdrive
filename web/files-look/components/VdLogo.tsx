// vaultdrive: the logo at the start of the top bar: the FSS mark (a white sheet with its folded
// corner in the accent, on an ink tile, as drawn by e2e/scripts/brand.mjs) and the app's name,
// the product name strong and the app's own name quieter ("FSS Drive").
import { Link } from 'react-router-dom-v5-compat';

import { c } from 'ttag';

import { useConfig } from '@proton/app-context/useConfig';
import { getAppName } from '@proton/shared/lib/apps/helper';

export const VdLogo = ({ collapsed }: { collapsed: boolean }) => {
    const { APP_NAME } = useConfig();
    const name = getAppName(APP_NAME);
    // "Proton Drive" or a brand's bare name ("FSS"): the product, then "Drive".
    const drive = c('Title').t`Drive`;
    const product = name.endsWith(' Drive') ? name.slice(0, -' Drive'.length) : name;
    const app = product === name && name.endsWith('Drive') ? '' : drive;
    return (
        // Named by its visible text (WCAG 2.5.3 Label in Name); the hidden space keeps "FSS Drive"
        // two words for screen readers, and the name stays when the sidebar is collapsed.
        <Link to="/" className="vd-logo flex items-center flex-nowrap w-full" data-testid="main-logo" aria-label={collapsed ? (app ? `${product} ${app}` : product) : undefined}>
            <svg viewBox="0 0 36 36" width={30} height={30} className="vd-logo-mark shrink-0" aria-hidden="true">
                <rect x="1" y="1" width="34" height="34" rx="9" fill="#121417" className="vd-logo-tile" />
                <path d="M12.1 7H20.5L26 12.5V27.4a1.6 1.6 0 0 1-1.6 1.6H12.1a1.6 1.6 0 0 1-1.6-1.6V8.6a1.6 1.6 0 0 1 1.6-1.6z" fill="#fff" />
                <path d="M20.5 7V11.3a1.2 1.2 0 0 0 1.2 1.2H26z" fill="#2F64D6" />
            </svg>
            {!collapsed && (
                <span className="vd-logo-name text-ellipsis">
                    <span className="vd-logo-product">{product}</span>
                    {app && <span className="sr-only"> </span>}
                    {app && <span className="vd-logo-app">{app}</span>}
                </span>
            )}
        </Link>
    );
};
