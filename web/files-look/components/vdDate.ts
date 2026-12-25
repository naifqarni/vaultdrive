// vaultdrive: dates in the file lists, the way Google Drive and Proton's own apps show them:
// relative while recent ("2 hours ago", "yesterday", "3 days ago"), then a short day and month
// ("Dec 3"), with the year when it is not this year ("Nov 24, 2025").
import { dateLocale } from '@proton/shared/lib/i18n';

export const vdFriendlyDate = (date: Date) => {
    const locale = dateLocale.code || 'en-US';
    const seconds = (date.getTime() - Date.now()) / 1000;
    const abs = Math.abs(seconds);
    const relative = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' });
    const steps: [number, number, Intl.RelativeTimeFormatUnit][] = [
        [60, 1, 'second'],
        [3600, 60, 'minute'],
        [86400, 3600, 'hour'],
        [7 * 86400, 86400, 'day'],
    ];
    for (const [limit, unit, name] of steps) {
        if (abs < limit) {
            return relative.format(name === 'second' ? 0 : Math.round(seconds / unit), name);
        }
    }
    const sameYear = date.getFullYear() === new Date().getFullYear();
    return date.toLocaleDateString(locale, { month: 'short', day: 'numeric', ...(sameYear ? {} : { year: 'numeric' }) });
};
