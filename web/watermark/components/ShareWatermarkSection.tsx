// vaultdrive: the Watermark section of a shared item's settings (Drive's sharing settings dialog).
// PUT /drive/v2/volumes/{volumeID}/links/{linkID}/watermark/settings, docs/watermark.md.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import Checkbox from '@proton/components/components/input/Checkbox';
import Radio from '@proton/components/components/input/Radio';

import { WatermarkEditor, watermarkHonestyNote, useWatermarkStyles } from './WatermarkEditor';
import { DEFAULT_POLICY, type WatermarkPolicy, normalizePolicy } from './sdk/core.ts';

type Mode = 'inherit' | 'custom' | 'off';

interface Settings {
    Mode: Mode;
    Policy: WatermarkPolicy;
    Organization: WatermarkPolicy | null;
    Locked: boolean;
}

export const ShareWatermarkSection = ({ nodeUid }: { nodeUid: string }) => {
    useWatermarkStyles();
    const api = useApi();
    const { createNotification } = useNotifications();
    const [settings, setSettings] = useState<Settings>();
    const [mode, setMode] = useState<Mode>('inherit');
    const [policy, setPolicy] = useState<WatermarkPolicy>({ ...DEFAULT_POLICY, Enabled: true });
    const [saving, setSaving] = useState(false);
    const [unavailable, setUnavailable] = useState(false);
    const [volumeId, linkId] = nodeUid.split('~');
    const url = `drive/v2/volumes/${volumeId}/links/${linkId}/watermark/settings`;

    const load = (s: Settings) => {
        setSettings(s);
        setMode(s.Mode);
        setPolicy(normalizePolicy({ ...s.Policy, Enabled: true }));
    };

    useEffect(() => {
        api<Settings>({ url, method: 'get', silence: true })
            .then(load)
            .catch(() => setUnavailable(true));
    }, [url]);

    if (unavailable) {
        return null; // not shared yet, or a server without watermarks
    }

    const save = async () => {
        setSaving(true);
        try {
            const s = await api<Settings>({ url, method: 'put', data: { Mode: mode, Policy: { ...policy, Enabled: true } } });
            load(s);
            createNotification({ text: c('vd:Watermark').t`Watermark settings saved` });
        } finally {
            setSaving(false);
        }
    };

    const org = settings?.Organization;
    const orgSummary = org?.Enabled
        ? c('vd:Watermark').t`Your organization's watermark: “${org.Template}”`
        : c('vd:Watermark').t`Your organization has no watermark.`;

    return (
        <div data-testid="share-modal-settings-watermarkSection">
            <div className="flex flex-column gap-2 mb-3">
                <span className="text-semibold">{c('vd:Watermark').t`Watermark`}</span>
                <span className="color-weak">{c('vd:Watermark')
                    .t`Show who is looking: the viewer's email, the time and their address across previews, downloads and prints.`}</span>
            </div>
            {!settings ? (
                <CircleLoader />
            ) : settings.Locked ? (
                <p className="color-weak m-0" data-testid="watermark-locked">
                    {c('vd:Watermark').t`Your organization sets the watermark for everything it shares.`} {orgSummary}
                </p>
            ) : (
                <>
                    <div className="flex flex-column gap-2 mb-4" role="radiogroup">
                        <Radio id="vd-wm-mode-inherit" name="vd-wm-mode" checked={mode === 'inherit'} onChange={() => setMode('inherit')}>
                            <span>
                                {c('vd:Watermark').t`Organization default`}
                                <span className="block text-sm color-weak">{orgSummary}</span>
                            </span>
                        </Radio>
                        <Radio id="vd-wm-mode-custom" name="vd-wm-mode" checked={mode === 'custom'} onChange={() => setMode('custom')}>
                            {c('vd:Watermark').t`Custom watermark for this item`}
                        </Radio>
                        <Radio id="vd-wm-mode-off" name="vd-wm-mode" checked={mode === 'off'} onChange={() => setMode('off')}>
                            {c('vd:Watermark').t`No watermark`}
                        </Radio>
                    </div>
                    {mode === 'custom' && (
                        <>
                            <WatermarkEditor value={policy} onChange={setPolicy} />
                            <Checkbox
                                id="vd-wm-share-owner"
                                className="mt-3"
                                checked={!!policy.IncludeOwner}
                                onChange={(e) => setPolicy({ ...policy, IncludeOwner: e.target.checked })}
                            >
                                {c('vd:Watermark').t`Also show it to me, the owner`}
                            </Checkbox>
                        </>
                    )}
                    <p className="vd-wm-note">{watermarkHonestyNote()}</p>
                    <Button color="norm" loading={saving} onClick={save} data-testid="watermark-save">
                        {c('vd:Watermark').t`Save watermark`}
                    </Button>
                </>
            )}
        </div>
    );
};
