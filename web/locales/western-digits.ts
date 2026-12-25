// vaultdrive: Western digits (0-9) in every language, Arabic included (Ledger decision 20,
// "ar-SA-u-nu-latn"). Copied by web/scripts/add-arabic.mjs to packages/shared/lib/i18n/ and
// called by packages/shared/lib/i18n.ts as it loads, before any app formats a number. A call, not
// a bare import: @proton/shared is "sideEffects": false, so webpack drops imports used for effect.
//
// Intl's default numbering for ar and ar-SA is Arabic-Indic ("arab", ٠١٢), while date-fns's
// ar-SA locale and Proton's own size helpers write 0-9. Without this the same page showed
// "٢٥ ديسمبر" next to "25 ديسمبر" and "18 بايت". Saudi government services (my.gov.sa,
// Absher) write 0-9 in Arabic, so every Intl formatter and toLocale*String call is
// given numberingSystem "latn" unless its caller asked for a numbering system itself (an
// options.numberingSystem, a "-u-nu-" locale tag or an Intl.Locale with one).
/* eslint-disable */
// @ts-nocheck

const NU_TAG = /-u(?:-[a-z0-9]{2,8})*-nu-/i;

const chosen = (locales: any, options: any): boolean => {
    if (options && typeof options === 'object' && options.numberingSystem) {
        return true;
    }
    const list = locales === undefined || locales === null ? [] : Array.isArray(locales) ? locales : [locales];
    return list.some((l: any) => (typeof l === 'string' ? NU_TAG.test(l) : !!(l && l.numberingSystem)));
};

const latn = (locales: any, options: any) =>
    chosen(locales, options) ? options : { ...(options && typeof options === 'object' ? options : {}), numberingSystem: 'latn' };

export const vdWesternDigits = () => {
    const g: any = globalThis as any;
    if (typeof Intl === 'undefined' || g.__vdWesternDigits) {
        return;
    }
    g.__vdWesternDigits = true;

    for (const name of ['NumberFormat', 'DateTimeFormat', 'RelativeTimeFormat', 'DurationFormat']) {
        const Original = (Intl as any)[name];
        if (typeof Original !== 'function') {
            continue;
        }
        // Works with and without `new`, keeps instanceof and the static methods.
        const Latn: any = function (this: any, locales?: any, options?: any) {
            return new Original(locales, latn(locales, options));
        };
        Latn.prototype = Original.prototype;
        Object.defineProperty(Latn, 'name', { value: name });
        Object.defineProperty(Latn, 'length', { value: 0 });
        for (const key of Object.getOwnPropertyNames(Original)) {
            if (!['prototype', 'name', 'length', 'caller', 'arguments'].includes(key)) {
                Object.defineProperty(Latn, key, Object.getOwnPropertyDescriptor(Original, key)!);
            }
        }
        Object.defineProperty(Intl, name, { value: Latn, writable: true, configurable: true });
    }

    const wrap = (proto: any, method: string) => {
        const original = proto?.[method];
        if (typeof original !== 'function') {
            return;
        }
        Object.defineProperty(proto, method, {
            value: function (this: any, locales?: any, options?: any) {
                return original.call(this, locales, latn(locales, options));
            },
            writable: true,
            configurable: true,
        });
    };
    wrap(Number.prototype, 'toLocaleString');
    wrap(typeof BigInt === 'function' ? BigInt.prototype : undefined, 'toLocaleString');
    wrap(Date.prototype, 'toLocaleString');
    wrap(Date.prototype, 'toLocaleDateString');
    wrap(Date.prototype, 'toLocaleTimeString');
};
