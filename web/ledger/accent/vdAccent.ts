// vaultdrive: the accent colour a signed-in person picks in Settings > Appearance (VdAccentSection).
// Graphite is the brand and the default (naif, 2026-12-28); Teal is the base palette in ledger-themes.css and the others are defined once, in web/ledger/ledger-accents.css, and each theme
// file carries them as :root[data-fss-accent="<id>"] blocks (web/scripts/ledger.mjs, section 12).
//
// The choice is a cookie on the parent domain, set like Proton's theme cookie, so it follows the
// person across the apps' hosts in this browser. It is not saved on the server (yet): another
// browser starts with Graphite. Only the signed-in apps apply it (StandardPrivateApp); the signed-out
// pages (sign-in, sign-up, Drive's public links) always show the brand, whatever the cookie says.
import { getCookie, setCookie } from '@proton/shared/lib/helpers/cookies';
import { getSecondLevelDomain } from '@proton/shared/lib/helpers/url';

export const VD_ACCENTS = ['teal', 'graphite', 'plum', 'clay', 'rose'] as const;
export type VdAccent = (typeof VD_ACCENTS)[number];

/** The FSS brand colour: every signed-out page, the operator panel, the landing page and the emails. */
export const VD_BRAND_ACCENT: VdAccent = 'graphite';

/** The accent of anyone who has not picked one. A stored choice, Teal included, is always kept. */
export const VD_DEFAULT_ACCENT: VdAccent = VD_BRAND_ACCENT;

const COOKIE = 'fss-accent';

const isAccent = (value: unknown): value is VdAccent => (VD_ACCENTS as readonly unknown[]).includes(value);

export const getStoredAccent = (): VdAccent => {
    try {
        const value = getCookie(COOKIE);
        return isAccent(value) ? value : VD_DEFAULT_ACCENT;
    } catch {
        return VD_DEFAULT_ACCENT;
    }
};

export const applyAccent = (accent: VdAccent) => {
    const root = document.documentElement;
    if (accent === 'teal') {
        delete root.dataset.fssAccent;
    } else {
        root.dataset.fssAccent = accent;
    }
};

/** The signed-out pages: the brand, never the person's own choice. */
export const applyBrandAccent = () => {
    if (typeof document !== 'undefined') {
        applyAccent(VD_BRAND_ACCENT);
    }
};

export const applyStoredAccent = () => {
    if (typeof document !== 'undefined') {
        applyAccent(getStoredAccent());
    }
};

export const setStoredAccent = (accent: VdAccent) => {
    if (!isAccent(accent)) {
        return;
    }
    setCookie({
        cookieName: COOKIE,
        cookieValue: accent,
        cookieDomain: getSecondLevelDomain(window.location.hostname),
        path: '/',
        expirationDate: new Date(Date.now() + 365 * 24 * 60 * 60 * 1000).toUTCString(),
        secure: window.location.protocol === 'https:',
    });
    applyAccent(accent);
};
