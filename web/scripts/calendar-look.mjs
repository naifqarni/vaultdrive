#!/usr/bin/env node
// Calendar and Contacts in the Ledger look (web/ledger/README.md; the design review's FINAL.md,
// decisions 20 and 24), after web/scripts/ledger.mjs:
//
//   - Defaults for an account that never chose (Proton's "locale default"): 24-hour time and
//     weeks that start on Sunday, in every app. A saved choice (12-hour, Monday, ...) still wins.
//     The time zone already follows the browser (the server's AutoDetectPrimaryTimezone is 1), so
//     a browser in Saudi Arabia gets Asia/Riyadh.
//   - Fri and Sat, the weekend, are shaded in the week, day and month grids.
//   - An optional Hijri (Umm al-Qura) date under each day and beside the toolbar's range, computed
//     by Intl (web/calendar-look/vdHijri.ts). It is the account's Calendar setting DisplayHijri
//     (internal/server/calendar_core.go keeps it), switched in Settings > Calendar and in the
//     Calendar app's quick settings. Off by default.
//   - Six muted calendar colours (slate, teal, olive, sand, clay, rose) replace Proton's twenty in
//     every colour picker (calendars, events, contact groups); events are tinted blocks with a full
//     border, in the Ledger --cal-* tokens of the active theme. Colours saved before keep their
//     hue, tinted the same way.
//   - Calendar's welcome is one screen in FSS words that says what is encrypted and what is not
//     (web/calendar-look/CalendarOnboardingModal.tsx); the event form says it once, in one line.
//   - The app switcher sits in Calendar's top bar, as in Drive (the sidebar keeps it on phones).
//   - Contacts (/people in Drive, web/apps/VdContactsApp.tsx): its stylesheet
//     (web/calendar-look/contacts-look.scss).
//
// Presentation and defaults only: no change to encryption, keys or API calls.
//
// Usage: node web/scripts/calendar-look.mjs <path-to-WebClients>
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root || !existsSync(join(root, 'packages'))) {
    console.error('usage: calendar-look.mjs <path-to-WebClients>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const look = join(here, '../calendar-look');

let applied = 0;
let skipped = 0;
const has = (file) => existsSync(join(root, file));

// patch(file, what, [[from, to], ...]): plain text replacements; already applied ones are left.
function patch(file, what, edits) {
    if (!has(file)) {
        return;
    }
    const path = join(root, file);
    let text = readFileSync(path, 'utf8');
    for (const [from, to, done = to] of edits) {
        if (text.includes(done)) {
            continue;
        }
        if (typeof from === 'string' ? !text.includes(from) : !from.test(text)) {
            console.warn(`calendar-look: ${file}: ${what} not patched, the code changed`);
            skipped++;
            continue;
        }
        text = text.replace(from, to);
        applied++;
    }
    writeFileSync(path, text);
}

const copy = (from, to) => {
    mkdirSync(dirname(join(root, to)), { recursive: true });
    copyFileSync(join(look, from), join(root, to));
};

// 1. Defaults: 24-hour time and Sunday, for accounts that never chose (every app).
patch('packages/shared/lib/settings/helper.ts', 'default time format and week start', [
    [
        '    const isAMPM = getIsLocaleAMPM(browserDateLocale);\n    return isAMPM',
        '    // vaultdrive: 24-hour unless the account chose 12-hour (Ledger decision 20).\n    const isAMPM = getIsLocaleAMPM(browserDateLocale) && false;\n    return isAMPM',
    ],
    [
        '    const localeWeekStartsOn = browserDateLocale?.options?.weekStartsOn;',
        '    // vaultdrive: the week starts on Sunday unless the account chose a day (Ledger decision 24).\n    const localeWeekStartsOn: number | undefined = browserDateLocale ? 0 : 0;',
    ],
]);
patch('packages/shared/lib/i18n/dateFnLocale.ts', 'dates in 24-hour time and from Sunday by default', [
    [
        '    if (TimeFormat !== SETTINGS_TIME_FORMAT.LOCALE_DEFAULT) {\n        const displayAMPM = TimeFormat === SETTINGS_TIME_FORMAT.H12;',
        '    // vaultdrive: 24-hour unless the account chose 12-hour, whatever the language (Ledger decision 20).\n    {\n        const displayAMPM = TimeFormat === SETTINGS_TIME_FORMAT.H12;',
    ],
    [
        '    if (WeekStart !== SETTINGS_WEEK_START.LOCALE_DEFAULT && WeekStart >= 1 && WeekStart <= 7) {',
        '    // vaultdrive: weeks start on Sunday unless the account chose another day.\n    if (WeekStart === SETTINGS_WEEK_START.LOCALE_DEFAULT) {\n        copy.options = { ...copy.options, weekStartsOn: 0 };\n    }\n    if (WeekStart !== SETTINGS_WEEK_START.LOCALE_DEFAULT && WeekStart >= 1 && WeekStart <= 7) {',
    ],
]);

// Before the account's settings arrive (Calendar's first screen for a new member), dates use the
// same defaults (24-hour, from Sunday) rather than date-fns's own en-US, which is 12-hour.
patch('packages/shared/lib/i18n.ts', 'the first dates in 24-hour time too', [
    [
        "import { enUSLocale } from './i18n/dateFnLocales';\n",
        "import { getDateFnLocaleWithSettings } from './i18n/dateFnLocale';\nimport { enUSLocale } from './i18n/dateFnLocales';\n",
    ],
    ['export let dateLocale = enUSLocale;', 'export let dateLocale = getDateFnLocaleWithSettings(enUSLocale);'],
]);

// 2. The six calendar colours (Ledger decision 24): the light theme's base of each hue. The picker
//    shows these; getEventStyle draws them with the active theme's fill, line and ink tokens.
const hues = [
    ['slate', '#5385B0'],
    ['teal', '#35908D'],
    ['olive', '#7C874B'],
    ['sand', '#9C7A42'],
    ['clay', '#AC6E59'],
    ['rose', '#AB6A79'],
];
patch('packages/shared/lib/colors.ts', 'six calendar colours', [
    [
        /export const ACCENT_COLORS_MAP = \{\n    purple:[\s\S]*?\n\};/,
        '// vaultdrive: the six Ledger calendar colours (web/scripts/calendar-look.mjs).\nexport const ACCENT_COLORS_MAP = {\n' +
            [
                "    slate: { color: '#5385B0', getName: () => c('vd:Calendar').t`Slate` },",
                "    teal: { color: '#35908D', getName: () => c('vd:Calendar').t`Teal` },",
                "    olive: { color: '#7C874B', getName: () => c('vd:Calendar').t`Olive` },",
                "    sand: { color: '#9C7A42', getName: () => c('vd:Calendar').t`Sand` },",
                "    clay: { color: '#AC6E59', getName: () => c('vd:Calendar').t`Clay` },",
                "    rose: { color: '#AB6A79', getName: () => c('vd:Calendar').t`Rose` },",
            ].join('\n') +
            '\n' +
            '};',
    ],
]);

const colorHelper = 'applications/calendar/src/app/helpers/color.ts';
patch(colorHelper, 'events as tinted blocks in the Ledger calendar colours', [
    [
        "export const getEventStyle = (backgroundColor = '', style: CSSProperties = {}) => {\n    const [base, alt]",
        `// vaultdrive: events as tinted blocks with a full border (Ledger decision 24). One of the six
// Ledger colours is drawn with the active theme's --cal-<hue>-fill / -line / -ink; any other colour
// (saved before, or from another app) is tinted from its own hue the same way.
const VD_CAL_HUES: Record<string, string> = {
${hues.map(([k, hex]) => `    '${hex}': '${k}',`).join('\n')}
};

const vdGetEventStyle = (backgroundColor = '', style: CSSProperties = {}) => {
    const color = tinycolor(backgroundColor);
    const hex = color.isValid() ? color.toHexString().toUpperCase() : '';
    const alpha = color.isValid() ? color.setAlpha(0.3).toRgbString() : 'transparent';
    const hue = VD_CAL_HUES[hex];
    if (hue) {
        return {
            ...style,
            '--color-main': \`var(--cal-\${hue}-fill)\`,
            '--color-alt': \`var(--cal-\${hue}-line)\`,
            '--color-alpha': alpha,
            '--foreground': \`var(--cal-\${hue}-ink)\`,
            '--vd-cal-dot': \`var(--cal-\${hue})\`,
        };
    }
    const base = hex || '#8E8C88';
    return {
        ...style,
        '--color-main': \`color-mix(in srgb, \${base} 14%, var(--bg))\`,
        '--color-alt': \`color-mix(in srgb, \${base} 55%, var(--bg))\`,
        '--color-alpha': alpha,
        '--foreground': \`color-mix(in srgb, \${base} 40%, var(--text))\`,
        '--vd-cal-dot': base,
    };
};

export const getEventStyle = vdGetEventStyle;

export const protonGetEventStyle = (backgroundColor = '', style: CSSProperties = {}) => {
    const [base, alt]`,
    ],
]);

// 3. Weekend shading and the Hijri date.
const cal = 'applications/calendar/src/app';
copy('vdHijri.ts', `${cal}/vaultdrive/vdHijri.ts`);

const timeButtons = `${cal}/components/calendar/TimeGrid/DayButtons.tsx`;
patch(timeButtons, 'week view headings: weekend and Hijri date', [
    ["import clsx from '@proton/utils/clsx';", "import clsx from '@proton/utils/clsx';\n\nimport { useVdHijri, vdHijriParts, vdIsWeekend } from '../../../vaultdrive/vdHijri';"],
    ['}: Props) => {\n    const result = days.map((day) => {', '}: Props) => {\n    const vdHijri = useVdHijri();\n    const result = days.map((day) => {'],
    [
        'className="flex-1 justify-center calendar-grid-heading flex items-center p-2 text-lg"',
        "className={clsx('flex-1 justify-center calendar-grid-heading flex items-center p-2 text-lg', vdIsWeekend(day) && 'vd-weekend')}",
    ],
    [
        '                    {day.getUTCDate()}\n                </span>\n',
        '                    {day.getUTCDate()}\n                </span>\n                {vdHijri ? <span className="vd-hijri">{vdHijriParts(day).day}<span className="vd-hijri-month"> {vdHijriParts(day).month}</span></span> : null}\n',
    ],
]);

// The sample week behind the welcome dialog passes no hours or day names, so the grid's own
// defaults show: in the account's language and 24-hour time, as the real week does.
patch(`${cal}/components/calendar/TimeGrid.tsx`, "the sample week's hours and day names", [
    [
        "import { dateLocale } from '@proton/shared/lib/i18n';",
        "import { getFormattedWeekdays } from '@proton/shared/lib/date/date';\nimport { dateLocale } from '@proton/shared/lib/i18n';",
    ],
    [
        "const defaultFormat = (utcDate: Date) => format(utcDate, 'p');",
        "const defaultFormat = (utcDate: Date) => format(utcDate, 'p', { locale: dateLocale });",
    ],
    [
        "    weekdays = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'],\n    weekdaysSingle = ['S', 'M', 'T', 'W', 'T', 'F', 'S'],",
        "    weekdays = getFormattedWeekdays(dateLocale.code?.startsWith('ar') ? 'cccc' : 'ccc', { locale: dateLocale }),\n    weekdaysSingle = getFormattedWeekdays('ccccc', { locale: dateLocale }),",
    ],
]);
patch(`${cal}/components/calendar/TimeGrid.tsx`, 'week view columns: weekend', [
    ["import clsx from '@proton/utils/clsx';", "import clsx from '@proton/utils/clsx';\n\nimport { vdIsWeekend } from '../../vaultdrive/vdHijri';"],
    [
        'className="flex-1 relative calendar-grid-gridcell h-full"',
        "className={clsx('flex-1 relative calendar-grid-gridcell h-full', vdIsWeekend(day) && 'vd-weekend')}",
    ],
]);

patch(`${cal}/components/calendar/DayGrid.tsx`, 'month view: weekend', [
    ["import chunk from '@proton/utils/chunk';", "import chunk from '@proton/utils/chunk';\n\nimport { vdIsWeekend } from '../../vaultdrive/vdHijri';"],
    [
        'className="flex-1 text-center calendar-daygrid-day text-lg m-0 p-3 text-ellipsis"',
        "className={`flex-1 text-center calendar-daygrid-day text-lg m-0 p-3 text-ellipsis${vdIsWeekend(day) ? ' vd-weekend' : ''}`}",
    ],
    [
        'className="flex-1 calendar-daygrid-column"',
        "className={`flex-1 calendar-daygrid-column${vdIsWeekend(day) ? ' vd-weekend' : ''}`}",
    ],
]);

patch(`${cal}/components/calendar/DayGrid/DayButtons.tsx`, 'month view days: Hijri date', [
    [
        "import { isSameDay } from '@proton/shared/lib/date-fns-utc';",
        "import { isSameDay } from '@proton/shared/lib/date-fns-utc';\n\nimport { useVdHijri, vdHijriParts } from '../../../vaultdrive/vdHijri';",
    ],
    ['const DayButtons = ({ days, now, date, formattedDates, onClickDate }: Props) => {\n    return (', 'const DayButtons = ({ days, now, date, formattedDates, onClickDate }: Props) => {\n    const vdHijri = useVdHijri();\n    return ('],
    [
        '                            <span className="m-auto">{day.getUTCDate()}</span>\n                        </span>\n',
        '                            <span className="m-auto">{day.getUTCDate()}</span>\n                        </span>\n                        {vdHijri ? <span className="vd-hijri">{vdHijriParts(day).day}<span className="vd-hijri-month"> {vdHijriParts(day).month}</span></span> : null}\n',
    ],
]);

// The sample week behind the welcome dialog: in the browser's time zone, not Zurich.
patch(`${cal}/containers/calendar/DummyCalendarContainerView.tsx`, "welcome's sample week in the browser's time zone", [
    [
        "    const tzid = 'Europe/Zurich';",
        "    const tzid = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';",
    ],
    ['        DisplayWeekNumber: 1,', '        DisplayWeekNumber: 0,'],
]);

// In Arabic the days run right to left, so a click's day is counted from the right edge: without
// this, a click on Thursday opened (or created an event on) the day mirrored across the week.
patch(`${cal}/components/calendar/mouseHelpers/mathHelpers.ts`, 'right-to-left days for clicks', [
    [
        'export const toPercent =',
        `/** vaultdrive: the day (column) under the pointer, counted from the right in a right-to-left page. */
export const getTargetIndexX = (pagePosition: number, elementPosition: number, elementSize: number, total: number) => {
    const index = getTargetIndex(pagePosition, elementPosition, elementSize, total);
    return document.documentElement.dir === 'rtl' ? total - 1 - index : index;
};

export const toPercent =`,
    ],
]);
for (const file of ['timeGridMouseHandler.ts', 'dayGridMouseHandler.ts']) {
    const path = `${cal}/components/calendar/interactions/${file}`;
    // The time grid counts only days with getTargetIndex; the day grid counts its rows with it too.
    const [from, to] = file.startsWith('time')
        ? ['getRelativePosition, getTargetIndex', 'getRelativePosition, getTargetIndexX']
        : ['getTargetIndex', 'getTargetIndex, getTargetIndexX'];
    patch(path, 'right-to-left days for clicks', [
        [`import { ${from} } from '../mouseHelpers/mathHelpers';`, `import { ${to} } from '../mouseHelpers/mathHelpers';`],
        [/getTargetIndex\((e\.pageX|e\.x),/g, 'getTargetIndexX($1,', 'getTargetIndexX(e.'],
    ]);
}

const view = `${cal}/containers/calendar/CalendarContainerView.tsx`;
patch(view, "toolbar: the range's Hijri dates; the app switcher in the top bar", [
    [
        "import UserDropdown from '@proton/components/containers/heading/UserDropdown';",
        "import UserDropdown from '@proton/components/containers/heading/UserDropdown';\nimport { VdAppSwitcher } from '@proton/components/containers/app/vaultdrive/VdAppSwitcher';\n\nimport { vdHijriMonthsLocal, vdHijriRangeLocal } from '../../vaultdrive/vdHijri';",
    ],
    [
        '    const currentRange = useMemo(() => {\n        return getDateRangeText(view, range, localDate, localDateRange);\n    }, [view, range, localDate, localDateRange]);',
        `    const vdHijriOn = !!(calendarUserSettings as { DisplayHijri?: number }).DisplayHijri;
    const currentRange = useMemo(() => {
        const text = getDateRangeText(view, range, localDate, localDateRange);
        // vaultdrive: with Hijri dates on, the range in the Umm al-Qura calendar too.
        if (!vdHijriOn || !localDateRange?.length) {
            return text;
        }
        // The month view's range runs over the weeks around the month: its Hijri months alone.
        if (view === VIEWS.MONTH) {
            const first = new Date(localDate.getFullYear(), localDate.getMonth(), 1);
            const last = new Date(localDate.getFullYear(), localDate.getMonth() + 1, 0);
            return \`\${text} · \${vdHijriMonthsLocal(first, last)}\`;
        }
        const [from, to] = [localDateRange[0], localDateRange[localDateRange.length - 1]];
        return \`\${text} · \${vdHijriRangeLocal(from, to)}\`;
    }, [view, range, localDate, localDateRange, vdHijriOn]);`,
    ],
    [
        '                settingsButton={\n                    <QuickSettingsAppButton aria-expanded={isAppInView(DRAWER_NATIVE_APPS.QUICK_SETTINGS, appInView)} />\n                }',
        '                settingsButton={\n                    <span className="vd-cal-apps">\n                        <QuickSettingsAppButton aria-expanded={isAppInView(DRAWER_NATIVE_APPS.QUICK_SETTINGS, appInView)} />\n                        <VdAppSwitcher />\n                    </span>\n                }',
    ],
]);
// Contacts is an app of its own (web/apps/VdContactsApp.tsx, from the app switcher), as in Drive:
// no Contacts side panel, so no drawer rail on the right either.
patch(view, 'no Contacts side panel', [
    [
        '        <ContactDrawerAppButton aria-expanded={isAppInView(DRAWER_NATIVE_APPS.CONTACTS, appInView)} />,',
        '        false && <ContactDrawerAppButton aria-expanded={isAppInView(DRAWER_NATIVE_APPS.CONTACTS, appInView)} />,',
    ],
]);
patch(`${cal}/containers/calendar/CalendarSidebar.tsx`, "sidebar's app switcher only on phones", [
    [
        'appsDropdown={<AppsDropdown app={APPS.PROTONCALENDAR} />}',
        'appsDropdown={<span className="vd-cal-sidebar-apps">{/* vaultdrive: phones; the top bar has it */}<AppsDropdown app={APPS.PROTONCALENDAR} /></span>}',
    ],
]);

// Arabic week headings with the whole day name ("الأحد"): date-fns' short Arabic names are cut
// ("أحد", "ثلا").
patch(`${cal}/containers/calendar/InteractiveCalendarView.tsx`, 'whole day names in Arabic', [
    [
        "        return ['ccc', 'ccccc'].map((format) => getFormattedWeekdays(format, { locale: dateLocale }));",
        "        return [dateLocale.code?.startsWith('ar') ? 'cccc' : 'ccc', 'ccccc'].map((format) => getFormattedWeekdays(format, { locale: dateLocale }));",
    ],
]);

// The Hijri setting: Calendar's quick settings and Settings > Calendar (Account app).
patch(`${cal}/components/drawer/CalendarQuickSettings.tsx`, 'Hijri dates toggle', [
    ['    const [loadingView, withLoadingView] = useLoading();\n', '    const [loadingView, withLoadingView] = useLoading();\n    const [vdLoadingHijri, withVdLoadingHijri] = useLoading();\n'],
    [
        '                                withLoadingWeekNumberDisplay(handleChangeShowWeekNumbers(+checked))\n                            }\n                        />\n                    }\n                />\n',
        `                                withLoadingWeekNumberDisplay(handleChangeShowWeekNumbers(+checked))
                            }
                        />
                    }
                />

                <QuickSettingsSectionRow
                    label={c('vd:Calendar').t\`Also show Hijri dates\`}
                    labelInfo={<Info title={c('vd:Calendar').t\`Umm al-Qura calendar, under each day\`} />}
                    action={
                        <Toggle
                            id="vd-hijri-display"
                            checked={!!(calendarUserSettings as { DisplayHijri?: number }).DisplayHijri}
                            loading={vdLoadingHijri}
                            onChange={({ target: { checked } }) =>
                                withVdLoadingHijri(handleChange({ DisplayHijri: +checked } as Partial<CalendarUserSettings>))
                            }
                        />
                    }
                />
`,
    ],
]);
patch('packages/calendar-settings/settings/CalendarLayoutSection.tsx', 'Hijri dates setting', [
    [
        '({ calendarUserSettings: { ViewPreference, DisplayWeekNumber } }: Props)',
        '({ calendarUserSettings: { ViewPreference, DisplayWeekNumber, ...vdOtherSettings } }: Props)',
    ],
    [
        '    const [loadingWeekNumberDisplay, withLoadingWeekNumberDisplay] = useLoading();\n',
        '    const [loadingWeekNumberDisplay, withLoadingWeekNumberDisplay] = useLoading();\n    const [vdLoadingHijri, withVdLoadingHijri] = useLoading();\n',
    ],
    [
        '                            withLoadingWeekNumberDisplay(handleChange({ DisplayWeekNumber: +checked }))\n                        }\n                    />\n                </SettingsLayoutRight>\n            </SettingsLayout>\n',
        `                            withLoadingWeekNumberDisplay(handleChange({ DisplayWeekNumber: +checked }))
                        }
                    />
                </SettingsLayoutRight>
            </SettingsLayout>
            <SettingsLayout>
                <SettingsLayoutLeft>
                    <label className="text-semibold" htmlFor="vd-hijri-display" id="label-vd-hijri-display">
                        <span className="mr-2">{c('vd:Calendar').t\`Also show Hijri dates\`}</span>
                        <Info buttonClass="inline-flex" title={c('vd:Calendar').t\`Umm al-Qura calendar, under each day\`} />
                    </label>
                </SettingsLayoutLeft>
                <SettingsLayoutRight isToggleContainer>
                    <Toggle
                        id="vd-hijri-display"
                        checked={!!(vdOtherSettings as { DisplayHijri?: number }).DisplayHijri}
                        loading={vdLoadingHijri}
                        onChange={({ target: { checked } }) =>
                            withVdLoadingHijri(handleChange({ DisplayHijri: +checked } as Partial<CalendarUserSettings>))
                        }
                    />
                </SettingsLayoutRight>
            </SettingsLayout>
`,
    ],
]);

// Settings' section for Calendar is "Calendar", not "Proton Calendar".
patch('packages/settings/src/containers/calendar/routes.ts', 'Calendar settings section title', [
    ['        header: CALENDAR_APP_NAME,', "        header: c('vd:Ledger').t`Calendar`,"],
]);

// 4. The welcome screen and the event form's note.
const welcome = `${cal}/components/onboarding/CalendarOnboardingModal.tsx`;
if (has(welcome) && !readFileSync(join(root, welcome), 'utf8').includes('vd-calendar-welcome')) {
    copy('CalendarOnboardingModal.tsx', welcome);
    applied++;
}
patch(`${cal}/components/eventModal/EventForm.tsx`, "the event form's note on what is encrypted", [
    [
        '            <RowDescription canEditSharedEventData={canEditSharedEventData} model={model} setModel={setModel} />\n',
        `            <RowDescription canEditSharedEventData={canEditSharedEventData} model={model} setModel={setModel} />
            {/* vaultdrive: what is encrypted (SHARED_ENCRYPTED_FIELDS) and what the server reads (docs/calendar.md). */}
            {!isMinimal && canEditSharedEventData ? (
                <p className="vd-cal-event-note" data-testid="vd-calendar-event-note">
                    {c('vd:Calendar')
                        .t\`The title, location and description are encrypted on this device. The time is not, so the server can find events by date.\`}
                </p>
            ) : null}
`,
    ],
]);

// Contacts: the encrypted fields of a contact say so in a word, not with a padlock beside each.
patch('packages/contacts/view/EncryptedIcon.tsx', 'encrypted fields as a word', [
    [
        `        <Tooltip title={tooltipText}>
            <span className="flex">
                <LockIcon className={className} />
            </span>
        </Tooltip>`,
        `        <Tooltip title={tooltipText}>
            {/* vaultdrive: a word, not a padlock (web/scripts/calendar-look.mjs); LockIcon unused. */}
            <span className={\`vd-encrypted-tag \${className}\`} data-icon={LockIcon ? 'lock' : undefined}>
                {c('vd:Contacts').t\`Encrypted\`}
            </span>
        </Tooltip>`,
    ],
]);

// The Contacts page lists people in one line per row (name, address, teams) at the Ledger row
// height, 44px; Proton's two-line 72px rows stay wherever else the list is shown.
const vdRow = "(typeof document !== 'undefined' && document.querySelector('.vd-contacts-app') ? 44 : ";
patch('packages/contacts/lists/ContactsList.tsx', 'contact rows at 44px on the Contacts page', [
    ['    const contactRowHeightComfort = 4 * rootFontSize() + 8;', `    const contactRowHeightComfort = ${vdRow}4 * rootFontSize() + 8);`],
]);
patch('packages/contacts/lists/ContactsGroupsList.tsx', 'group rows at 44px on the Contacts page', [
    ['    const contactRowHeightComfort = 4 * rootFontSize();', `    const contactRowHeightComfort = ${vdRow}4 * rootFontSize());`],
]);

// 5. Stylesheets: Calendar's look, and the Contacts page in Drive. Each app's app.scss uses its
//    copy last.
const sheet = (from, app, name) => {
    const file = `applications/${app}/src/app/app.scss`;
    if (!has(file)) {
        return;
    }
    copy(from, `applications/${app}/src/app/_${name}.scss`);
    patch(file, `${name} stylesheet`, [[/\s*$/, `\n@use './${name}';\n`]]);
};
sheet('calendar-look.scss', 'calendar', 'vaultdrive-calendar-look');
sheet('contacts-look.scss', 'drive', 'vaultdrive-contacts-look');

console.log(`calendar-look: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
