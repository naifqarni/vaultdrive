// Test vectors for the parts every client must implement the same way:
// policy normalisation, the template and the layout. Ports for iOS and
// Android should run these same vectors.
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { DEFAULT_POLICY, applies, layout, normalizePolicy, renderTemplate, templateValues } from '../src/core.ts';
import { NO_WATERMARK, WatermarkClient, toWatermark } from '../src/client.ts';

const viewer = { Email: 'carol@example.test', DisplayName: 'Carol', Anonymous: false, IP: '203.0.113.7', Time: 1765400000 };

test('template values come from the server clock in UTC', () => {
    const v = templateValues(viewer, 'q3.pdf');
    assert.equal(v.date, '2025-12-10');
    assert.equal(v.time, '20:53 UTC');
    assert.equal(v.datetime, '2025-12-10 20:53 UTC');
    assert.equal(v.email, 'carol@example.test');
    assert.equal(v.name, 'Carol');
    assert.equal(v.user, 'carol@example.test');
    assert.equal(v.file, 'q3.pdf');
});

test('templates', () => {
    const v = templateValues(viewer, 'q3.pdf');
    assert.deepEqual(renderTemplate('{email} · {date} {time} · {ip}', v), ['carol@example.test · 2025-12-10 20:53 UTC · 203.0.113.7']);
    assert.deepEqual(renderTemplate('Confidential\n{name} ({file})', v), ['Confidential', 'Carol (q3.pdf)']);
    // Unknown placeholders stay; doubled braces are literal.
    assert.deepEqual(renderTemplate('{nope} {{email}}', v), ['{nope} {email}']);
    // Separators left by empty values are dropped, and so are empty lines.
    const anon = templateValues({ ...viewer, Anonymous: true, Email: '', DisplayName: '' });
    assert.equal(anon.user, 'Anonymous');
    assert.deepEqual(renderTemplate('{email} · {date} · {ip}', anon), ['2025-12-10 · 203.0.113.7']);
    assert.deepEqual(renderTemplate('{email}\n{user}', anon), ['Anonymous']);
    assert.deepEqual(renderTemplate('a |  | b', anon), ['a | b']);
    // Hyphens are text, not separators.
    assert.deepEqual(renderTemplate('{date} - x', v), ['2025-12-10 - x']);
});

test('normalising clamps and fills in', () => {
    const p = normalizePolicy({ Enabled: true, Opacity: 5, FontSize: 2, Angle: -400, Color: 'red', Spacing: 0, Template: 'a\nb\nc\nd' });
    assert.equal(p.Opacity, 1);
    assert.equal(p.FontSize, 8);
    assert.equal(p.Angle, -90);
    assert.equal(p.Color, DEFAULT_POLICY.Color);
    assert.equal(p.Spacing, 0.5);
    assert.equal(p.Template, 'a\nb\nc');
    assert.deepEqual(p.Apply, { Preview: true, Download: true, Print: true });
    assert.equal(normalizePolicy(null).Enabled, false);
    assert.equal(normalizePolicy({ Color: '#ABCDEF' }).Color, '#abcdef');
});

test('applies', () => {
    const p = normalizePolicy({ Enabled: true, Template: 'x', Apply: { Preview: true, Download: false, Print: true } });
    assert.equal(applies(p, 'preview'), true);
    assert.equal(applies(p, 'download'), false);
    assert.equal(applies(p, 'print'), true);
    assert.equal(applies({ ...p, Template: '  ' }, 'preview'), false);
    assert.equal(applies({ ...p, Enabled: false }, 'preview'), false);
});

test('layout covers the surface', () => {
    const p = normalizePolicy({ Enabled: true, FontSize: 16, Angle: -30, Spacing: 1.5 });
    const place = layout(800, 600, p, 1, 300, 1);
    assert.equal(place.fontPx, 16);
    assert.equal(place.lineHeight, 20);
    assert.ok(Math.abs(place.angle - (-30 * Math.PI) / 180) < 1e-12);
    // Vector: the grid's origin is the center.
    assert.ok(place.centers.some((c) => Math.abs(c.x - 400) < 1e-9 && Math.abs(c.y - 300) < 1e-9));
    assert.ok(place.centers.length >= 10 && place.centers.length <= 60, `${place.centers.length} repetitions`);
    // Every 100-pixel cell of the surface is near a repetition.
    for (let x = 50; x < 800; x += 100) {
        for (let y = 50; y < 600; y += 100) {
            const d = Math.min(...place.centers.map((c) => Math.hypot(c.x - x, c.y - y)));
            assert.ok(d < 260, `no text near ${x},${y}: ${d}`);
        }
    }
    // Twice the scale, the same picture twice as large.
    const big = layout(1600, 1200, p, 2, 600, 1);
    assert.equal(big.centers.length, place.centers.length);
});

test('client: policy, cache, missing routes, reports', async () => {
    const calls: Array<{ method: string; path: string; body?: unknown }> = [];
    const client = new WatermarkClient(async (req) => {
        calls.push(req);
        if (req.path.includes('missing')) {
            throw Object.assign(new Error('not found'), { status: 404 });
        }
        if (req.method === 'POST') {
            throw new Error('offline');
        }
        return {
            Watermark: { Policy: { Enabled: true, Template: '{email}', Apply: { Preview: true, Download: false, Print: true } }, Source: 'org', ShareID: '', Exempt: false },
            Viewer: viewer,
        };
    });
    const wm = await client.get({ volumeId: 'v', linkId: 'l' });
    assert.equal(calls[0].path, 'drive/v2/volumes/v/links/l/watermark');
    assert.equal(wm.applies('preview'), true);
    assert.equal(wm.applies('download'), false);
    assert.deepEqual(wm.lines(), ['carol@example.test']);
    await client.get({ volumeId: 'v', linkId: 'l' });
    assert.equal(calls.length, 1, 'cached');
    await client.get({ token: 'TOK', linkId: 'x y' });
    assert.equal(calls[1].path, 'drive/urls/TOK/watermark?LinkID=x%20y');
    assert.equal(await client.get({ volumeId: 'missing', linkId: 'l' }), NO_WATERMARK);
    await client.report({ token: 'TOK', linkId: 'f' }, 'download', true); // does not throw
    assert.deepEqual(calls.at(-1), { method: 'POST', path: 'drive/urls/TOK/watermark/events', body: { Action: 'download', Watermarked: true, LinkID: 'f' } });
});

test('an exempt owner gets a sample, never a watermark', () => {
    const owner_ = { Email: 'alice@example.com', DisplayName: 'Alice', Anonymous: false, IP: '203.0.113.7', Time: 1765400000 };
    const owner = toWatermark({
        Watermark: { Policy: { Enabled: false }, Source: 'share', ShareID: 's', Exempt: true, OwnerSample: { Enabled: true, Template: 'CONFIDENTIAL {email}' } },
        Viewer: owner_,
    });
    assert.equal(owner.applies('preview'), false);
    assert.equal(owner.ownerSample?.applies('preview'), true);
    assert.deepEqual(owner.ownerSample?.lines(), ['CONFIDENTIAL alice@example.com']);
    const other = toWatermark({ Watermark: { Policy: { Enabled: true }, Source: 'org', ShareID: '', Exempt: false, OwnerSample: { Enabled: true } }, Viewer: owner_ });
    assert.equal(other.ownerSample, undefined);
});
