// vaultdrive: Calendar's welcome, one plain screen in FSS words (Ledger). It replaces Proton's
// "Welcome to Proton Calendar" picture and its generic steps (theme, other apps, organization):
// Drive has the guided start, so Calendar only says what is true of its data, once.
// Every sentence is checked against the code:
//   - title, description, location are in SHARED_ENCRYPTED_FIELDS (packages/shared/lib/calendar/
//     constants.ts): encrypted by the client to the calendar key before upload;
//   - start, end, repeats (dtstart, dtend, rrule, exdate) are signed only and the server stores them
//     in clear to query by date and answer free/busy (docs/calendar.md, calendar_busy.go);
//   - a calendar is shared only through its members, invitations and links, set in its settings.
// Copied by web/scripts/calendar-look.mjs over applications/calendar/src/app/components/onboarding.
import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';
import { ledgerHost } from '@proton/components/components/ledger/LedgerHostChip';
import OnboardingModal from '@proton/components/containers/onboarding/OnboardingModal';
import OnboardingStep from '@proton/components/containers/onboarding/OnboardingStep';
import type { OnboardingStepRenderCallback } from '@proton/components/containers/onboarding/interface';
import { dateLocale } from '@proton/shared/lib/i18n';

interface Props {
    showGenericSteps?: boolean;
    onDone?: () => void;
    open?: boolean;
}

const helpHref = () => {
    const ar = (dateLocale?.code || '').startsWith('ar');
    const host = typeof window === 'undefined' ? '' : window.location.host.replace(/^calendar\./, 'drive.');
    return `${typeof window === 'undefined' ? 'https:' : window.location.protocol}//${host}/help/${ar ? 'ar/' : ''}`;
};

const CalendarOnboardingModal = ({ showGenericSteps: _ignored, ...props }: Props) => {
    const host = ledgerHost();
    const hostValue = (
        <span className="ledger-v" key="host">
            {host}
        </span>
    );
    return (
        <OnboardingModal {...props} hideDiscoverApps hideOrganizationSetup hideThemeSetup size="medium">
            {[
                ({ onNext }: OnboardingStepRenderCallback) => (
                    <OnboardingStep>
                        <div className="vd-cal-welcome" data-testid="vd-calendar-welcome">
                            <h1 className="ledger-page-title vd-cal-welcome-title">{c('vd:Calendar')
                                .t`Your organization's calendar`}</h1>
                            <p className="vd-cal-welcome-lead">
                                {c('vd:Calendar').jt`Plan meetings with your colleagues. Your calendars are kept on ${hostValue}.`}
                            </p>
                            <div className="ledger-rule" />
                            <dl className="vd-cal-welcome-facts">
                                <div>
                                    <dt>{c('vd:Calendar').t`Encrypted on this device`}</dt>
                                    <dd>
                                        {c('vd:Calendar')
                                            .t`Event titles, descriptions and locations are encrypted before they leave this device. The server stores them but cannot read them.`}
                                    </dd>
                                </div>
                                <div>
                                    <dt>{c('vd:Calendar').t`Times are readable by the server`}</dt>
                                    <dd>
                                        {c('vd:Calendar')
                                            .t`Start and end times and repeats are not encrypted, so the server can find events by date and show when you are busy.`}
                                    </dd>
                                </div>
                                <div>
                                    <dt>{c('vd:Calendar').t`You choose who sees each calendar`}</dt>
                                    <dd>
                                        {c('vd:Calendar')
                                            .t`You decide who a calendar is shared with, and you can see and change that in its settings.`}
                                    </dd>
                                </div>
                            </dl>
                            <footer className="vd-cal-welcome-footer flex flex-nowrap items-center gap-4">
                                <a className="vd-cal-welcome-help" href={helpHref()} target="_blank" rel="noopener">
                                    {c('vd:Calendar').t`How Calendar works`}
                                </a>
                                <span className="flex-1" />
                                <Button color="norm" onClick={onNext} data-testid="vd-calendar-welcome-start">
                                    {c('vd:Calendar').t`Open Calendar`}
                                </Button>
                            </footer>
                        </div>
                    </OnboardingStep>
                ),
            ]}
        </OnboardingModal>
    );
};

export default CalendarOnboardingModal;
