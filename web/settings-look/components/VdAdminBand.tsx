// vaultdrive: the band on every Organization page of the Account app (web/scripts/settings-look.mjs).
// Privilege is drawn, not coloured: a 32px ink band says that the person acts as an administrator
// of the organization and that what they do here is recorded. Both are true of the server: the
// organization's admin routes are listed in internal/server/audit.go (members, roles, policies,
// sharing, keys, and member.admin_sign_in for opening a member's account), and the organization's
// administrators read that log under Activity monitor (docs/admin.md).
import { Link } from 'react-router-dom';

import { c } from 'ttag';

interface Props {
    /** The organization's name, when known. */
    name?: string;
    /** The Activity monitor page, when the administrator can open it. */
    activityHref?: string;
}

const VdAdminBand = ({ name, activityHref }: Props) => {
    const org = name || c('vd:Settings').t`your organization`;
    return (
        <div className="vd-admin-band" role="note" data-testid="vd-admin-band">
            <span className="vd-admin-band-who">
                {/* translator: the organization's name follows, as in "Administrator · Acme" */}
                <b>{c('vd:Settings').t`Administrator`}</b>
                <span aria-hidden="true"> · </span>
                <bdi>{org}</bdi>
            </span>
            <span className="vd-admin-band-what">
                {c('vd:Settings')
                    .t`Changes you make here, and any opening of a member's account, are recorded in the organization's log.`}
            </span>
            {activityHref ? (
                <Link className="vd-admin-band-link" to={activityHref}>
                    {c('vd:Settings').t`View the log`}
                </Link>
            ) : null}
        </div>
    );
};

export default VdAdminBand;
