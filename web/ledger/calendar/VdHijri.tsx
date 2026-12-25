// vaultdrive: the Hijri date (Ledger, decision 24) as an optional second date in Calendar, in the
// Umm al-Qura calendar, Saudi Arabia's official one. The dates come from the browser's Intl
// (islamic-umalqura); none is typed or computed here. Shown under each day of the week and day
// views when the person turns it on in the sidebar. The choice is the Calendar setting DisplayHijri
// (PUT calendar/v1/user-settings, internal/server/calendar_core.go), so it follows them to every
// browser. Copied by web/scripts/ledger.mjs to Calendar's vaultdrive/.
import { useSyncExternalStore } from 'react';

import { c } from 'ttag';

import { useCalendarUserSettings } from '@proton/calendar/calendarUserSettings/hooks';
import { useApi } from '@proton/app-context/useApi';
import { dateLocale } from '@proton/shared/lib/i18n';

// The choice made in this tab, before the next settings refresh brings it back from the server.
let chosen: boolean | undefined;
const listeners = new Set<() => void>();
const subscribe = (fn: () => void) => {
    listeners.add(fn);
    return () => listeners.delete(fn);
};
const setChosen = (on: boolean) => {
    chosen = on;
    listeners.forEach((fn) => fn());
};

export const useVdHijri = (): boolean => {
    const [settings] = useCalendarUserSettings();
    const local = useSyncExternalStore(subscribe, () => chosen);
    const saved = (settings as { DisplayHijri?: number } | undefined)?.DisplayHijri === 1;
    return local ?? saved;
};

const formatters = new Map<string, Intl.DateTimeFormat>();
const hijriFormat = () => {
    // Arabic names in Arabic, English ones otherwise (day first, "11 Rajab"); Western digits in both.
    const lang = (dateLocale?.code || 'en').toLowerCase().startsWith('ar') ? 'ar-SA' : 'en-GB';
    let f = formatters.get(lang);
    if (!f) {
        // Calendar's days are midnight UTC stand-ins for the shown local day, hence timeZone UTC.
        f = new Intl.DateTimeFormat(`${lang}-u-ca-islamic-umalqura-nu-latn`, { day: 'numeric', month: 'long', timeZone: 'UTC' });
        formatters.set(lang, f);
    }
    return f;
};

/** "11 Rajab" / "11 رجب" for one of Calendar's days (a UTC date). */
export const vdHijriDay = (day: Date) => {
    try {
        return hijriFormat().format(day);
    } catch {
        return '';
    }
};

export const VdHijriDay = ({ day }: { day: Date }) => {
    const on = useVdHijri();
    if (!on) {
        return null;
    }
    const text = vdHijriDay(day);
    return text ? (
        <span className="vd-hijri-day" data-testid="vd-hijri-day">
            {text}
        </span>
    ) : null;
};

export const VdHijriToggle = () => {
    const api = useApi();
    const on = useVdHijri();
    const toggle = () => {
        const next = !on;
        setChosen(next);
        void api({ url: 'calendar/v1/user-settings', method: 'put', data: { DisplayHijri: next ? 1 : 0 } }).catch(() => setChosen(on));
    };
    return (
        <label className="vd-hijri-toggle" data-testid="vd-hijri-toggle">
            <input type="checkbox" checked={on} onChange={toggle} />
            <span>
                <span className="block">{c('vd:Ledger').t`Also show Hijri dates`}</span>
                <span className="block vd-hijri-toggle-sub">{c('vd:Ledger').t`Umm al-Qura calendar`}</span>
            </span>
        </label>
    );
};
