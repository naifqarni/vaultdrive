// vaultdrive: the Hijri (Umm al-Qura) date as a second line in Calendar (Ledger decision 24).
// Computed by the browser's Intl (calendar "islamic-umalqura", Western digits), never typed by
// hand. Off unless the account's Calendar setting DisplayHijri is on (Settings > Calendar, or the
// Calendar app's quick settings; internal/server/calendar_core.go keeps it).
// Copied by web/scripts/calendar-look.mjs to applications/calendar/src/app/vaultdrive.
import { useCalendarUserSettings } from '@proton/calendar/calendarUserSettings/hooks';
import { dateLocale } from '@proton/shared/lib/i18n';

const formatters = new Map<string, Intl.DateTimeFormat>();

const formatter = (rtl: boolean) => {
    const locale = rtl ? 'ar-SA-u-ca-islamic-umalqura-nu-latn' : 'en-u-ca-islamic-umalqura-nu-latn';
    let f = formatters.get(locale);
    if (!f) {
        // The calendar's days are UTC dates that stand for the local day (date-fns-utc).
        f = new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC' });
        formatters.set(locale, f);
    }
    return f;
};

const isArabic = () => (dateLocale?.code || '').startsWith('ar');

/** Day, month name and year of a (UTC) calendar day in the Umm al-Qura calendar. */
export const vdHijriParts = (day: Date) => {
    const parts = formatter(isArabic()).formatToParts(day);
    const get = (type: string) => parts.find((p) => p.type === type)?.value || '';
    // English prints "1448 AH"; the year part alone is the number.
    return { day: get('day'), month: get('month'), year: get('year').replace(/\D+/g, '') };
};

/** "11 Rajab" / "11 رجب". */
export const vdHijriDay = (day: Date) => {
    const { day: d, month } = vdHijriParts(day);
    return `${d} ${month}`;
};

/** "11 – 17 Rajab 1448 AH", "28 Jumada II – 5 Rajab 1448 AH" (Arabic: "11 – 17 رجب 1448 هـ"). */
export const vdHijriRange = (from: Date, to: Date) => {
    const a = vdHijriParts(from);
    const b = vdHijriParts(to);
    const era = isArabic() ? 'هـ' : 'AH';
    if (a.year !== b.year) {
        return `${a.day} ${a.month} ${a.year} – ${b.day} ${b.month} ${b.year} ${era}`;
    }
    if (a.month !== b.month) {
        return `${a.day} ${a.month} – ${b.day} ${b.month} ${b.year} ${era}`;
    }
    if (a.day !== b.day) {
        return `${a.day} – ${b.day} ${b.month} ${b.year} ${era}`;
    }
    return `${b.day} ${b.month} ${b.year} ${era}`;
};

/** The same for dates in the browser's time (the toolbar's range): their local day, as a UTC day. */
export const vdHijriRangeLocal = (from: Date, to: Date) => {
    const utc = (d: Date) => new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()));
    return vdHijriRange(utc(from), utc(to));
};

/** The month view's months alone: "Jumada II – Rajab 1448 AH" (local dates, as above). */
export const vdHijriMonthsLocal = (from: Date, to: Date) => {
    const utc = (d: Date) => new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()));
    const a = vdHijriParts(utc(from));
    const b = vdHijriParts(utc(to));
    const era = isArabic() ? 'هـ' : 'AH';
    if (a.year !== b.year) {
        return `${a.month} ${a.year} – ${b.month} ${b.year} ${era}`;
    }
    if (a.month !== b.month) {
        return `${a.month} – ${b.month} ${b.year} ${era}`;
    }
    return `${b.month} ${b.year} ${era}`;
};

/** Whether the account shows Hijri dates (the DisplayHijri Calendar setting). */
export const useVdHijri = () => {
    const [settings] = useCalendarUserSettings();
    return !!(settings as { DisplayHijri?: number } | undefined)?.DisplayHijri;
};

/** Fri and Sat, the weekend in Saudi Arabia and the Gulf (Ledger decision 24). */
export const vdIsWeekend = (day: Date) => {
    const d = day.getUTCDay();
    return d === 5 || d === 6;
};
