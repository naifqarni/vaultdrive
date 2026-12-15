// vaultdrive: the sidebar's logo: the FSS mark (a white sheet with its folded corner in the accent,
// on an ink tile, as drawn by e2e/scripts/brand.mjs), and the app's name beside it.
import { Link } from 'react-router-dom-v5-compat';

import { useConfig } from '@proton/app-context/useConfig';
import { getAppName } from '@proton/shared/lib/apps/helper';

export const VdLogo = ({ collapsed }: { collapsed: boolean }) => {
    const { APP_NAME } = useConfig();
    return (
        <Link to="/" className="vd-logo flex items-center flex-nowrap w-full" data-testid="main-logo">
            <svg viewBox="0 0 36 36" width={collapsed ? 32 : 36} height={collapsed ? 32 : 36} className="shrink-0" aria-hidden="true">
                <rect x="1" y="1" width="34" height="34" rx="9" fill="#121417" />
                <path d="M12.1 7H20.5L26 12.5V27.4a1.6 1.6 0 0 1-1.6 1.6H12.1a1.6 1.6 0 0 1-1.6-1.6V8.6a1.6 1.6 0 0 1 1.6-1.6z" fill="#fff" />
                <path d="M20.5 7V11.3a1.2 1.2 0 0 0 1.2 1.2H26z" fill="#2F64D6" />
            </svg>
            <span className={collapsed ? 'sr-only' : 'vd-logo-name text-ellipsis'}>{getAppName(APP_NAME)}</span>
        </Link>
    );
};
