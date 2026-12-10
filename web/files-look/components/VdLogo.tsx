// vaultdrive: the sidebar's logo, Nextcloud style: one centred mark, a folder with a share graph.
import { Link } from 'react-router-dom-v5-compat';

import { useConfig } from '@proton/app-context/useConfig';
import { getAppName } from '@proton/shared/lib/apps/helper';

export const VdLogo = ({ collapsed }: { collapsed: boolean }) => {
    const { APP_NAME } = useConfig();
    return (
        <Link to="/" className="vd-logo flex items-center justify-center w-full" data-testid="main-logo">
            <svg viewBox="0 0 48 48" width={collapsed ? 32 : 44} height={collapsed ? 32 : 44} aria-hidden="true">
                <defs>
                    <linearGradient id="vd-logo-gradient" x1="0" y1="0" x2="1" y2="1">
                        <stop offset="0" stopColor="#34d399" />
                        <stop offset="1" stopColor="#0b7d5e" />
                    </linearGradient>
                </defs>
                <path
                    d="M4 13a4 4 0 0 1 4-4h10l4 4h18a4 4 0 0 1 4 4v18a4 4 0 0 1-4 4H8a4 4 0 0 1-4-4z"
                    fill="url(#vd-logo-gradient)"
                />
                <g stroke="#fff" strokeWidth="2.4" fill="#fff">
                    <path d="M19 26l10-5M19 26l10 5" />
                    <circle cx="18" cy="26" r="3" />
                    <circle cx="30" cy="20.5" r="3" />
                    <circle cx="30" cy="31.5" r="3" />
                </g>
            </svg>
            <span className="sr-only">{getAppName(APP_NAME)}</span>
        </Link>
    );
};
