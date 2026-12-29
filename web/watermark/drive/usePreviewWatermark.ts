// vaultdrive: watermarks in Drive's file preview (docs/watermark.md, "Web client").
//  - Images and PDFs are stamped before they are shown, so the browser's own "save image", PDF
//    download and PDF print buttons carry the watermark too.
//  - Everything else (text, video, audio, office files, the thumbnail while loading) gets the
//    overlay, which also prints.
//  - The view is reported once per file, and a print when the page is printed.
//  - An exempt owner sees a labelled sample on screen (docs/watermark.md, "Owner sample").
import { type RefObject, useEffect, useRef, useState } from 'react';


import {
    type Overlay,
    type Watermark,
    canStamp,
    mountOverlay,
    stampFile,
} from '@proton/components/containers/vdWatermark/sdk';

import { mountOwnerSample, report, watermarkFor } from './watermark';

type Contents = Uint8Array<ArrayBuffer>[] | undefined;

export function usePreviewWatermark({
    nodeUid,
    fileName,
    mimeType,
    contents,
    rootRef,
    streaming = false,
}: {
    nodeUid: string;
    fileName?: string;
    mimeType?: string;
    contents: Contents;
    rootRef: RefObject<HTMLDivElement | null>;
    /** A video played from a stream: shown although `contents` stays empty. */
    streaming?: boolean;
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
    const overlay = useRef<Overlay | undefined>(undefined);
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
        return mountOwnerSample(host, sample, fileName || '');
    }, [sample, fileName, rootRef.current]);

    // A watermarked video stays in the page: fullscreen and picture-in-picture would show the
    // video element alone, without the overlay above it.
    useEffect(() => {
        const root = rootRef.current;
        if (!wm || !screen || !root) {
            return;
        }
        // iOS Safari ignores controlsList and its own video fullscreen fires no fullscreenchange.
        const leaveIOSFullscreen = (e: Event) => (e.target as any)?.webkitExitFullscreen?.();
        const lock = () =>
            root.querySelectorAll('video').forEach((v) => {
                if (v.dataset.vdLocked) {
                    return;
                }
                v.dataset.vdLocked = '1';
                v.setAttribute('controlsList', 'nofullscreen nodownload');
                v.setAttribute('playsinline', '');
                v.disablePictureInPicture = true;
                v.addEventListener('webkitbeginfullscreen', leaveIOSFullscreen);
            });
        lock();
        const observer = new MutationObserver(lock);
        observer.observe(root, { childList: true, subtree: true });
        const onFullscreen = () => {
            // The overlay is on the root or its content row (above); fullscreen on anything inside
            // that row leaves it behind.
            const host = root.querySelector<HTMLElement>(':scope > .flex.flex-nowrap.flex-1') ?? root;
            const fe = document.fullscreenElement;
            if (fe && fe !== root && fe !== host && root.contains(fe)) {
                void document.exitFullscreen().catch(() => {});
            }
        };
        document.addEventListener('fullscreenchange', onFullscreen);
        return () => {
            observer.disconnect();
            document.removeEventListener('fullscreenchange', onFullscreen);
        };
    }, [wm, screen, rootRef.current]);

    // One view per file, once its contents are shown (or its stream starts).
    const reported = useRef<string | undefined>(undefined);
    useEffect(() => {
        if (wm && (contents || streaming) && reported.current !== nodeUid) {
            reported.current = nodeUid;
            report(nodeUid, 'view', screen);
        }
    }, [wm, contents, streaming, nodeUid, screen]);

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
