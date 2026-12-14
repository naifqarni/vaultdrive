// vaultdrive: the sidebar's logo: the FSS mark (a file with a gold folded corner over a second
// file, as drawn by e2e/scripts/brand.mjs), and the app's name beside it.
import { Link } from 'react-router-dom-v5-compat';

import { useConfig } from '@proton/app-context/useConfig';
import { getAppName } from '@proton/shared/lib/apps/helper';

export const VdLogo = ({ collapsed }: { collapsed: boolean }) => {
    const { APP_NAME } = useConfig();
    return (
        <Link to="/" className="vd-logo flex items-center flex-nowrap w-full" data-testid="main-logo">
            <svg viewBox="0 0 36 36" width={collapsed ? 32 : 36} height={collapsed ? 32 : 36} className="shrink-0" aria-hidden="true">
                <defs>
                    <linearGradient id="vd-logo-gradient" x1="0" y1="0" x2="36" y2="36" gradientUnits="userSpaceOnUse">
                        <stop stopColor="#3E6FE3" />
                        <stop offset="1" stopColor="#16307A" />
                    </linearGradient>
                </defs>
                <rect x="1" y="1" width="34" height="34" rx="9" fill="url(#vd-logo-gradient)" />
                <path d="M1 10a9 9 0 0 1 9-9h16a9 9 0 0 1 9 9v2C24 9 12 9 1 15z" fill="#fff" fillOpacity=".07" />
                <path
                    d="M13.6 7.5a2 2 0 0 1 2-2h8.2a2 2 0 0 1 1.4.6l3.2 3.2a2 2 0 0 1 .6 1.4V23a2 2 0 0 1-2 2h-11.4a2 2 0 0 1-2-2z"
                    fill="#fff"
                    fillOpacity=".35"
                />
                <path d="M6.6 12.5a2 2 0 0 1 2-2h8.6l6.4 6.4V28.5a2 2 0 0 1-2 2H8.6a2 2 0 0 1-2-2z" fill="#fff" />
                <path d="M17.2 10.5v4.4a2 2 0 0 0 2 2h4.4z" fill="#EFB54A" />
                <path d="M10.1 21.6h9.2M10.1 25.6h5.6" stroke="#1C3F9E" strokeWidth="2" strokeLinecap="round" />
            </svg>
            <span className={collapsed ? 'sr-only' : 'vd-logo-name text-ellipsis'}>{getAppName(APP_NAME)}</span>
        </Link>
    );
};
