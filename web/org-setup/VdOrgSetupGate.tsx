// vaultdrive: the organization's administrator finishes its setup before anything else. The
// organization's key is what lets people join and share with each other; in Proton it hides
// behind an optional "Enable multi-user support" button, here it is the first thing an
// administrator of a new organization sees in the Account app, and cannot be put off. The same
// steps as that button (SetupOrganizationSection.tsx): the password, then
// SetupOrganizationModal, which makes the key in the browser (the server never sees it).
//
// Placed next to SetupOrganizationModal in @proton/organization by web/scripts/org-setup.mjs,
// and shown by the Account app's MainContainer.
import { c } from 'ttag';

import { setupUser } from '@proton/account/addresses/actions';
import { useOrganization } from '@proton/account/organization/hooks';
import { useUser } from '@proton/account/user/hooks';
import { Button } from '@proton/atoms/Button/Button';
import useModalState from '@proton/components/components/modalTwo/useModalState';
import { useModalTwoPromise } from '@proton/components/components/modalTwo/useModalTwo';
import Prompt from '@proton/components/components/prompt/Prompt';
import AuthModal, { type AuthModalResult } from '@proton/components/containers/password/AuthModal';
import useErrorHandler from '@proton/components/hooks/useErrorHandler';
import useLoading from '@proton/hooks/useLoading';
import { useDispatch } from '@proton/redux-shared-store/sharedProvider';
import { unlockPasswordChanges } from '@proton/shared/lib/api/user';
import type { APP_NAMES } from '@proton/shared/lib/constants';

import SetupOrganizationModal from './SetupOrganizationModal';
import VdOrgSetupSteps from './VdOrgSetupSteps';
import { needsOrgSetup } from './vdOrgSetup';

const VdOrgSetupGate = ({ app }: { app: APP_NAMES }) => {
    const [user] = useUser();
    const [organization] = useOrganization();
    const dispatch = useDispatch();
    const [loading, withLoading] = useLoading();
    const errorHandler = useErrorHandler();
    const [setupProps, setSetup, renderSetup] = useModalState();
    const [authModal, showAuthModal] = useModalTwoPromise<undefined, AuthModalResult>();

    if (!needsOrgSetup(user, organization)) {
        return null;
    }

    const name = organization?.Name || '';

    const handleSetup = () => {
        const run = async () => {
            const authResult = await showAuthModal();
            if (user.isPrivate && !user.Keys.length && authResult.type === 'srp') {
                await dispatch(setupUser({ password: authResult.credentials.password, app }));
            }
            setSetup(true);
        };
        withLoading(run()).catch(errorHandler);
    };

    return (
        <>
            {authModal(({ onResolve, onReject, ...props }) => (
                <AuthModal
                    {...props}
                    scope="password"
                    config={unlockPasswordChanges()}
                    onCancel={onReject}
                    onSuccess={onResolve}
                />
            ))}
            {renderSetup && <SetupOrganizationModal {...setupProps} />}
            {!setupProps.open && (
                <Prompt
                    open
                    disableCloseOnEscape
                    disableCloseWhenClickOutside
                    className="vd-setup-prompt"
                    data-testid="vd-org-setup"
                    title={c('vd:OrgSetup').t`Finish setting up ${name}`}
                    buttons={[
                        <Button color="norm" loading={loading} onClick={handleSetup} data-testid="vd-org-setup:start">
                            {c('vd:OrgSetup').t`Create the organization key`}
                        </Button>,
                    ]}
                >
                    <p className="mt-0">{c('vd:OrgSetup').t`You are the administrator of ${name}.`}</p>
                    <p className="mb-0">
                        {c('vd:OrgSetup')
                            .t`Setup takes six steps. The first comes before anything else: the organization's encryption key. It is made in your browser with your password, the server keeps it only in locked form, and it takes a few seconds.`}
                    </p>
                    <VdOrgSetupSteps />
                    <p className="mb-0 color-weak text-sm">
                        {c('vd:OrgSetup').t`The other steps wait for you on the organization's Overview page.`}
                    </p>
                </Prompt>
            )}
        </>
    );
};

export default VdOrgSetupGate;
