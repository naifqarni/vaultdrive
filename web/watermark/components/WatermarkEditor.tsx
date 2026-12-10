// vaultdrive: the watermark editor shared by the sharing settings (Drive) and the organization
// settings (Account). It edits a policy of the watermark standard (docs/watermark.md) and shows it
// live on a sample page, drawn by the same SDK the previews use. Copied in by web/scripts/watermark.mjs.
import { type ReactNode, useEffect, useRef } from 'react';

import { c } from 'ttag';

import Checkbox from '@proton/components/components/input/Checkbox';

import { type WatermarkPolicy, renderTemplate, templateValues } from './sdk/core.ts';
import { mountOverlay } from './sdk/dom.ts';

const PLACEHOLDERS: Array<{ key: string; label: () => string }> = [
    { key: '{email}', label: () => c('vd:Watermark').t`Email` },
    { key: '{name}', label: () => c('vd:Watermark').t`Name` },
    { key: '{date}', label: () => c('vd:Watermark').t`Date` },
    { key: '{time}', label: () => c('vd:Watermark').t`Time` },
    { key: '{ip}', label: () => c('vd:Watermark').t`IP address` },
    { key: '{file}', label: () => c('vd:Watermark').t`File name` },
];

const PRESETS: Array<{ name: () => string; patch: Partial<WatermarkPolicy> }> = [
    { name: () => c('vd:Watermark').t`Subtle`, patch: { Opacity: 0.12, FontSize: 14, Spacing: 2, Color: '#808080' } },
    { name: () => c('vd:Watermark').t`Standard`, patch: { Opacity: 0.18, FontSize: 16, Spacing: 1.5, Color: '#808080' } },
    { name: () => c('vd:Watermark').t`Strong`, patch: { Opacity: 0.32, FontSize: 22, Spacing: 1, Color: '#c0392b' } },
];

interface Props {
    value: WatermarkPolicy;
    onChange: (p: WatermarkPolicy) => void;
    disabled?: boolean;
    /** Shown in the sample, so the person sees their own address. */
    sampleEmail?: string;
    sampleName?: string;
    children?: ReactNode;
}

const Range = ({
    id,
    label,
    min,
    max,
    step,
    value,
    display,
    disabled,
    onChange,
}: {
    id: string;
    label: string;
    min: number;
    max: number;
    step: number;
    value: number;
    display: string;
    disabled?: boolean;
    onChange: (v: number) => void;
}) => (
    <div className="vd-wm-range">
        <label htmlFor={id} className="flex justify-space-between text-sm mb-1">
            <span className="text-semibold">{label}</span>
            <span className="color-weak">{display}</span>
        </label>
        <input
            id={id}
            type="range"
            className="w-full"
            min={min}
            max={max}
            step={step}
            value={value}
            disabled={disabled}
            onChange={(e) => onChange(Number(e.target.value))}
        />
    </div>
);

export const WatermarkSample = ({ policy, email, name }: { policy: WatermarkPolicy; email: string; name: string }) => {
    const ref = useRef<HTMLDivElement>(null);
    useEffect(() => {
        const host = ref.current;
        if (!host || !policy.Enabled) {
            return;
        }
        const viewer = { Email: email, DisplayName: name, Anonymous: false, IP: '203.0.113.24', Time: Math.floor(Date.now() / 1000) };
        const lines = renderTemplate(policy.Template, templateValues(viewer, c('vd:Watermark').t`Quarterly report.pdf`));
        const overlay = mountOverlay(host, lines, policy, { screen: true, print: false });
        return () => overlay.destroy();
    }, [policy, email, name]);
    return (
        <div className="vd-wm-sample" ref={ref} data-testid="watermark-sample" aria-label={c('vd:Watermark').t`Watermark preview`}>
            <div className="vd-wm-sample-page">
                <div className="vd-wm-sample-title" />
                {[92, 100, 84, 96, 70, 100, 88, 60].map((w, i) => (
                    <div key={i} className="vd-wm-sample-line" style={{ width: `${w}%` }} />
                ))}
                <div className="vd-wm-sample-chart">
                    {[40, 65, 50, 85, 70].map((h, i) => (
                        <div key={i} style={{ height: `${h}%` }} />
                    ))}
                </div>
                {[100, 76, 90].map((w, i) => (
                    <div key={i} className="vd-wm-sample-line" style={{ width: `${w}%` }} />
                ))}
            </div>
        </div>
    );
};

export const WATERMARK_STYLES = `
.vd-wm{display:grid;grid-template-columns:minmax(0,1fr) 15rem;gap:1.5rem;align-items:start}
@media (max-width:40em){.vd-wm{grid-template-columns:minmax(0,1fr)}}
.vd-wm-field{margin-bottom:1rem}
.vd-wm-text{width:100%;min-height:4.5rem;resize:vertical;padding:.5rem .75rem;border:1px solid var(--border-norm);border-radius:var(--border-radius-md);
  background:var(--field-norm);color:var(--text-norm);font:inherit;line-height:1.4}
.vd-wm-text:focus{outline:none;border-color:var(--focus-outline);box-shadow:0 0 0 3px var(--focus-ring)}
.vd-wm-chips{display:flex;flex-wrap:wrap;gap:.375rem;margin-top:.5rem}
.vd-wm-chip{border:1px solid var(--border-weak);background:var(--background-weak);color:var(--text-norm);border-radius:999px;
  padding:.125rem .625rem;font-size:.8125rem;cursor:pointer}
.vd-wm-chip:hover:not(:disabled){background:var(--interaction-default-hover);border-color:var(--border-norm)}
.vd-wm-chip code{font-size:.75rem;color:var(--text-weak);margin-inline-start:.25rem}
.vd-wm-grid{display:grid;grid-template-columns:1fr 1fr;gap:.75rem 1.25rem}
.vd-wm-range input[type=range]{-webkit-appearance:none;appearance:none;width:100%;height:1.25rem;background:transparent;cursor:pointer}
.vd-wm-range input[type=range]::-webkit-slider-runnable-track{height:.25rem;border-radius:999px;background:var(--border-norm)}
.vd-wm-range input[type=range]::-moz-range-track{height:.25rem;border-radius:999px;background:var(--border-norm)}
.vd-wm-range input[type=range]::-webkit-slider-thumb{-webkit-appearance:none;width:1rem;height:1rem;margin-top:-.375rem;border-radius:50%;background:var(--primary);border:2px solid var(--background-norm);box-shadow:0 0 0 1px var(--primary)}
.vd-wm-range input[type=range]::-moz-range-thumb{width:1rem;height:1rem;border-radius:50%;background:var(--primary);border:2px solid var(--background-norm)}
.vd-wm-range input[type=range]:disabled{opacity:.5;cursor:default}
.vd-wm-color{display:flex;align-items:center;gap:.5rem}
.vd-wm-color input{inline-size:2.25rem;block-size:2rem;padding:0;border:1px solid var(--border-norm);border-radius:var(--border-radius-md);background:none;cursor:pointer}
.vd-wm-presets{display:flex;gap:.375rem;flex-wrap:wrap}
.vd-wm-apply{display:flex;flex-wrap:wrap;gap:.5rem 1.25rem}
.vd-wm-sample{position:relative;aspect-ratio:3/4;border-radius:var(--border-radius-lg);overflow:hidden;
  background:linear-gradient(160deg,var(--background-weak),var(--background-strong));border:1px solid var(--border-weak)}
.vd-wm-sample-page{position:absolute;inset:8% 10%;background:#fff;border-radius:4px;box-shadow:0 2px 10px rgba(0,0,0,.12);padding:10% 9%;
  display:flex;flex-direction:column;gap:5%}
.vd-wm-sample-title{height:5%;width:55%;background:#2d3142;border-radius:2px;opacity:.85}
.vd-wm-sample-line{height:2.2%;background:#d5d8e0;border-radius:2px}
.vd-wm-sample-chart{flex:1;display:flex;align-items:flex-end;gap:7%;padding:4% 0}
.vd-wm-sample-chart div{flex:1;background:#8ea3d6;border-radius:2px 2px 0 0}
.vd-wm-note{font-size:.8125rem;color:var(--text-weak);margin-top:.5rem}
`;

export function useWatermarkStyles() {
    useEffect(() => {
        if (document.getElementById('vd-wm-editor-style')) {
            return;
        }
        const style = document.createElement('style');
        style.id = 'vd-wm-editor-style';
        style.textContent = WATERMARK_STYLES;
        document.head.appendChild(style);
    }, []);
}

export const WatermarkEditor = ({ value, onChange, disabled, sampleEmail = 'you@example.com', sampleName = '', children }: Props) => {
    useWatermarkStyles();
    const textRef = useRef<HTMLTextAreaElement>(null);
    const set = (patch: Partial<WatermarkPolicy>) => onChange({ ...value, ...patch });
    const insert = (token: string) => {
        const el = textRef.current;
        const at = el ? el.selectionStart : value.Template.length;
        const end = el ? el.selectionEnd : at;
        const before = value.Template.slice(0, at);
        const sep = before && !/\s$/.test(before) ? ' ' : '';
        set({ Template: before + sep + token + value.Template.slice(end) });
        requestAnimationFrame(() => el?.focus());
    };
    return (
        <div className="vd-wm" data-testid="watermark-editor">
            <div>
                <div className="vd-wm-field">
                    <label htmlFor="vd-wm-text" className="block text-semibold mb-1">{c('vd:Watermark').t`Text`}</label>
                    <textarea
                        id="vd-wm-text"
                        ref={textRef}
                        className="vd-wm-text"
                        rows={2}
                        maxLength={200}
                        value={value.Template}
                        disabled={disabled}
                        onChange={(e) => set({ Template: e.target.value.split('\n').slice(0, 3).join('\n') })}
                        data-testid="watermark-text"
                    />
                    <div className="vd-wm-chips">
                        {PLACEHOLDERS.map((p) => (
                            <button key={p.key} type="button" className="vd-wm-chip" disabled={disabled} onClick={() => insert(p.key)}>
                                + {p.label()}
                            </button>
                        ))}
                    </div>
                </div>
                <div className="vd-wm-field">
                    <div className="text-semibold mb-1">{c('vd:Watermark').t`Show on`}</div>
                    <div className="vd-wm-apply">
                        <Checkbox
                            id="vd-wm-preview"
                            checked={value.Apply.Preview}
                            disabled={disabled}
                            onChange={(e) => set({ Apply: { ...value.Apply, Preview: e.target.checked } })}
                        >{c('vd:Watermark').t`Previews`}</Checkbox>
                        <Checkbox
                            id="vd-wm-download"
                            checked={value.Apply.Download}
                            disabled={disabled}
                            onChange={(e) => set({ Apply: { ...value.Apply, Download: e.target.checked } })}
                        >{c('vd:Watermark').t`Downloads`}</Checkbox>
                        <Checkbox
                            id="vd-wm-print"
                            checked={value.Apply.Print}
                            disabled={disabled}
                            onChange={(e) => set({ Apply: { ...value.Apply, Print: e.target.checked } })}
                        >{c('vd:Watermark').t`Prints`}</Checkbox>
                    </div>
                </div>
                <div className="vd-wm-field">
                    <div className="flex items-center justify-space-between mb-2">
                        <span className="text-semibold">{c('vd:Watermark').t`Style`}</span>
                        <div className="vd-wm-presets">
                            {PRESETS.map((p) => (
                                <button key={p.name()} type="button" className="vd-wm-chip" disabled={disabled} onClick={() => set(p.patch)}>
                                    {p.name()}
                                </button>
                            ))}
                        </div>
                    </div>
                    <div className="vd-wm-grid">
                        <Range id="vd-wm-opacity" label={c('vd:Watermark').t`Opacity`} min={0.05} max={0.6} step={0.01}
                            value={value.Opacity} display={`${Math.round(value.Opacity * 100)}%`} disabled={disabled}
                            onChange={(v) => set({ Opacity: v })} />
                        <Range id="vd-wm-size" label={c('vd:Watermark').t`Size`} min={10} max={48} step={1}
                            value={value.FontSize} display={`${value.FontSize}px`} disabled={disabled}
                            onChange={(v) => set({ FontSize: v })} />
                        <Range id="vd-wm-angle" label={c('vd:Watermark').t`Angle`} min={-90} max={90} step={5}
                            value={value.Angle} display={`${value.Angle}°`} disabled={disabled}
                            onChange={(v) => set({ Angle: v })} />
                        <Range id="vd-wm-spacing" label={c('vd:Watermark').t`Spacing`} min={0.5} max={4} step={0.25}
                            value={value.Spacing} display={`${value.Spacing}×`} disabled={disabled}
                            onChange={(v) => set({ Spacing: v })} />
                        <div className="vd-wm-color">
                            <input
                                id="vd-wm-color"
                                type="color"
                                value={value.Color}
                                disabled={disabled}
                                onChange={(e) => set({ Color: e.target.value })}
                                aria-label={c('vd:Watermark').t`Color`}
                            />
                            <label htmlFor="vd-wm-color" className="text-sm text-semibold">{c('vd:Watermark').t`Color`}</label>
                        </div>
                    </div>
                </div>
                {children}
            </div>
            <WatermarkSample policy={{ ...value, Enabled: true }} email={sampleEmail} name={sampleName} />
        </div>
    );
};

export const watermarkHonestyNote = () =>
    c('vd:Watermark')
        .t`Files are end-to-end encrypted, so the watermark is added by the app after decryption. It deters and traces leaks, and every view and download is recorded in the organization's audit log, but a modified app could leave it out.`;
