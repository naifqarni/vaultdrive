// Talking to the server: read the policy that applies to an item and report
// views, downloads and prints. The transport is the caller's, so the SDK
// works with any HTTP client and any way of signing requests (the Proton web
// apps pass their own api function).

import {
    type Surface,
    type Viewer,
    type WatermarkPolicy,
    type WatermarkResponse,
    applies,
    normalizePolicy,
    renderTemplate,
    templateValues,
} from './core.ts';

/** Sends a JSON request to the API, relative to its root (no /api prefix). */
export type Transport = (req: { method: 'GET' | 'POST'; path: string; body?: unknown }) => Promise<unknown>;

/** Where the item is: a signed-in user's link, or a public link's. */
export type ItemRef = { volumeId: string; linkId: string } | { token: string; linkId?: string };

export type AccessAction = 'view' | 'download' | 'print';

export interface Watermark {
    policy: WatermarkPolicy;
    viewer: Viewer;
    source: 'org' | 'share' | 'none';
    /** The caller owns the drive and the policy leaves owners out. */
    exempt: boolean;
    /** Whether to draw on a surface. */
    applies(surface: Surface): boolean;
    /** The text to draw, one string per line. */
    lines(fileName?: string): string[];
    /**
     * For an exempt owner, what others see, to show as a clearly labelled sample on screen. Never
     * burn it into files or prints.
     */
    ownerSample?: Watermark;
}

const enc = encodeURIComponent;

function basePath(item: ItemRef): string {
    return 'token' in item
        ? `drive/urls/${enc(item.token)}/watermark`
        : `drive/v2/volumes/${enc(item.volumeId)}/links/${enc(item.linkId)}/watermark`;
}

export function toWatermark(res: WatermarkResponse): Watermark {
    const policy = normalizePolicy(res.Watermark?.Policy);
    const viewer = res.Viewer;
    const sample = res.Watermark?.Exempt ? res.Watermark.OwnerSample : undefined;
    return {
        ownerSample: sample
            ? toWatermark({ Watermark: { Policy: sample, Source: res.Watermark.Source, ShareID: res.Watermark.ShareID, Exempt: false }, Viewer: viewer })
            : undefined,
        policy,
        viewer,
        source: res.Watermark?.Source ?? 'none',
        exempt: !!res.Watermark?.Exempt,
        applies: (surface) => applies(policy, surface),
        lines: (fileName = '') => renderTemplate(policy.Template, templateValues(viewer, fileName)),
    };
}

/** No watermark: what a client uses when the server has none to give. */
export const NO_WATERMARK: Watermark = toWatermark({
    Watermark: { Policy: { Enabled: false }, Source: 'none', ShareID: '', Exempt: false },
    Viewer: { Email: '', DisplayName: '', Anonymous: true, IP: '', Time: 0 },
});

export class WatermarkClient {
    private transport: Transport;
    private cache = new Map<string, { at: number; value: Promise<Watermark> }>();
    /** How long a policy is reused, in milliseconds. */
    ttl = 60_000;

    constructor(transport: Transport) {
        this.transport = transport;
    }

    /**
     * The watermark for an item. A server without watermark support (404 or
     * an unknown route) means no watermark, so clients work against any
     * Proton-compatible server.
     */
    get(item: ItemRef): Promise<Watermark> {
        const linkId = 'token' in item ? (item.linkId ?? '') : item.linkId;
        const path = basePath(item) + ('token' in item && linkId ? `?LinkID=${enc(linkId)}` : '');
        const hit = this.cache.get(path);
        if (hit && Date.now() - hit.at < this.ttl) {
            return hit.value;
        }
        const value = this.transport({ method: 'GET', path })
            .then((res) => toWatermark(res as WatermarkResponse))
            .catch((e: unknown) => {
                this.cache.delete(path);
                if (isMissingRoute(e)) {
                    return NO_WATERMARK;
                }
                throw e;
            });
        this.cache.set(path, { at: Date.now(), value });
        return value;
    }

    /** Records a view, download or print in the owner's audit log. Never throws. */
    async report(item: ItemRef, action: AccessAction, watermarked: boolean): Promise<void> {
        const body: Record<string, unknown> = { Action: action, Watermarked: watermarked };
        if ('token' in item && item.linkId) {
            body.LinkID = item.linkId;
        }
        try {
            await this.transport({ method: 'POST', path: basePath(item) + '/events', body });
        } catch {
            // Reporting is best effort: a failed report must not block the file.
        }
    }
}

function isMissingRoute(e: unknown): boolean {
    const status = (e as { status?: number })?.status;
    return status === 404 || status === 405;
}
