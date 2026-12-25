// vaultdrive: the storage-full states (web/fss-parts/README.md). There is nothing to buy on an FSS
// server: an administrator raises a member's quota under Organization > Users (the Account app's
// /users-addresses page, PUT /core/v4/members/{id}/quota); a member asks an administrator.
//   - FssStorageCta: the end of the top banner's sentence ("Your storage is 95% full. To keep
//     uploading, free up space or <this>.") instead of "upgrade for more storage".
//   - FssStorageFullBanner: the transfer manager's "Out of storage space" card instead of
//     "Upgrade to get more storage space / Add storage" (Proton's plan selection).
// Copied by web/scripts/fss-parts.mjs to packages/components/components/fss.
import { c } from 'ttag';

import { useUser } from '@proton/account/user/hooks';
import { ButtonLike } from '@proton/atoms/Button/ButtonLike';
import { IcStorage } from '@proton/icons/icons/IcStorage';
import clsx from '@proton/utils/clsx';

import SettingsLink from '../link/SettingsLink';

export const FSS_USERS_PATH = '/users-addresses';

export const FssStorageCta = () => {
    const [user] = useUser();
    if (user?.isAdmin) {
        return (
            <SettingsLink key="fss-storage-cta" className="color-inherit" path={FSS_USERS_PATH}>
                {
                    // translator: end of "Your storage is full. To keep uploading, free up space or raise the quota in Organization › Users."
                    c('vd:Parts').t`raise the quota in Organization › Users`
                }
            </SettingsLink>
        );
    }
    // translator: end of "Your storage is full. To keep uploading, free up space or contact your administrator."
    return <>{c('vd:Parts').t`contact your administrator`}</>;
};

export const FssStorageFullBanner = ({ className, onAction }: { className?: string; onAction?: () => void }) => {
    const [user] = useUser();
    const admin = !!user?.isAdmin;
    return (
        <div className={clsx('fss-storage-full', className)} role="status" data-testid="fss-storage-full">
            <span className="fss-storage-full-icon" aria-hidden="true">
                <IcStorage size={5} />
            </span>
            <div className="fss-storage-full-text">
                <p className="fss-storage-full-title">{c('vd:Parts').t`Out of storage space`}</p>
                <p className="fss-storage-full-desc">
                    {admin
                        ? c('vd:Parts').t`Free up space, or raise the quota in Organization › Users.`
                        : c('vd:Parts').t`Free up space, or contact your administrator for more.`}
                </p>
            </div>
            {admin ? (
                <ButtonLike
                    as={SettingsLink}
                    path={FSS_USERS_PATH}
                    shape="outline"
                    color="weak"
                    size="small"
                    className="shrink-0"
                    onClick={() => onAction?.()}
                >
                    {c('vd:Parts').t`Raise quota`}
                </ButtonLike>
            ) : null}
        </div>
    );
};
