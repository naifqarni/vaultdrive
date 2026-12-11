#!/usr/bin/env node
// Makes the web apps minimal: a vaultdrive server offers Drive, Calendar, Docs and account settings and
// nothing else, so everything that points at Proton's other products, plans, support or mobile
// apps is taken out of a WebClients checkout before it is built.
//
//   node web/scripts/minimal.mjs <WebClients checkout> [app...]
//
// With app names (drive, account, calendar, docs, docs-editor), files under other applications/ are left
// alone, so a checkout that is built for Docs only does not warn about Drive's files.
//
// Run after e2e/scripts/brand.mjs and before web/scripts/add-arabic.mjs (web/build.sh does).
// Like brand.mjs it edits tracked files only, so `git checkout -- .` undoes it. Every patch is
// a plain text replacement that warns and is skipped when the upstream code has moved, so a bump
// of the pinned commits never breaks the build; the warnings say what to update. The Drive and
// Docs parts build from different commits, and a file that a commit doesn't have is skipped
// quietly.
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const [src, ...onlyApps] = process.argv.slice(2);
if (!src || !existsSync(join(src, 'packages'))) {
    console.error('usage: node web/scripts/minimal.mjs <WebClients checkout> [app...]');
    process.exit(2);
}
// The patches are not idempotent; the build scripts reset the checkout before running this.
if (readFileSync(join(src, 'packages/components/containers/layout/helper.ts'), 'utf8').includes('minimalHidden')) {
    console.log('minimal: already applied to this checkout');
    process.exit(0);
}

let applied = 0;
let warnings = 0;

/** Replaces find (a string: every occurrence; or a RegExp) in text; returns text unchanged if absent. */
function replace(text, find, to) {
    if (typeof find === 'string') {
        return text.split(find).join(typeof to === 'function' ? to(find) : to);
    }
    return text.replace(find, to);
}

/**
 * Applies edits to one file. An edit is [find, replace], or an array of such pairs where the
 * first that matches is used (the Drive and Docs pins differ). Returns quietly when the file
 * doesn't exist in this checkout.
 */
function patch(file, why, edits) {
    const path = join(src, file);
    const app = /^applications\/([^/]+)\//.exec(file)?.[1];
    if ((app && onlyApps.length && !onlyApps.includes(app)) || !existsSync(path)) {
        return;
    }
    let text = readFileSync(path, 'utf8');
    for (const edit of edits) {
        const options = Array.isArray(edit[0]) ? edit : [edit];
        let done = false;
        for (const [find, to] of options) {
            const next = replace(text, find, to);
            if (next !== text) {
                text = next;
                applied++;
                done = true;
                break;
            }
            // Already applied (the script ran on this checkout before).
            if (typeof to === 'string' && to && text.includes(to)) {
                done = true;
                break;
            }
        }
        if (!done) {
            console.warn(`minimal: warning: ${file}: ${why}: ${String(options[0][0]).slice(0, 80)} not found, skipped`);
            warnings++;
        }
    }
    writeFileSync(path, text);
}

/** Makes a React component render nothing: `return null;` as the first statement of its body. */
function hide(file, why, signature) {
    patch(file, why, [[signature, (m) => `${m}\n    return null;`]]);
}

// 1. Other Proton products: the app switcher (Drive, Calendar and Docs stay; 7e hides Docs), the footer row of
//    product logos, the drawer apps other than Contacts (Calendar, Lumo, referral) and the "explore apps" page after sign-in.
//    Contacts stays: it lists the organization's members and manages contact groups and teams
//    (internal/server/contact_groups.go), but without Easy Switch's import from other providers.
patch('packages/account/availableApps/apps.ts', 'app switcher lists Drive, Calendar and Docs only', [
    [
        ['({ id }) => getAppForProduct(id) ?? []', "({ id }) => (id === 'Drive' || id === 'Docs' || id === 'Calendar' ? (getAppForProduct(id) ?? []) : [])"],
        // The Docs pin lists them by hand.
        [/(export const unauthenticatedApps: AvailableAppName\[\] = \[)[^\]]*\]/, '$1APPS.PROTONDRIVE, APPS.PROTONCALENDAR, APPS.PROTONDOCS]'],
    ],
]);
hide(
    'applications/account/src/app/public-app/layout/LayoutLogosV2.tsx',
    'footer row of Proton apps',
    /const LayoutLogos = \([^)]*\)(: [\w.]+)? => \{/
);
hide(
    'applications/account/src/app/public-app/layout/LayoutLogos.tsx',
    'footer row of Proton apps',
    /const LayoutLogos = \([^)]*\)(: [\w.]+)? => \{/
);
patch('applications/account/src/app/public-app/actions/getLoginResult.ts', 'sign-in goes to Drive, not the app list', [
    ['const maybeToApp = appIntent?.app || maybePreAppIntent;', 'const maybeToApp = appIntent?.app || maybePreAppIntent || APPS.PROTONDRIVE;'],
]);
patch('applications/drive/src/app/legacy/components/layout/DriveWindow.tsx', 'drawer apps and offers', [
    [/(const drawerSidebarButtons = \[[\s\S]*?\]\.filter\(isTruthy\))/, '$1.filter((button) => button.type === ContactDrawerAppButton)'],
    ['importDropdown={<ContactsTabImportDropdown />}', 'importDropdown={null}'],
    ['<OfferTopBanner />', '{/* minimal: no offers */}'],
]);

// 2. Help, support, feedback, shop and referral links.
hide('packages/components/containers/heading/UserDropdownFooter.tsx', 'help, chat, referral and shop', 'export const UserDropdownFooter = () => {');
hide('applications/account/src/app/public-app/sign-in/TroubleshootWithLumo.tsx', 'Lumo help button', 'const TroubleshootWithLumo = () => {');
hide('packages/components/containers/general/LanguageSection.tsx', 'help translate link', 'export const LanguageTranslationHelp = () => {');

patch('packages/components/components/drawer/views/quickSettings/DefaultQuickSettings.tsx', 'Proton beta program toggle', [
    [/(<DrawerAppSection>\s*<QuickSettingsSectionRow\s*labelProps=\{\{ htmlFor: betaToggleId \}\}[\s\S]*?<\/DrawerAppSection>)/, '{false && ($1)}'],
]);

hide('packages/components/containers/credentialLeak/CredentialLeakSection.tsx', 'dark web monitoring', 'const CredentialLeakSection = () => {');

// "Learn more" and blog links: Proton's help center and blog are not part of this server. The
// two URL helpers return '' and a link with an empty address renders nothing.
patch('packages/shared/lib/helpers/url.ts', 'help center and blog links', [
    ['return getStaticURL(`/support${path}`);', "return '';"],
    ['return getStaticURL(`/blog${path}`);', "return '';"],
]);
patch(`packages/atoms/${existsSync(join(src, 'packages/atoms/Href/Href.tsx')) ? '' : 'src/'}Href/Href.tsx`, 'links without an address', [
    [
        /(\{ href = '#',[^}]*\}: HrefProps,\s*ref: Ref<HTMLAnchorElement>\s*\) => )\(\s*(<a [\s\S]*?<\/a>)\s*\);/,
        "$1(href === '' ? null : (\n    $2\n));",
    ],
]);

hide('applications/account/src/app/public-app/signup/SignupSupportDropdown.tsx', 'need help on sign-up', 'const SignupSupportDropdown = ({ isDarkBg }: Props) => {');
patch('applications/account/src/app/public-app/sign-in/steps/credentials/fields/TroubleSigningInDropdown.tsx', 'Lumo and help center under trouble signing in', [
    [/\s*<button type="button" onClick=\{\(\) => openTroubleshootWithLumo\(\)\}[\s\S]*?<\/button>\s*<hr className="m-0" \/>/, ''],
]);

// 3. Plans, upgrades and offers.
// The last step of the first-run tour, "Discover all Proton services: Mail, VPN, Calendar, Drive
// and Pass", which Drive and Calendar show.
patch('packages/components/containers/onboarding/useGenericSteps.tsx', 'discover all Proton services step', [
    ['        if (hideDiscoverApps) {', '        if (true || hideDiscoverApps) {'],
]);
patch('packages/components/containers/heading/useUserDropdownInfo.ts', 'plan name and Upgrade in the account menu', [
    [/planNames: [^\n]*(?:\n[^\n]*){0,3}getSubscriptionPlanTitles[\s\S]*?,\n(\s+)name: nameToDisplay,/, 'planNames: [] as string[],\n$1name: nameToDisplay,'],
    ['display: displayUpgradeButton,', 'display: false,'],
]);
hide(
    'applications/drive/src/app/legacy/components/layout/sidebar/SidebarStorageUpsell.tsx',
    'get more storage button',
    /const SidebarStorageUpsell = \([^)]*\)(: [\w.]+)? => \{/
);
patch('packages/components/components/sidebar/Sidebar.tsx', 'storage meter links to plans', [
    ['const canAddStorage = getCanAddStorage({ user, subscription });', 'const canAddStorage = false;'],
]);
patch('applications/account/src/app/public-app/components/PublicFooter.tsx', 'Swiss privacy and 100 million users blurb', [
    ['{includeDescription && (', '{false && includeDescription && ('],
]);

patch('packages/payments-ui/ui/components/ChargebeeIframe.tsx', 'no error toast from the payment form', [
    ['api<GetChargebeeConfigurationResponse>(getChargebeeConfiguration())', 'api<GetChargebeeConfigurationResponse>({ ...getChargebeeConfiguration(), silence: true })'],
]);
patch('applications/account/src/app/public-app/single-signup-v2/Audience.tsx', 'For individuals / For businesses tabs', [
    ['if (audiences === undefined || audience === undefined) {', 'if (true || audiences === undefined || audience === undefined) {'],
]);

// 4. Settings pages for things this server doesn't have. Hidden sections drop out of the
//    sidebar, the search and the router, which then redirects to the first page left.
const hiddenSections = [
    '/dashboard', // plans and storage upsells
    '/dashboardV2',
    '/subscription',
    '/upgrade',
    '/referral',
    '/referral/business',
    '/easy-switch', // importing from Gmail and others: a Mail feature
    '/notifications', // Proton's newsletters
    '/user-groups', // paid Proton feature
    '/gateways', // VPN
    // '/activity-monitor' stays: it is where organization admins read their audit log
    // (internal/server/org_events.go, docs/admin.md).
];
// Parts of a page, by subsection id.
const hiddenSubsections = [
    'sentinel', // Proton Sentinel, a paid Proton service
    'breaches', // dark web monitoring, a Proton service
    'logs', // the account monitor: this server keeps no sign-in log
    'third-party', // video conferencing integrations (Proton Meet, Zoom)
];
patch('packages/components/containers/layout/helper.ts', 'settings pages the server lacks', [
    [
        'export const getIsSubsectionAvailable = (section: SubSectionConfig) => {',
        `const minimalHiddenSubsections = new Set(${JSON.stringify(hiddenSubsections)});\n\nexport const getIsSubsectionAvailable = (section: SubSectionConfig) => {\n    if (minimalHiddenSubsections.has(section.id)) {\n        return false;\n    }`,
    ],
    [
        'export const getIsSectionAvailable = (section: SectionConfig) => {',
        `const minimalHiddenSections = new Set(${JSON.stringify(hiddenSections)});\n\nexport const getIsSectionAvailable = (section: SectionConfig) => {\n    if (minimalHiddenSections.has(section.to)) {\n        return false;\n    }`,
    ],
]);

// 5. Mobile and desktop app promotions, and Proton's selling points on sign-up ("Email,
//    calendar, password manager, and VPN included", "Join over 100 million people").
patch('applications/account/src/app/public-app/single-signup-v2/Step1.tsx', 'benefits box on sign-up', [
    ['const hasBenefits = !hasUserStep;', 'const hasBenefits = false;'],
]);
hide(
    'packages/components/containers/account/authenticatorPromotion/AuthenticatorPromotionBanner.tsx',
    'Proton Authenticator promotion',
    /const AuthenticatorPromotionBanner = \(\{[\s\S]*?\}\) => \{/
);
patch('applications/drive/src/app/legacy/components/layout/header/DriveHeaderPrivate.tsx', 'get the apps button', [
    ['downloadAppButton={<DownloadAppButton />}', 'downloadAppButton={null}'],
]);
patch('applications/drive/src/app/modals/DriveOnboardingModal/useDriveOnboardingModalState.ts', 'app steps in onboarding', [
    ['showDesktopAppStep && [', 'false && ['],
    ['[MobileAppStep, MobileAppStepButtons],', '/* minimal: no mobile app step */'],
]);

patch('applications/drive/src/app/photos/PhotosWithAlbums/EmptyPhotos.tsx', 'app store badges', [
    [/"mt-10 mb-4 flex items-center justify-center gap-5"(\s*data-testid="photos-empty-page:mobile-apps")/, '"hidden"$1'],
]);

// 6. Calendar: the Calendar app (applications/calendar) and the calendar parts of the settings
//    (packages/calendar-settings, packages/settings/src/containers/calendar, which the Account app
//    renders). Proton's other products, plans, offers, app promotions, Zoom, Proton Meet and the
//    booking pages are taken out; features that only Proton's plans gate (more than 3 calendars,
//    event colors, sharing a calendar) are turned on, since the server has no plans.
//
//    What the server must do for the features left on, and switches for the ones it may not have:
//    - more calendars: the client now allows MAX_CALENDARS_PAID (25) for everyone; the server's
//      own limit (plan.go MaxCalendars = 100) must not be lower.
//    - event colors: the server must store and return the Color of an event (and accept it on
//      import) instead of dropping it for accounts without "paid Mail".
//    - sharing with members (calendarFeatures.sharing): /calendar/v1/{id}/members and
//      /invitations, and the share invitation flow. The settings subpage of a calendar loads both
//      lists for every owned calendar, so they must at least answer with empty lists.
//    - share links (calendarFeatures.shareLinks): /calendar/v1/{id}/urls and a public ICS feed.
//    - public holidays (calendarFeatures.holidays): /calendar/v1/directory?Type=2 and joining
//      a country's holidays calendar (the server computes the holidays).
//    - calendars from a URL (calendarFeatures.subscriptions): the server fetches and syncs an
//      outside ICS feed.
const calendarFeatures = { sharing: true, shareLinks: true, holidays: true, subscriptions: true };

// 6a. Offers, plans and promotions around the app, the referral drawer app and Easy Switch.
patch('applications/calendar/src/app/containers/calendar/CalendarContainerView.tsx', 'offers, app banner, referral and Easy Switch', [
    ['<SmartBanner app={APPS.PROTONCALENDAR} />', '{/* minimal: no app store banner */}'],
    ['<OfferTopBanner />', '{/* minimal: no offers */}'],
    ['upsellButton={offerNavbarItem ?? (!isBookingActive && <TopNavbarUpsell app={APPS.PROTONCALENDAR} />)}', 'upsellButton={null}'],
    ['<ReferralAppButton aria-expanded={isAppInView(DRAWER_NATIVE_APPS.REFERRAL, appInView)} />,', '/* minimal: no referral drawer app */'],
    ['importDropdown={<ContactsTabImportDropdown />}', 'importDropdown={null}'],
]);
// Trial ended, cancellation reminder, light labelling, NPS survey and offers. An empty list still
// tells the app that no startup modal is open (it waits for that before its own prompts).
patch('applications/calendar/src/app/containers/calendar/CalendarStartupModals.tsx', 'startup modals: offers, trials and NPS survey', [
    ['return [trialEndedModal, reminderModal, lightLabellingFeatureModal, netPromoterScoreModal, offerModal];', 'return [];'],
]);
patch('applications/calendar/src/app/components/drawer/CalendarQuickSettings.tsx', 'download the apps in quick settings', [
    ['<DrawerDownloadApps />', '{/* minimal: no app downloads */}'],
]);
patch('packages/settings/src/containers/calendar/routes.ts', 'Get the apps and Zoom integration settings', [
    ['available: !isElectronMail,', 'available: false,'],
    ['(isZoomIntegrationEnabled || isProtonMeetIntegrationEnabled) && canDisableIntegrations,', 'false,'],
]);
patch('packages/settings/src/containers/calendar/CalendarImportSection.tsx', 'import from Google (Easy Switch)', [
    ['{!isImporterInMaintenance && (', '{false && !isImporterInMaintenance && ('],
]);

// 6b. Video conferencing: Zoom needs Proton's OAuth app and Proton Meet is Proton's service. The
//     whole row of the event form goes (its hooks fetch the Zoom token and Meet links); a meeting
//     link already in an event is still shown in the event's details.
patch('applications/calendar/src/app/components/eventModal/EventForm.tsx', 'Zoom and Meet row in the event form', [
    [/\{canEditSharedEventData && \((\s*)<RowVideoConference/, '{false && canEditSharedEventData && ($1<RowVideoConference'],
]);
patch('packages/calendar-video-conferencing/zoomIntegration/VideoConferenceToggle.tsx', 'Zoom setting', [
    ['const isZoomEnabled = !isZoomIntegrationDisabled;', 'const isZoomEnabled = false && !isZoomIntegrationDisabled;'],
]);
patch('packages/calendar-video-conferencing/protonMeetIntegration/useProtonMeetIntegration.ts', 'Proton Meet links in events', [
    ["const isMeetVideoConferenceEnabled = useFlag('NewScheduleOption');", "const isMeetVideoConferenceEnabled = useFlag('NewScheduleOption') && false;"],
]);
patch('packages/calendar-settings/settings/useIsMeetVideoConferenceEnabled.ts', 'auto-add Meet links setting', [
    ['return isNewScheduleOptionEnabled && hasMeetProductAccess;', 'return false && isNewScheduleOptionEnabled && hasMeetProductAccess;'],
]);
patch('applications/calendar/src/app/hooks/useProtonMeetSpotlight.tsx', 'try Proton Meet spotlight', [
    ['const spotlightEnabled = showProtonMeetSpotlight && meetSpotlightType;', 'const spotlightEnabled = false && showProtonMeetSpotlight && meetSpotlightType;'],
]);
// The Account app's settings router: the calendar "Integrations" and the organization's video
// conferencing pages follow these two.
patch('applications/account/src/app/private-app/MainContainer.tsx', 'Zoom and Meet integration settings', [
    ["const isZoomIntegrationDisabled = useFlag('ZoomIntegrationDisabled');", "const isZoomIntegrationDisabled = useFlag('ZoomIntegrationDisabled') || true;"],
    ["const isProtonMeetIntegrationEnabled = useFlag('NewScheduleOption');", "const isProtonMeetIntegrationEnabled = useFlag('NewScheduleOption') && false;"],
]);

// 6c. Booking pages: a paid Proton feature (Mail or Meet plans) with public pages served by
//     Proton. Every unleash toggle is off on this server, so the "Disabled" kill switches are
//     off too and the feature would show without this.
patch('applications/calendar/src/app/containers/bookings/useBookingsAvailability.tsx', 'booking pages', [
    ['return !calendarBookingsDisabled;', 'return false && !calendarBookingsDisabled;'],
]);
patch('packages/calendar/bookings/store/internalBookingSlice.ts', 'no booking pages request', [
    ["if (extraArgument.unleashClient?.isEnabled('CalendarBookingsDisabled')) {", "if (true || extraArgument.unleashClient?.isEnabled('CalendarBookingsDisabled')) {"],
]);
patch('packages/calendar/bookings/store/internalBookingActions.ts', 'no booking page creation', [
    ["if (thunkExtra.extra.unleashClient.isEnabled('CalendarBookingsDisabled')) {", "if (true || thunkExtra.extra.unleashClient.isEnabled('CalendarBookingsDisabled')) {"],
]);
patch('applications/calendar/src/app/bookings/components/BookingPage/BookingPage.tsx', 'public booking pages', [
    ['if (calendarExternalBookingsDisabled) {', 'if (true || calendarExternalBookingsDisabled) {'],
]);

// 6d. Paid-plan gates turned on. Free Proton accounts get 3 calendars and the upgrade prompts
//     ("upgrade to a Mail paid plan"); here everyone gets the paid limit, and the prompts that
//     remain when it's reached say "remove an existing one" and link to the calendar settings.
patch('packages/calendar/calendarLimits.ts', 'calendar limit without plans', [
    ['const maxPersonalCalendars = isFreeUser ? MAX_CALENDARS_FREE : MAX_CALENDARS_PAID;', 'const maxPersonalCalendars = MAX_CALENDARS_PAID;'],
    ['const maxCalendars = isFreeUser ? MAX_CALENDARS_FREE : MAX_CALENDARS_PAID;', 'const maxCalendars = MAX_CALENDARS_PAID;'],
    ['const addNewCalendarText = isFreeUser', 'const addNewCalendarText = false && isFreeUser'],
]);
patch('packages/calendar-settings/CalendarLimitReachedModal.tsx', 'upgrade button when the limit is reached', [
    ['const submitButtonPath = isFreeUser ? upgradeLink', 'const submitButtonPath = false && isFreeUser ? upgradeLink'],
    ['const submitButtonText = isFreeUser ?', 'const submitButtonText = false && isFreeUser ?'],
]);
patch('packages/calendar-settings/settings/MyCalendarsSection.tsx', 'upgrade card when the limit is reached', [
    ['const isCalendarsLimitReachedNode = isFreeUser ? (', 'const isCalendarsLimitReachedNode = false && isFreeUser ? ('],
]);
patch('packages/calendar-settings/settings/OtherCalendarsSection.tsx', 'upgrade card when the limit is reached', [
    ['const isCalendarsLimitReachedNode = isFreeUser ? (', 'const isCalendarsLimitReachedNode = false && isFreeUser ? ('],
]);

// Event colors: free accounts see the calendar's color and an upsell when they pick one.
patch('applications/calendar/src/app/components/eventModal/inputs/EventColorSelect.tsx', 'event colors without plans', [
    ['const eventColorToShow = user.hasPaidMail ? model.color : undefined;', 'const eventColorToShow = true || user.hasPaidMail ? model.color : undefined;'],
    ['if (user.hasPaidMail) {', 'if (true || user.hasPaidMail) {'],
]);
patch('applications/calendar/src/app/components/events/getEventInformation.ts', 'event colors without plans', [
    ['const eventColor = hasPaidMail ? tmpData', 'const eventColor = true || hasPaidMail ? tmpData'],
]);
patch('applications/calendar/src/app/containers/calendar/search/CalendarSearchViewDayEvents.tsx', 'event colors without plans', [
    ['return hasPaidMail && eventColor ? eventColor', 'return (true || hasPaidMail) && eventColor ? eventColor'],
]);
patch('applications/calendar/src/app/containers/calendar/InteractiveCalendarView.tsx', 'event colors kept on duplicate', [
    ['shouldDropColor: isDuplication && !hasPaidMail,', 'shouldDropColor: false && isDuplication && !hasPaidMail,'],
]);
patch('packages/calendar-settings/importModal/ImportModal.tsx', 'event colors kept on import', [
    ['canImportEventColor: hasPaidMail,', 'canImportEventColor: true || hasPaidMail,'],
]);

// Sharing a calendar with other users of the server (and the "Upgrade to share" card).
if (calendarFeatures.sharing) {
    patch('applications/calendar/src/app/containers/calendar/CalendarSidebarListItem.tsx', 'share a calendar without plans', [
        ['{isPersonalCalendar && isOwnedCalendar && user.hasPaidMail && (', '{isPersonalCalendar && isOwnedCalendar && (true || user.hasPaidMail) && ('],
    ]);
    patch('packages/calendar-settings/settings/CalendarShareSection.tsx', 'share a calendar without plans', [
        ['const { hasPaidMail } = user;', 'const hasPaidMail = true;'],
    ]);
} else {
    patch('packages/calendar-settings/settings/CalendarSubpage.tsx', 'calendar sharing', [
        ['{isOwner && isPersonalCalendar && addresses && (', '{false && isOwner && isPersonalCalendar && addresses && ('],
    ]);
}
if (calendarFeatures.shareLinks) {
    // The feed is served by this server (calendar_links.go), under the /api of whichever app
    // shows the link (Calendar, or the Account app's calendar settings), not calendar.proton.me.
    patch('packages/calendar/sharing/shareUrl/shareUrl.ts', 'share links point at this server', [
        [
            'const baseURL = `https://calendar.proton.me/api/calendar/v1/url/${urlID}/calendar.ics`;',
            'const baseURL = `${window.location.origin}/api/calendar/v1/url/${urlID}/calendar.ics`;',
        ],
    ]);
} else {
    patch('packages/calendar-settings/settings/CalendarShareSection.tsx', 'share links', [
        ['<CalendarShareUrlSection calendar={calendar} />', '{/* minimal: no share links */}'],
    ]);
}

// 6e. Calendars from outside the server.
if (!calendarFeatures.holidays) {
    patch('applications/calendar/src/app/containers/calendar/sidebar/MyCalendars.tsx', 'public holidays', [
        [/<DropdownMenuButton\s+className="text-left"\s+onClick=\{handleAddHolidaysCalendar\}\s*>[\s\S]*?<\/DropdownMenuButton>/, ''],
    ]);
    patch('packages/calendar-settings/settings/OtherCalendarsSection.tsx', 'public holidays', [
        [/<Button\s+color="norm"\s+data-testid="calendar-setting-page:add-holidays-calendar"[\s\S]*?<\/Button>/, ''],
    ]);
    patch('applications/calendar/src/app/containers/setup/CalendarSetupContainer.tsx', 'no holidays calendar on first start', [
        ['if (hasHolidaysCalendarToGenerate) {', 'if (false && hasHolidaysCalendarToGenerate) {'],
    ]);
}
if (!calendarFeatures.subscriptions) {
    patch('applications/calendar/src/app/containers/calendar/sidebar/MyCalendars.tsx', 'calendars from a URL', [
        [/<DropdownMenuButton\s+className="text-left"\s+onClick=\{handleCreateSubscribedCalendar\}\s*>[\s\S]*?<\/DropdownMenuButton>/, ''],
    ]);
    patch('packages/calendar-settings/settings/OtherCalendarsSection.tsx', 'calendars from a URL', [
        [/<Button\s+color="norm"\s+data-testid="calendar-setting-page:add-calendar"[\s\S]*?<\/Button>/, ''],
    ]);
}

// 7. Coherence: pages and links Proton built for its other products, or for proton.me, that lead
//    nowhere on a vaultdrive server.
// 7a. Sign-up: the Mail, Calendar and Docs sign-ups sell "vaultdrive Mail" and ask for a
//    username@<domain> address; every sign-up is Drive's. Drive's keeps signing up with a username
//    (no mailbox comes with it), under a plainer label.
patch('applications/account/src/app/public-app/PublicAppMainRoutes.tsx', 'every sign-up is Drive\'s', [
    [
        /(\n(\s*)<Route\s+path=\{\[\s*ACCOUNT_PATHS\.SIGNUP,)/,
        (m, all, indent) =>
            // A full page load: the app picks the sign-up's product from the first address it opens.
            `\n${indent}<Route\n${indent}    exact\n${indent}    path={[ACCOUNT_PATHS.SIGNUP, ACCOUNT_PATHS.MAIL_SIGNUP, ACCOUNT_PATHS.MAIL_SIGNUP_B2B, ACCOUNT_PATHS.CALENDAR_SIGNUP, ACCOUNT_PATHS.CALENDAR_SIGNUP_B2B, ACCOUNT_PATHS.DOCS_SIGNUP]}\n${indent}    render={() => {\n${indent}        window.location.replace(window.location.pathname.replace(/(\\/(mail|calendar|docs))?\\/signup(\\/business)?\\/?$/, '/drive/signup') + window.location.search + window.location.hash);\n${indent}        return null;\n${indent}    }}\n${indent}/>${all}`,
    ],
]);
patch('applications/account/src/app/public-app/helper.ts', 'sign-up links go to Drive\'s sign-up', [
    ['return { path: ACCOUNT_PATHS.MAIL_SIGNUP, params };', 'return { path: ACCOUNT_PATHS.DRIVE_SIGNUP, params };'],
    ['return { path: ACCOUNT_PATHS.CALENDAR_SIGNUP, params };', 'return { path: ACCOUNT_PATHS.DRIVE_SIGNUP, params };'],
    ['return { path: ACCOUNT_PATHS.DOCS_SIGNUP, params };', 'return { path: ACCOUNT_PATHS.DRIVE_SIGNUP, params };'],
]);
patch('applications/account/src/app/public-app/single-signup-v2/AccountStepDetails.tsx', 'username sign-up is not a "new encrypted email address"', [
    ["c('Action').t`Get a new encrypted email address`", "c('vd:Signup').t`Sign up with a username instead`"],
    // Its hint promised Mail and "all services" with an address.
    [/\s*<Info\s+buttonTabIndex=\{-1\}\s+className="ml-2"[\s\S]*?\/>/, ''],
]);
// 7b. Sign in with QR code needs Proton's mobile apps ("open the vaultdrive Mail app").
patch('applications/account/src/app/public-app/helper.ts', 'no QR sign-in link', [
    ['signinAnotherDevice: `${prefix}${ACCOUNT_PATHS.SIGN_IN_WITH_ANOTHER_DEVICE}`,', "signinAnotherDevice: '',"],
]);
patch('applications/account/src/app/public-app/sign-in/SigninHelpContainer.tsx', 'no QR sign-in on the help page', [
    [/<Link\s[^>]*?to=\{paths\.signinAnotherDevice\}[\s\S]*?<\/Link>/, '{/* minimal: no QR sign-in */}'],
]);
patch('applications/account/src/app/public-app/PublicAppMainRoutes.tsx', 'QR sign-in page goes to sign-in', [
    ['<SignInWithAnotherDeviceContainer />', '<Redirect to={ACCOUNT_PATHS.LOGIN} />'],
]);
// 7c. Footers: "Version 5.999.999" is the build tool's placeholder, and Terms and Privacy policy
//    point at <domain>/legal/..., pages a vaultdrive server doesn't have.
patch('applications/account/src/app/public-app/layout/LayoutFooter.tsx', 'no Terms, Privacy or version in the footer', [
    [/\n(\s*)<div className="text-center m-0 pt-4 pb-0 sm:pb-4 shrink-0">[\s\S]*?\n\1<\/div>/, ''],
]);
patch('applications/account/src/app/public-app/layout/Layout.tsx', 'no version on phones', [
    [/<p\s+data-testid="layout-footer:version-text"[\s\S]*?<\/p>/, ''],
]);
patch('applications/account/src/app/public-app/single-signup-v2/Step1.tsx', 'no terms sentence on sign-up', [
    [/const terms = \(\s*<div className="mt-4 text-sm text-center">[\s\S]*?<\/div>\s*\);/, 'const terms = null;'],
]);
hide('packages/components/components/version/AppVersion.tsx', 'no version in the sidebars', /const AppVersion = \([^)]*\) => \{/);
// 7d. The logo on the sign-in pages linked to <domain>/<app>, Proton's product pages; it is a plain logo.
patch('applications/account/src/app/public-app/layout/Layout.tsx', 'logo is not a link', [
    [/\{hasDecoration \? \(\s*<Href/, (m) => m.replace('hasDecoration', 'false')],
]);
// 7e. Documents are made in the office suite; Proton Docs opens the documents people already
//    have, from Drive, and is not listed in the app switcher.
patch('packages/components/containers/app/AppsDropdown.tsx', 'Docs not in the app switcher', [
    [
        ['        const isNgc = useIsNgc();\n', '        const isNgc = useIsNgc();\n        availableApps = availableApps.filter((name) => name !== APPS.PROTONDOCS);\n'],
        // The Docs pin has no useIsNgc.
        ['        const { APP_NAME } = useConfig();\n\n        if (availableApps.length <= 1) {', '        const { APP_NAME } = useConfig();\n        availableApps = availableApps.filter((name) => name !== APPS.PROTONDOCS);\n\n        if (availableApps.length <= 1) {'],
    ],
]);

// 7f. The email code at sign-up goes to the address typed on the form: the verification step shows
//    that address, read-only, instead of asking for one again. (The server checks it too: a code
//    only verifies the address it was sent to, internal/server/email_verify.go.)
patch('applications/account/src/app/public-app/signup/signupActions/handleCreateUser.ts', 'remember the address being signed up', [
    ['                            Email: signupType !== SignupType.BringYourOwnEmail ? email : undefined,', '                            Email: signupType !== SignupType.BringYourOwnEmail ? ((globalThis as any).vdSignupEmail = email) : undefined,'],
]);
patch('packages/components/containers/api/humanVerification/EmailMethodForm.tsx', 'sign-up code goes to the address on the form', [
    ['    const [email, setEmail] = useState(defaultEmail);', '    const signupEmail: string = (globalThis as any).vdSignupEmail || \'\';\n    const [email, setEmail] = useState(signupEmail || defaultEmail);'],
    ['                disableChange={loading}\n                autoFocus', '                disableChange={loading}\n                readOnly={!!signupEmail}\n                autoFocus={!signupEmail}'],
]);

console.log(`minimal: ${applied} patches applied, ${warnings} warnings`);
