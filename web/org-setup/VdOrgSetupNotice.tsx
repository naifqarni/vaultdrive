// vaultdrive: in Drive, an organization's administrator who has not finished its setup is sent
// to finish it first (the organization's key, made in the Account app by VdOrgSetupGate.tsx).
// Until then nobody else can join, so Drive says so instead of opening as if all were ready.
// Unlike the Account app's prompt it can be put off for the rest of the browser session
// ("Later"): the key is made in the Account app, and Drive's own files work without it.
//
// Placed in @proton/components by web/scripts/org-setup.mjs, and shown by Drive's
// MainContainer.
import { useState } from 'react';

import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';

import { useOrganization } from '@proton/account/organization/hooks';
import { useUser } from '@proton/account/user/hooks';
import { ButtonLike } from '@proton/atoms/Button/ButtonLike';
import Prompt from '@proton/components/components/prompt/Prompt';
import useAuthentication from '@proton/components/hooks/useAuthentication';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';

import VdOrgSetupSteps from './VdOrgSetupSteps';
import { needsOrgSetup } from './vdOrgSetup';

const LATER = 'vd-org-setup-later';

const VdOrgSetupNotice = () => {
    const [later, setLater] = useState(() => {
        try {
            return sessionStorage.getItem(LATER) === '1';
        } catch {
            return false;
        }
    });
    const [user] = useUser();
    const [organization] = useOrganization();
    const authentication = useAuthentication();

    if (later || !needsOrgSetup(user, organization)) {
        return null;
    }

    const name = organization?.Name || '';
    const href = getAppHref('/', APPS.PROTONACCOUNT, authentication.localID);

    return (
        <Prompt
            open
            disableCloseOnEscape
            disableCloseWhenClickOutside
            className="vd-setup-prompt"
            data-testid="vd-org-setup-notice"
            title={c('vd:OrgSetup').t`Finish setting up ${name}`}
            buttons={[
                <ButtonLike as="a" color="norm" href={href} data-testid="vd-org-setup-notice:go">
                    {c('vd:OrgSetup').t`Set up the organization`}
                </ButtonLike>,
                <Button
                    data-testid="vd-org-setup-notice:later"
                    onClick={() => {
                        try {
                            sessionStorage.setItem(LATER, '1');
                        } catch {}
                        setLater(true);
                    }}
                >
                    {c('vd:OrgSetup').t`Later`}
                </Button>,
            ]}
        >
            <p className="mt-0">{c('vd:OrgSetup').t`You are the administrator of ${name}.`}</p>
            <p className="mb-0">
                {c('vd:OrgSetup')
                    .t`Before your team can join, create the organization's encryption key in your account settings. It takes a few seconds, and the rest of the setup follows there.`}
            </p>
            <VdOrgSetupSteps />
        </Prompt>
    );
};

export default VdOrgSetupNotice;
