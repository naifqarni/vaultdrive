// vaultdrive: the seats card on Organization > Users (web/fss-parts/README.md), instead of Proton's
// "You are currently using N of your M available user licenses" and "Get more licenses" (Proton's
// checkout). Seats come from the server's plan (internal/server/org_plan.go, MaxMembers, set by
// the server operator); nobody buys them in the app, so the card names who to ask.
// Copied by web/scripts/fss-parts.mjs to packages/components/components/fss.
import { c, msgid } from 'ttag';

import { useOrganization } from '@proton/account/organization/hooks';

export const FssSeatsIntro = () => {
    const [organization] = useOrganization();
    const max = organization?.MaxMembers || 0;
    const used = organization?.UsedMembers || 0;
    if (!max) {
        return <p className="m-0">{c('vd:Parts').t`Add, remove and manage the accounts in your organization.`}</p>;
    }
    const share = Math.min(100, Math.round((used / max) * 100));
    return (
        <div className="fss-seats" data-testid="fss-seats">
            <div className="fss-seats-head">
                <span className="fss-seats-count">
                    {c('vd:Parts').ngettext(msgid`${used} of ${max} seat in use`, `${used} of ${max} seats in use`, max)}
                </span>
                <span className="fss-seats-ask">{c('vd:Parts').t`For more seats, contact your FSS provider.`}</span>
            </div>
            <div
                className="fss-seats-meter"
                role="meter"
                aria-valuemin={0}
                aria-valuemax={max}
                aria-valuenow={used}
                aria-label={c('vd:Parts').t`Seats in use`}
            >
                <span style={{ inlineSize: `${share}%` }} />
            </div>
        </div>
    );
};
