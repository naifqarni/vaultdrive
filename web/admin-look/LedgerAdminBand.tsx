// vaultdrive: the organization admin band (Ledger, decision 5: privilege is drawn, not coloured).
// A 32px ink band at the top of every organization admin page of the Account app, naming the
// organization and saying in one true line what admins can and cannot open (wording from the
// security review's ui-security-claims.md, checked against internal/server/org_admin.go:
// authAsMember is the Owner's alone, refuses private members, is audited and emails the member).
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
                    .t`Admins manage accounts and policies. Only the owner can open an account the organization manages, and each time is logged and the member is emailed. Private members stay out of reach.`}
            </span>
            <a className="ledger-admin-band-link" href={helpHref()} target="_blank" rel="noopener noreferrer">
                {c('vd:Ledger').t`What admins can see`}
            </a>
        </div>
    );
};

export default LedgerAdminBand;
