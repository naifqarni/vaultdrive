// vaultdrive: "Accent colour" in Settings > Appearance, under the themes (web/scripts/ledger.mjs,
// section 12). A row of round swatches with radio semantics: arrows move and choose, the choice is
// applied at once and remembered in this browser (vdAccent.ts).
import { type KeyboardEvent, useRef, useState } from 'react';

import { c } from 'ttag';

import { useNotifications } from '@proton/app-context/useNotifications';
import { DashboardCard, DashboardCardContent } from '@proton/atoms/DashboardCard/DashboardCard';
import { DashboardGrid, DashboardGridSectionHeader } from '@proton/atoms/DashboardGrid/DashboardGrid';
import { useTheme } from '@proton/theme/ThemeProvider';
import { ThemeTypes } from '@proton/theme/constants';
import clsx from '@proton/utils/clsx';

import { VD_ACCENTS, type VdAccent, getStoredAccent, setStoredAccent } from './vdAccent';
import { VD_ACCENT_COLOURS } from './vdAccentColours';

const getLabels = (): Record<VdAccent, string> => ({
    teal: c('vd:Accent').t`Teal`,
    graphite: c('vd:Accent').t`Graphite`,
    plum: c('vd:Accent').t`Plum`,
    clay: c('vd:Accent').t`Clay`,
    rose: c('vd:Accent').t`Rose`,
});

const VdAccentSection = () => {
    const { information } = useTheme();
    const { createNotification } = useNotifications();
    const [accent, setAccent] = useState<VdAccent>(getStoredAccent);
    const refs = useRef<(HTMLButtonElement | null)[]>([]);
    const labels = getLabels();
    const mode = information.dark ? 'dark' : 'light';
    const highContrast = information.theme === ThemeTypes.ContrastLight || information.theme === ThemeTypes.ContrastDark;

    const choose = (next: VdAccent, focus = false) => {
        if (focus) {
            refs.current[VD_ACCENTS.indexOf(next)]?.focus();
        }
        if (next === accent) {
            return;
        }
        setStoredAccent(next);
        setAccent(next);
        createNotification({ text: c('vd:Accent').t`Preference saved` });
    };

    const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
        const rtl = document.documentElement.dir === 'rtl';
        const i = VD_ACCENTS.indexOf(accent);
        const last = VD_ACCENTS.length - 1;
        const step: Record<string, number> = {
            ArrowRight: rtl ? -1 : 1,
            ArrowLeft: rtl ? 1 : -1,
            ArrowDown: 1,
            ArrowUp: -1,
        };
        let next: number | undefined;
        if (event.key in step) {
            next = (i + step[event.key] + VD_ACCENTS.length) % VD_ACCENTS.length;
        } else if (event.key === 'Home') {
            next = 0;
        } else if (event.key === 'End') {
            next = last;
        }
        if (next !== undefined) {
            event.preventDefault();
            choose(VD_ACCENTS[next], true);
        }
    };

    return (
        <DashboardGrid>
            <DashboardGridSectionHeader
                title={<span id="vd-accent-title">{c('vd:Accent').t`Accent colour`}</span>}
                subtitle={c('vd:Accent')
                    .t`The colour of buttons, links and the current place in every app, in this browser.`}
            />
            <DashboardCard>
                <DashboardCardContent>
                    <div
                        className="vd-accent-swatches"
                        role="radiogroup"
                        aria-labelledby="vd-accent-title"
                        onKeyDown={onKeyDown}
                        data-testid="vd-accent-picker"
                    >
                        {VD_ACCENTS.map((id, index) => {
                            const checked = id === accent;
                            return (
                                <button
                                    key={id}
                                    ref={(el) => {
                                        refs.current[index] = el;
                                    }}
                                    type="button"
                                    role="radio"
                                    aria-checked={checked}
                                    tabIndex={checked ? 0 : -1}
                                    className={clsx('vd-accent-swatch', checked && 'is-checked')}
                                    onClick={() => choose(id)}
                                    data-accent={id}
                                >
                                    <span
                                        className="vd-accent-dot"
                                        aria-hidden="true"
                                        style={{ backgroundColor: VD_ACCENT_COLOURS[id][mode] }}
                                    />
                                    <span className="vd-accent-name">{labels[id]}</span>
                                </button>
                            );
                        })}
                    </div>
                    {highContrast ? (
                        <p className="vd-accent-note color-weak mt-4 mb-0">
                            {c('vd:Accent').t`The high contrast themes keep teal.`}
                        </p>
                    ) : null}
                </DashboardCardContent>
            </DashboardCard>
        </DashboardGrid>
    );
};

export default VdAccentSection;
