// vaultdrive: the app icons of the app switcher (web/apps/VdAppSwitcher.tsx). One system for every
// app, like the FSS mark: an ink tile, a white glyph and one accent detail. Drawn here so they need
// no image files and follow the text direction and theme (the tile edge shows on dark themes).
import type { ReactNode } from 'react';

export type VdApp = 'drive' | 'docs' | 'chat' | 'calendar' | 'contacts';

const ACCENT = '#2F64D6';
const INK = '#121417';
const SHEET = 'M12.1 7H20.5L26 12.5V27.4a1.6 1.6 0 0 1-1.6 1.6H12.1a1.6 1.6 0 0 1-1.6-1.6V8.6a1.6 1.6 0 0 1 1.6-1.6z';
const FOLD = 'M20.5 7V11.3a1.2 1.2 0 0 0 1.2 1.2H26z';

const sheet = (
    <>
        <path d={SHEET} fill="#fff" />
        <path d={FOLD} fill={ACCENT} />
    </>
);

const GLYPHS: Record<VdApp, ReactNode> = {
    drive: sheet,
    docs: (
        <>
            {sheet}
            <rect x="13.3" y="16" width="9.4" height="1.7" rx=".85" fill={INK} />
            <rect x="13.3" y="19.6" width="9.4" height="1.7" rx=".85" fill={INK} />
            <rect x="13.3" y="23.2" width="5.8" height="1.7" rx=".85" fill={INK} />
        </>
    ),
    chat: (
        <>
            <path
                d="M18 8.5c-5.6 0-9.7 3.8-9.7 8.5 0 2.5 1.2 4.8 3.1 6.3l-.8 4.7 4.9-2.3c.8.2 1.6.3 2.5.3 5.6 0 9.7-3.8 9.7-8.5S23.6 8.5 18 8.5z"
                fill="#fff"
            />
            <circle cx="13.9" cy="17" r="1.5" fill={ACCENT} />
            <circle cx="18" cy="17" r="1.5" fill={ACCENT} />
            <circle cx="22.1" cy="17" r="1.5" fill={ACCENT} />
        </>
    ),
    calendar: (
        <>
            <rect x="8.5" y="10" width="19" height="17.5" rx="2.6" fill="#fff" />
            <path d="M11.1 10h13.8a2.6 2.6 0 0 1 2.6 2.6V15h-19v-2.4A2.6 2.6 0 0 1 11.1 10z" fill={ACCENT} />
            <rect x="12.4" y="7.6" width="2" height="4.6" rx="1" fill="#fff" />
            <rect x="21.6" y="7.6" width="2" height="4.6" rx="1" fill="#fff" />
            {[
                [11.6, 17.6],
                [15.9, 17.6],
                [20.2, 17.6],
                [11.6, 21.8],
                [15.9, 21.8],
            ].map(([x, y]) => (
                <rect key={`${x}-${y}`} x={x} y={y} width="2.6" height="2.6" rx=".6" fill={INK} />
            ))}
            <rect x="20.2" y="21.8" width="2.6" height="2.6" rx=".6" fill={ACCENT} />
        </>
    ),
    contacts: (
        <>
            <rect x="7.5" y="10" width="21" height="16" rx="2.6" fill="#fff" />
            <circle cx="14" cy="16" r="2.6" fill={INK} />
            <path d="M9.8 23.4c0-2.4 1.9-4 4.2-4s4.2 1.6 4.2 4z" fill={INK} />
            <rect x="20" y="14.8" width="5.6" height="1.7" rx=".85" fill={ACCENT} />
            <rect x="20" y="18.6" width="4" height="1.7" rx=".85" fill={ACCENT} />
        </>
    ),
};

export const VdAppIcon = ({ app, size = 48, className }: { app: VdApp; size?: number; className?: string }) => (
    <svg viewBox="0 0 36 36" width={size} height={size} className={className} aria-hidden="true" focusable="false">
        <rect x="1" y="1" width="34" height="34" rx="9" fill={INK} className="vd-app-icon-tile" />
        {GLYPHS[app]}
    </svg>
);
