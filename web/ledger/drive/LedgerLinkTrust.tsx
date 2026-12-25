/**
 * vaultdrive (web/scripts/ledger-drive.mjs): on a shared link's page, what "end-to-end
 * encrypted" means for the person opening it, with the host they can check in the address bar
 * (FINAL.md decision 7). True of every Proton link: the page decrypts in the browser with the key
 * after the "#", and browsers never send that part of an address to the server.
 */
import { c } from 'ttag';

export const LedgerLinkTrust = () => {
    const host = <bdi key="host" dir="ltr" className="ledger-v">{window.location.host}</bdi>;
    return (
        <span className="ledger-link-trust" data-testid="vd-link-trust">
            {c('vd:LedgerDrive')
                .jt`Decrypted in your browser. The key is the part of the link after #, which never reaches ${host}.`}
        </span>
    );
};
