/**
 * Loads the interface language for a page of the Account app's standalone routes
 * (web/scripts/session-limit.mjs). Those render outside AccountPublicApp, which is what loads the
 * language on the other public pages, so a "Session limit reached" page reached from another app
 * (Drive sends the browser to /authorize, which ends there) was always in English. It picks the
 * language the same way, from the address's prefix, ?language=, the Locale cookie or the browser.
 */
import { Fragment, type ReactNode, useEffect, useState } from 'react';

import { getLocaleCodePublicApp, loadLocalesPublicApp } from '@proton/account/bootstrap';
import { localeCode as currentLocale } from '@proton/shared/lib/i18n';

import locales from '../../locales';
import { stripLocaleTagPrefix } from '../localePrefix';

const VdPublicLocale = ({ children }: { children: ReactNode }) => {
    const [loaded, setLoaded] = useState(0);
    useEffect(() => {
        const wanted = getLocaleCodePublicApp({
            locales,
            searchParams: new URLSearchParams(window.location.search),
            pathLocale: stripLocaleTagPrefix(window.location.pathname).fullLocale,
        });
        if (wanted.localeCode === currentLocale) {
            return;
        }
        loadLocalesPublicApp({ ...wanted, locales })
            .then(() => setLoaded((n) => n + 1))
            .catch(() => undefined);
    }, []);
    // A new key once the language is in: the page's texts are read when it renders.
    return <Fragment key={loaded}>{children}</Fragment>;
};

export default VdPublicLocale;
