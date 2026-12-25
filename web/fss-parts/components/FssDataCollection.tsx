// vaultdrive: Settings > Privacy > Data collection (web/fss-parts/README.md). Proton's two switches
// ("Collect anonymous usage diagnostics", "Send crash reports") changed nothing here, so the card
// states what is true instead, each line checked against the code:
//   - Error reports: web/build.sh empties the Sentry address compiled into each app (no_sentry), so
//     no crash report is sent to any outside service.
//   - Usage statistics and bug reports go to this server's /api only, which accepts and drops them
//     (internal/server/account_settings.go "Bug reports and metrics are accepted and dropped",
//     compat.go, web_bootstrap.go "Client-side usage metrics: accepted and dropped").
//   - The audit log records security actions (sign-ins, sharing, member changes) by ID, never by
//     file name (internal/server/audit.go).
// Copied by web/scripts/fss-parts.mjs to packages/components/components/fss.
import { c } from 'ttag';

import { ledgerHost } from '../ledger/LedgerHostChip';

export const FssDataCollectionStatement = () => {
    const host = ledgerHost();
    const hostValue = (
        <span className="ledger-v" key="host">
            {host}
        </span>
    );
    return (
        <div className="fss-statement" data-testid="fss-data-collection">
            <dl className="fss-statement-list">
                <div className="fss-statement-row">
                    <dt>{c('vd:Parts').t`Usage statistics`}</dt>
                    <dd>{c('vd:Parts').jt`The apps send them only to ${hostValue}, which discards them without storing them.`}</dd>
                </div>
                <div className="fss-statement-row">
                    <dt>{c('vd:Parts').t`Crash reports`}</dt>
                    <dd>{c('vd:Parts').t`Not sent anywhere. The apps on this server are built without an error-reporting service.`}</dd>
                </div>
                <div className="fss-statement-row">
                    <dt>{c('vd:Parts').t`Outside companies`}</dt>
                    <dd>{c('vd:Parts').t`None. No usage data from these apps goes to an outside company.`}</dd>
                </div>
                <div className="fss-statement-row">
                    <dt>{c('vd:Parts').t`Audit log`}</dt>
                    <dd>
                        {c('vd:Parts')
                            .t`Sign-ins, sharing changes, and file views, downloads and prints in the apps are recorded for your organization, with the device's network address. Entries name files by ID: file names are encrypted and never in the log.`}
                    </dd>
                </div>
            </dl>
            <p className="fss-statement-foot">{c('vd:Parts').t`There is nothing to turn on or off here.`}</p>
        </div>
    );
};
