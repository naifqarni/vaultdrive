// vaultdrive: the organization's watermark, in the Account app's organization settings.
// GET/PUT /drive/v2/organization/watermark, docs/watermark.md.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import Checkbox from '@proton/components/components/input/Checkbox';
import Toggle from '@proton/components/components/toggle/Toggle';

import { WatermarkEditor, watermarkHonestyNote, useWatermarkStyles } from './WatermarkEditor';
import { type WatermarkPolicy, normalizePolicy } from './sdk/core.ts';

export const OrgWatermarkSection = () => {
    useWatermarkStyles();
    const api = useApi();
    const { createNotification } = useNotifications();
    const [policy, setPolicy] = useState<WatermarkPolicy & { Locked?: boolean }>();
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState('');

    useEffect(() => {
        api<{ Policy: WatermarkPolicy & { Locked?: boolean } }>({ url: 'drive/v2/organization/watermark', method: 'get', silence: true })
            .then((r) => setPolicy({ ...normalizePolicy(r.Policy), Locked: !!r.Policy.Locked }))
            .catch((e) => setError(e?.data?.Error || c('vd:Watermark').t`Watermarks are not available on this server.`));
    }, []);

    if (error) {
        return <p className="color-weak">{error}</p>;
    }
    if (!policy) {
        return <CircleLoader />;
    }

    const save = async (next = policy) => {
        setSaving(true);
        try {
            const r = await api<{ Policy: WatermarkPolicy & { Locked?: boolean } }>({
                url: 'drive/v2/organization/watermark',
                method: 'put',
                data: { Policy: next },
            });
            setPolicy({ ...normalizePolicy(r.Policy), Locked: !!r.Policy.Locked });
            createNotification({ text: c('vd:Watermark').t`Organization watermark saved` });
        } finally {
            setSaving(false);
        }
    };

    return (
        <div data-testid="org-watermark">
            <p className="color-weak mt-0 mb-4">
                {c('vd:Watermark')
                    .t`Stamp files your organization shares with the name of the person viewing them. People who manage a shared item can change its watermark, unless you lock it.`}
            </p>
            <div className="flex items-center gap-3 mb-4">
                <Toggle
                    id="vd-wm-org-enabled"
                    checked={policy.Enabled}
                    loading={saving}
                    onChange={(e) => {
                        const next = { ...policy, Enabled: e.target.checked };
                        setPolicy(next);
                        if (!e.target.checked) {
                            void save(next);
                        }
                    }}
                />
                <label htmlFor="vd-wm-org-enabled" className="text-semibold">{c('vd:Watermark').t`Watermark shared files`}</label>
            </div>
            {policy.Enabled && (
                <>
                    <WatermarkEditor value={policy} onChange={(p) => setPolicy({ ...p, Locked: policy.Locked })}>
                        <div className="flex flex-column gap-2 mb-2">
                            <Checkbox id="vd-wm-locked" checked={!!policy.Locked} onChange={(e) => setPolicy({ ...policy, Locked: e.target.checked })}>
                                {c('vd:Watermark').t`Lock: shared items can't change or turn off the watermark`}
                            </Checkbox>
                            <Checkbox id="vd-wm-owner" checked={!!policy.IncludeOwner} onChange={(e) => setPolicy({ ...policy, IncludeOwner: e.target.checked })}>
                                {c('vd:Watermark').t`Also show it to the owner of the file`}
                            </Checkbox>
                        </div>
                    </WatermarkEditor>
                    <p className="vd-wm-note">{watermarkHonestyNote()}</p>
                    <Button color="norm" loading={saving} onClick={() => save()} data-testid="org-watermark-save">
                        {c('vd:Watermark').t`Save`}
                    </Button>
                </>
            )}
        </div>
    );
};

export default OrgWatermarkSection;
