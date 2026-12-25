// vaultdrive: the organization admin notice (Calm Teal, TEAL-SPEC.md: the admin band becomes a
// notice). At the top of every organization admin page of the Account app: it names the
// organization, says in one true line what admins can and cannot open, and links to the log (wording from the
// security review's ui-security-claims.md, checked against the server: Owners sign in as a
// managed member (authAsMember, org_admin.go); User Admins hold the organization key, which reaches
// managed members' keys (org_roles.go, org_members.go), and can approve a device for them
// (auth_devices.go); sign-in and device approval are audited and email the member; private
// members' keys are out of every admin's reach).
// Copied by web/scripts/admin-look.mjs to packages/components/components/ledger. The look is
// web/admin-look/admin-look.scss. Presentation only: no data, encryption or API logic.
import { createContext, useContext } from 'react';

import { c } from 'ttag';

import SettingsLink from '../link/SettingsLink';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import { localeCode } from '@proton/shared/lib/i18n';

/** Set by the organization settings router: the organization's name, or '' outside admin pages. */
export const LedgerAdminContext = createContext<{ admin: boolean; name: string }>({ admin: false, name: '' });

export const useLedgerAdmin = () => useContext(LedgerAdminContext);

const helpHref = () => {
    const ar = (localeCode || '').startsWith('ar');
    return getAppHref(`/help/${ar ? 'ar/' : ''}security/identity-and-access.html`, APPS.PROTONDRIVE);
};

export const LedgerAdminBand = () => {
    const { admin, name } = useLedgerAdmin();
    if (!admin) {
        return null;
    }
    return (
        <div className="ledger-admin-band" role="note">
            <svg className="ledger-admin-band-icon" width="16" height="16" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
                <circle cx="8" cy="8" r="6.5" fill="none" stroke="currentColor" strokeWidth="1.2" />
                <path d="M8 7v4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
                <circle cx="8" cy="4.9" r=".8" fill="currentColor" />
            </svg>
            <span className="ledger-admin-band-text">
                {name ? (
                    <>
                        {c('vd:Ledger').t`You're an administrator of`} <bdi>{name}</bdi>.{' '}
                    </>
                ) : null}
                {c('vd:Ledger')
                    .t`Admins manage accounts and policies. Owners, and user admins who hold the organization key, can open the files of accounts the organization manages. Opening such an account or approving a device for it is logged and the member is emailed. Private members stay out of reach.`}{' '}
                <SettingsLink className="ledger-admin-band-link" path="/activity-monitor">
                    {c('vd:Ledger').t`View the log`}
                </SettingsLink>
                <span aria-hidden="true"> · </span>
                <a className="ledger-admin-band-link" href={helpHref()} target="_blank" rel="noopener noreferrer">
                    {c('vd:Ledger').t`What admins can see`}
                </a>
            </span>
        </div>
    );
};

export default LedgerAdminBand;
