// The Calendar page: Proton Calendar (calendar.<domain>, the same account) inside Drive's own
// shell, next to Conversations in the app bar. A vaultdrive addition, copied into the Drive app
// by web/scripts/calendar-page.mjs.
//
// Calendar runs in a frame from its own host, so Drive and Calendar share no storage. It signs in
// through the Account app like it does on its own (same site, so the same sign-in), and it reads
// the theme and language from the account's settings, the same ones Drive uses. The page lives at
// /cal: /calendar/* on Drive's host is the API (deploy/Caddyfile).
import { useMemo } from 'react';

import { c } from 'ttag';

import useAppTitle from '@proton/components/hooks/useAppTitle';

/** calendar.<domain> for drive.<domain>; a calendar. label in front of anything else. */
export const calendarOrigin = (location: Location = window.location) => {
    const [first, ...rest] = location.hostname.split('.');
    const host = first === 'drive' && rest.length ? ['calendar', ...rest].join('.') : `calendar.${location.hostname}`;
    return `${location.protocol}//${host}${location.port ? `:${location.port}` : ''}`;
};

const CalendarPageContainer = () => {
    const title = c('vd:Calendar').t`Calendar`;
    useAppTitle(title);
    const src = useMemo(() => `${calendarOrigin()}/`, []);
    return (
        <div className="vd-calendar flex flex-column flex-nowrap w-full h-full" data-testid="vd-calendar">
            <iframe
                title={title}
                src={src}
                className="flex-1 w-full border-none"
                allow="clipboard-read; clipboard-write; fullscreen"
                data-testid="vd-calendar-frame"
            />
        </div>
    );
};

export default CalendarPageContainer;
