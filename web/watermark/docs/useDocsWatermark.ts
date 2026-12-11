// vaultdrive: watermarks in Proton Docs (docs/watermark.md, "Proton Docs"). Copied into the Docs
// app by web/scripts/watermark-docs.mjs.
//  - The document is shown in the Docs editor's own frame, on another origin, so the watermark is
//    an overlay over that frame. It is not in the document, its prints or its exports.
//  - An exempt owner sees the labelled sample.
//  - The view is reported once per document.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { type ItemRef, WatermarkClient, mountOverlay, mountSample } from '@proton/components/containers/vdWatermark/sdk';

type Meta = { volumeId: string; linkId: string } | { token: string; linkId: string };

/** Returns the ref for the element to draw over: the viewer around the editor's frame. */
export function useDocsWatermark(nodeMeta: Meta): (host: HTMLElement | null) => void {
    const api = useApi();
    const [host, setHost] = useState<HTMLElement | null>(null);
    const key = 'token' in nodeMeta ? `${nodeMeta.token}/${nodeMeta.linkId}` : `${nodeMeta.volumeId}/${nodeMeta.linkId}`;

    useEffect(() => {
        if (!host) {
            return;
        }
        const client = new WatermarkClient(({ method, path, body }) => {
            const [url, query] = path.split('?');
            return api({
                url,
                method: method.toLowerCase(),
                params: query ? Object.fromEntries(new URLSearchParams(query)) : undefined,
                data: body,
                silence: true,
            });
        });
        const item: ItemRef =
            'token' in nodeMeta
                ? { token: nodeMeta.token, linkId: nodeMeta.linkId }
                : { volumeId: nodeMeta.volumeId, linkId: nodeMeta.linkId };
        let destroy: (() => void) | undefined;
        let alive = true;
        void client.get(item).then((wm) => {
            if (!alive) {
                return;
            }
            const screen = wm.applies('preview');
            if (screen || wm.applies('print')) {
                const layer = mountOverlay(host, wm.lines(), wm.policy, { screen, print: wm.applies('print') });
                destroy = () => layer.destroy();
            } else if (wm.ownerSample?.applies('preview')) {
                const layer = mountSample(
                    host,
                    wm.ownerSample.lines(),
                    wm.ownerSample.policy,
                    c('vd:Watermark').t`Watermark sample: people you share with see this, with their own details. You don't, as the owner.`
                );
                destroy = () => layer.destroy();
            }
            void client.report(item, 'view', screen);
        });
        return () => {
            alive = false;
            destroy?.();
        };
    }, [key, host]);
    return setHost;
}
