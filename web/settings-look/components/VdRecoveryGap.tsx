// vaultdrive: the recovery-gap banner above the Users table (web/scripts/settings-look.mjs).
// How many active accounts have neither a recovery phrase nor a recovery file, from
// GET /core/v4/organizations/overview (Security.WithoutRecovery, internal/server/org_overview.go),
// and "Send a reminder", which emails them (POST
// /core/v4/organizations/members/without-recovery/remind, internal/server/org_remind.go: once an
// hour per organization, refused when the server has no email set up; the API's own error
// notification then says why). Nothing is shown when every account can be recovered.
//
// The wording is true for both kinds of member: without a recovery method a forgotten password
// can mean lost files, unless the organization holds a copy of the member's keys (managed members).
import { useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import useLoading from '@proton/hooks/useLoading';
import { IcExclamationTriangleFilled } from '@proton/icons/icons/IcExclamationTriangleFilled';

const OVERVIEW = 'core/v4/organizations/overview';
const REMIND = 'core/v4/organizations/members/without-recovery/remind';

const VdRecoveryGap = () => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [count, setCount] = useState(0);
    const [sending, withSending] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();

    useEffect(() => {
        const ac = new AbortController();
        api<{ Overview?: { Security?: { WithoutRecovery?: number } } }>({ url: OVERVIEW, method: 'get', signal: ac.signal, silence: true })
            .then((res) => setCount(Number(res?.Overview?.Security?.WithoutRecovery) || 0))
            .catch(() => setCount(0));
        return () => ac.abort();
    }, []);

    if (count <= 0) {
        return null;
    }

    const n = count;
    const remind = () =>
        showConfirm({
            title: c('vd:Settings').t`Send a reminder`,
            message: c('vd:Settings').ngettext(
                msgid`An email goes to the ${n} member without a recovery method, asking them to set one up in Settings, Recovery.`,
                `An email goes to the ${n} members without a recovery method, asking them to set one up in Settings, Recovery.`,
                n
            ),
            submitText: c('vd:Settings').t`Send`,
            actionType: 'norm',
            canUndo: true,
            onSubmit: () =>
                withSending(
                    api({ url: REMIND, method: 'post' }).then(() => {
                        createNotification({ text: c('vd:Settings').t`Reminder sent` });
                    })
                ),
        });

    return (
        <>
            {confirmModal}
            <div className="vd-recovery-gap" role="status" data-testid="vd-recovery-gap">
                <IcExclamationTriangleFilled className="vd-recovery-gap-icon shrink-0" aria-hidden="true" />
                <p className="m-0 flex-1">
                    <b>
                        {c('vd:Settings').ngettext(
                            msgid`${n} member has no recovery phrase or recovery file.`,
                            `${n} members have no recovery phrase or recovery file.`,
                            n
                        )}
                    </b>{' '}
                    {c('vd:Settings')
                        .t`If one of them forgets their password, their files may be lost, unless the organization manages their keys.`}
                </p>
                <Button shape="outline" size="small" className="shrink-0" loading={sending} onClick={remind}>
                    {c('vd:Settings').t`Send a reminder`}
                </Button>
            </div>
        </>
    );
};

export default VdRecoveryGap;
