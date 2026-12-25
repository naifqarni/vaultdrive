// vaultdrive: the organization admin band (Ledger, decision 5: privilege is drawn, not coloured).
// A 32px ink band at the top of every organization admin page of the Account app, naming the
// organization and saying in one true line what admins can and cannot open (wording from the
// security review's ui-security-claims.md, checked against the server: Owners sign in as a
// managed member (authAsMember, org_admin.go); User Admins hold the organization key, which reaches
// managed members' keys (org_roles.go, org_members.go), and can approve a device for them
// (auth_devices.go); sign-in and device approval are audited and email the member; private
// members' keys are out of every admin's reach).
// Copied by web/scripts/admin-look.mjs to packages/components/components/ledger. The look is
// web/admin-look/admin-look.scss. Presentation only: no data, encryption or API logic.
import { createContext, useContext } from 'react';

import { c } from 'ttag';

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
            <span className="ledger-admin-band-role">
                <b>{c('vd:Ledger').t`Organization admin`}</b>
                {name && (
                    <>
                        <span aria-hidden="true"> · </span>
                        <bdi>{name}</bdi>
                    </>
                )}
            </span>
            <span className="ledger-admin-band-text">
                {c('vd:Ledger')
                    .t`Admins manage accounts and policies. Owners, and user admins who hold the organization key, can open the files of accounts the organization manages. Opening such an account or approving a device for it is logged and the member is emailed. Private members stay out of reach.`}
            </span>
            <a className="ledger-admin-band-link" href={helpHref()} target="_blank" rel="noopener noreferrer">
                {c('vd:Ledger').t`What admins can see`}
            </a>
        </div>
    );
};

export default LedgerAdminBand;
