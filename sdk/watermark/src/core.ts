// Core of the vaultdrive watermark SDK: the policy model, the template
// language and the tile layout. Everything here is pure (no DOM, no network),
// so iOS and Android ports can translate it line by line and must give the
// same results; the test vectors in test/core.test.ts pin them down.
// The standard itself is docs/watermark.md.

export const WATERMARK_VERSION = 1;

/** Where a watermark is drawn. */
export type Surface = 'preview' | 'download' | 'print';

export interface WatermarkPolicy {
    Version: number;
    Enabled: boolean;
    /** Text with placeholders, at most 3 lines and 200 characters. */
    Template: string;
    /** 0.02 to 1. */
    Opacity: number;
    /** Text size in CSS pixels at 1x (points for PDFs), 8 to 96. */
    FontSize: number;
    /** Degrees, -90 to 90. Negative rises to the right. */
    Angle: number;
    /** #RRGGBB. */
    Color: string;
    /** Gap between repetitions, in multiples of the text size, 0.5 to 4. */
    Spacing: number;
    Apply: { Preview: boolean; Download: boolean; Print: boolean };
    IncludeOwner?: boolean;
}

export interface Viewer {
    Email: string;
    DisplayName: string;
    Anonymous: boolean;
    /** The viewer's address as the server saw it. */
    IP: string;
    /** Server time, Unix seconds. */
    Time: number;
}

/** The server's answer to GET .../watermark. */
export interface WatermarkResponse {
    Watermark: {
        Policy: Partial<WatermarkPolicy>;
        Source: 'org' | 'share' | 'none';
        ShareID: string;
        Exempt: boolean;
        /** For an exempt owner: the policy others see, to show as a sample. */
        OwnerSample?: Partial<WatermarkPolicy>;
    };
    Viewer: Viewer;
}

export const DEFAULT_POLICY: WatermarkPolicy = {
    Version: WATERMARK_VERSION,
    Enabled: false,
    Template: '{email} · {date} {time} · {ip}',
    Opacity: 0.18,
    FontSize: 16,
    Angle: -30,
    Color: '#808080',
    Spacing: 1.5,
    Apply: { Preview: true, Download: true, Print: true },
    IncludeOwner: false,
};

const clamp = (v: unknown, lo: number, hi: number, dflt: number): number => {
    const n = typeof v === 'number' && Number.isFinite(v) ? v : dflt;
    return Math.min(hi, Math.max(lo, n));
};

/**
 * Fills in missing fields with the defaults and clamps the rest into range,
 * so a client never draws something unreadable or invisible because of a
 * bad value. Fields of a newer version are ignored.
 */
export function normalizePolicy(p: Partial<WatermarkPolicy> | null | undefined): WatermarkPolicy {
    const src = p ?? {};
    const apply = src.Apply ?? DEFAULT_POLICY.Apply;
    const lines = String(src.Template ?? DEFAULT_POLICY.Template)
        .replace(/\r\n?/g, '\n')
        .split('\n')
        .slice(0, 3);
    return {
        Version: WATERMARK_VERSION,
        Enabled: src.Enabled === true,
        Template: Array.from(lines.join('\n')).slice(0, 200).join(''),
        Opacity: clamp(src.Opacity, 0.02, 1, DEFAULT_POLICY.Opacity),
        FontSize: Math.round(clamp(src.FontSize, 8, 96, DEFAULT_POLICY.FontSize)),
        Angle: Math.round(clamp(src.Angle, -90, 90, DEFAULT_POLICY.Angle)),
        Color: /^#[0-9a-fA-F]{6}$/.test(String(src.Color)) ? String(src.Color).toLowerCase() : DEFAULT_POLICY.Color,
        Spacing: clamp(src.Spacing, 0.5, 4, DEFAULT_POLICY.Spacing),
        Apply: { Preview: apply.Preview !== false, Download: apply.Download !== false, Print: apply.Print !== false },
        IncludeOwner: src.IncludeOwner === true,
    };
}

/** Whether a watermark must be drawn on a surface. */
export function applies(policy: WatermarkPolicy, surface: Surface): boolean {
    if (!policy.Enabled || !policy.Template.trim()) {
        return false;
    }
    return surface === 'preview' ? policy.Apply.Preview : surface === 'download' ? policy.Apply.Download : policy.Apply.Print;
}

export interface TemplateValues {
    email: string;
    name: string;
    user: string;
    ip: string;
    date: string;
    time: string;
    datetime: string;
    file: string;
    [key: string]: string;
}

const pad = (n: number) => String(n).padStart(2, '0');

/**
 * The placeholder values for a viewer. Dates and times are UTC and come from
 * the server's clock, so every client prints the same thing for the same
 * view. fileName is the decrypted name, which only the client knows.
 */
export function templateValues(viewer: Viewer, fileName = ''): TemplateValues {
    const d = new Date((viewer.Time || 0) * 1000);
    const date = `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
    const time = `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())} UTC`;
    const name = viewer.Anonymous ? 'Anonymous' : viewer.DisplayName || viewer.Email;
    const email = viewer.Anonymous ? '' : viewer.Email;
    return {
        email,
        name,
        user: viewer.Anonymous ? 'Anonymous' : email || name,
        ip: viewer.IP || '',
        date,
        time,
        datetime: `${date} ${time}`,
        file: fileName,
    };
}

/**
 * Renders a template into its lines. {name} placeholders are replaced from
 * values; an unknown placeholder stays as written; {{ and }} are a literal
 * brace. Separators left dangling by an empty value (" ·  · ") are tidied.
 */
export function renderTemplate(template: string, values: TemplateValues): string[] {
    const out = template.replace(/\{\{|\}\}|\{([a-z]+)\}/g, (m, key?: string) => {
        if (m === '{{') {
            return '{';
        }
        if (m === '}}') {
            return '}';
        }
        return key !== undefined && Object.prototype.hasOwnProperty.call(values, key) ? values[key] : m;
    });
    return out
        .split('\n')
        .map(tidyLine)
        .filter((l) => l.length > 0);
}

/** Drops separators (·, •, |) left without text on one side. */
function tidyLine(line: string): string {
    const parts = line.split(/(\s*[·•|]\s*)/);
    let out = '';
    let sep = '';
    for (let i = 0; i < parts.length; i++) {
        if (i % 2 === 1) {
            if (out) {
                sep = parts[i].trim();
            }
            continue;
        }
        const seg = parts[i].trim();
        if (!seg) {
            continue;
        }
        out += out ? ` ${sep} ${seg}` : seg;
        sep = '';
    }
    return out.replace(/\s{2,}/g, ' ');
}

export interface Placement {
    /** Text size in output pixels. */
    fontPx: number;
    /** Line height in output pixels. */
    lineHeight: number;
    /** Rotation in radians (canvas direction: positive turns clockwise). */
    angle: number;
    /** Centers of every repetition of the text block, in output pixels. */
    centers: Array<{ x: number; y: number }>;
}

/**
 * Where the text block repeats on a surface of width × height output
 * pixels. scale converts the policy's CSS pixels to output pixels. blockW is
 * the width of the widest line, measured at fontPx. The grid is laid out in
 * the rotated frame with a half-step offset on every other row, then turned
 * about the surface's center, and only centers whose block can touch the
 * surface are kept.
 */
export function layout(width: number, height: number, policy: WatermarkPolicy, scale: number, blockW: number, lines: number): Placement {
    const fontPx = policy.FontSize * scale;
    const lineHeight = fontPx * 1.25;
    const blockH = lineHeight * Math.max(1, lines);
    const gap = policy.Spacing * fontPx * 2;
    const stepX = Math.max(1, blockW + gap);
    const stepY = Math.max(1, blockH + gap);
    const angle = (policy.Angle * Math.PI) / 180;
    const cx = width / 2;
    const cy = height / 2;
    const reach = Math.hypot(width, height) / 2 + Math.max(stepX, stepY);
    const cos = Math.cos(angle);
    const sin = Math.sin(angle);
    const margin = Math.hypot(blockW, blockH) / 2;
    const centers: Array<{ x: number; y: number }> = [];
    const rows = Math.ceil(reach / stepY);
    const cols = Math.ceil(reach / stepX) + 1;
    for (let r = -rows; r <= rows; r++) {
        const off = (Math.abs(r) % 2) * (stepX / 2);
        for (let c = -cols; c <= cols; c++) {
            const gx = c * stepX + off;
            const gy = r * stepY;
            const x = cx + gx * cos - gy * sin;
            const y = cy + gx * sin + gy * cos;
            if (x > -margin && x < width + margin && y > -margin && y < height + margin) {
                centers.push({ x, y });
            }
        }
    }
    return { fontPx, lineHeight, angle, centers };
}

/** The font stack the reference clients draw with. */
export const FONT_FAMILY = 'system-ui, -apple-system, "Segoe UI", Roboto, "Noto Sans", "Noto Sans Arabic", Arial, sans-serif';

export function fontFor(px: number): string {
    return `600 ${Math.round(px * 100) / 100}px ${FONT_FAMILY}`;
}

/** #RRGGBB to [r, g, b]. */
export function rgb(color: string): [number, number, number] {
    const n = parseInt(color.slice(1), 16);
    return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}
