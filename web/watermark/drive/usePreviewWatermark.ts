// vaultdrive: watermarks in Drive's file preview (docs/watermark.md, "Web client").
//  - Images and PDFs are stamped before they are shown, so the browser's own "save image", PDF
//    download and PDF print buttons carry the watermark too.
//  - Everything else (text, video, audio, office files, the thumbnail while loading) gets the
//    overlay, which also prints.
//  - The view is reported once per file, and a print when the page is printed.
//  - An exempt owner sees a labelled sample on screen (docs/watermark.md, "Owner sample").
import { type RefObject, useEffect, useRef, useState } from 'react';

import { c } from 'ttag';

import {
    type Overlay,
    type Watermark,
    canStamp,
    mountOverlay,
    stampFile,
} from '@proton/components/containers/vdWatermark/sdk';

import { report, watermarkFor } from './watermark';

type Contents = Uint8Array<ArrayBuffer>[] | undefined;

export function usePreviewWatermark({
    nodeUid,
    fileName,
    mimeType,
    contents,
    rootRef,
}: {
    nodeUid: string;
    fileName?: string;
    mimeType?: string;
    contents: Contents;
    rootRef: RefObject<HTMLDivElement>;
}): { contents: Contents; stamping: boolean } {
    const [wm, setWm] = useState<Watermark>();
    const [stamped, setStamped] = useState<{ src: Contents; out: Contents }>();

    useEffect(() => {
        let alive = true;
        setWm(undefined);
        void watermarkFor(nodeUid).then((w) => alive && setWm(w));
        return () => {
            alive = false;
        };
    }, [nodeUid]);

    const type = (mimeType || '').toLowerCase();
    const surface = wm && (['preview', 'download', 'print'] as const).find((s) => wm.applies(s));
    const stampable = !!surface && !!contents && canStamp(type);

    useEffect(() => {
        if (!wm || !surface || !stampable || !contents || stamped?.src === contents) {
            return;
        }
        let alive = true;
        void stampFile(wm, surface, contents, type, fileName || '').then(async (r) => {
            const out = r.watermarked ? [new Uint8Array(await r.data.arrayBuffer())] : contents;
            if (alive) {
                setStamped({ src: contents, out: out as Contents });
            }
        });
        return () => {
            alive = false;
        };
    }, [wm, surface, stampable, contents, type, fileName]);

    const ready = stampable && stamped?.src === contents;
    const burnt = ready && stamped?.out !== contents;

    // The overlay: on screen for previews, on paper for prints, unless the file itself is stamped.
    const overlay = useRef<Overlay>();
    const screen = !!wm?.applies('preview');
    const print = !!wm?.applies('print');
    useEffect(() => {
        const root = rootRef.current;
        if (!wm || burnt || (!screen && !print) || !root) {
            return;
        }
        const host = root.querySelector<HTMLElement>(':scope > .flex.flex-nowrap.flex-1') ?? root;
        overlay.current = mountOverlay(host, wm.lines(fileName || ''), wm.policy, { screen, print });
        return () => {
            overlay.current?.destroy();
            overlay.current = undefined;
        };
    }, [wm, burnt, screen, print, fileName, rootRef.current]);

    // The owner is exempt, but sees a labelled sample on screen so they can tell what others see.
    // Never stamped into the file and never printed.
    const sample = wm && !screen && !print && wm.ownerSample?.applies('preview') ? wm.ownerSample : undefined;
    useEffect(() => {
        const root = rootRef.current;
        if (!sample || !root) {
            return;
        }
        const host = root.querySelector<HTMLElement>(':scope > .flex.flex-nowrap.flex-1') ?? root;
        const layer = mountOverlay(host, sample.lines(fileName || ''), sample.policy, { screen: true, print: false });
        const note = document.createElement('div');
        note.className = 'vd-watermark-sample-note';
        note.dataset.testid = 'watermark-owner-sample';
        note.textContent = c('vd:Watermark')
            .t`Watermark sample: people you share with see this, with their own details. You don't, as the owner.`;
        Object.assign(note.style, {
            position: 'absolute',
            insetBlockStart: '0.75rem',
            insetInlineStart: '50%',
            transform: 'translateX(-50%)',
            zIndex: '3',
            padding: '0.375rem 0.75rem',
            borderRadius: '999px',
            background: 'rgba(0, 0, 0, 0.72)',
            color: '#fff',
            fontSize: '0.8125rem',
            pointerEvents: 'none',
            maxInlineSize: '90%',
            textAlign: 'center',
        });
        host.appendChild(note);
        return () => {
            layer.destroy();
            note.remove();
        };
    }, [sample, fileName, rootRef.current]);

    // One view per file, once its contents are shown.
    const reported = useRef<string>();
    useEffect(() => {
        if (wm && contents && reported.current !== nodeUid) {
            reported.current = nodeUid;
            report(nodeUid, 'view', screen);
        }
    }, [wm, contents, nodeUid, screen]);

    useEffect(() => {
        if (!wm) {
            return;
        }
        const onPrint = () => report(nodeUid, 'print', print);
        window.addEventListener('beforeprint', onPrint);
        return () => window.removeEventListener('beforeprint', onPrint);
    }, [wm, nodeUid, print]);

    if (!wm) {
        // Nothing is shown before the policy is known.
        return { contents: undefined, stamping: true };
    }
    if (stampable) {
        return ready ? { contents: stamped!.out, stamping: false } : { contents: undefined, stamping: true };
    }
    return { contents, stamping: false };
}
