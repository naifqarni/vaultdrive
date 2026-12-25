#!/usr/bin/env node
// Small accessibility fixes to the Proton web apps (WCAG 2.2 AA), found by
// e2e/tests/accessibility.spec.ts. Each patch is skipped with a warning when the upstream code
// moved, so a newer WebClients pin still builds.
//
// Usage: node a11y.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: a11y.mjs <path-to-WebClients>');
    process.exit(2);
}

let applied = 0;
const patch = (file, from, to, what) => {
    let text;
    try {
        text = readFileSync(join(root, file), 'utf8');
    } catch {
        return; // not in this checkout (the Docs pin has no Drive app, and so on)
    }
    // Patched already (a second run on the same checkout): the new text is there and the old one
    // is gone, or the new text contains the old one.
    if (text.includes(to) && (to.includes(from) || !text.includes(from))) {
        return true;
    }
    if (!text.includes(from)) {
        console.warn(`a11y: ${file}: ${what} not patched, the code changed`);
        return;
    }
    writeFileSync(join(root, file), text.replace(from, to));
    applied++;
    return true;
};

// Uploads and downloads: the transfer manager's status ("In progress", then "Done" or "Some
// items failed") is a status message (WCAG 4.1.3), so a screen reader says when a transfer ends.
// The percentage next to it is left out of the live region: it changes several times a second.
patch(
    'applications/drive/src/app/sections/transferManager/connectedComponents/TransferManagerHeader.tsx',
    `<div className="text-semibold" data-testid="transfer-manager:header:status-text">`,
    `<div className="text-semibold" role="status" data-testid="transfer-manager:header:status-text">`,
    'transfer status live region'
);

// Drive's search field opened the "Enabling drive search" popup as soon as it got focus, and
// the popup holds focus: a keyboard user tabbing along the top bar was pulled into it (WCAG
// 3.2.1 On Focus) and, while indexing ran, sent back into it after each Escape. It opens on a
// click or Enter instead, the way a person asks for it.
patch(
    'applications/drive/src/app/sections/search/searchField/index.tsx',
    `                    onFocus={handleFieldFocus}
                    onChange={(e) => setSearchParams(e.target.value)}
                    onKeyDown={(e) => {`,
    `                    onClick={handleFieldFocus}
                    onChange={(e) => setSearchParams(e.target.value)}
                    onKeyDown={(e) => {
                        if (e.key === 'Enter' && isReadonly) {
                            handleFieldFocus();
                            return;
                        }`,
    'search popup on click, not on focus'
);

// Proton's dialogs are <dialog> elements opened without showModal(), so nothing tells a screen
// reader they are modal (focus is kept inside by script): say so (WCAG 4.1.2).
patch(
    'packages/components/components/modalTwo/Modal.tsx',
    `                    aria-labelledby={id}
                    aria-describedby={` + '`${id}-description`' + `}`,
    `                    aria-modal="true"
                    aria-labelledby={id}
                    aria-describedby={` + '`${id}-description`' + `}`,
    'aria-modal on dialogs'
);

// The share dialog draws its own header, so the dialog's aria-labelledby pointed at nothing and
// it had no name: its title ("Share "report.pdf"") gets the id the dialog points at.
if (
    patch(
        'packages/drive/modals/sharingModal/internal/SharingModalView.tsx',
        `                        <span className="modal-two-header-title h4 text-bold text-ellipsis">{c('Title')
                            .t` + '`Share "${fileName}"`' + `}</span>`,
        `                        <ModalContext.Consumer>
                            {({ id }) => (
                                <span id={id} className="modal-two-header-title h4 text-bold text-ellipsis">{c('Title')
                                    .t` + '`Share "${fileName}"`' + `}</span>
                            )}
                        </ModalContext.Consumer>`,
        'share dialog named by its title'
    )
) {
    patch(
        'packages/drive/modals/sharingModal/internal/SharingModalView.tsx',
        `import ModalTwo from '@proton/components/components/modalTwo/Modal';`,
        `import ModalTwo, { ModalContext } from '@proton/components/components/modalTwo/Modal';`,
        'share dialog: modal context'
    );
}

// The share dialog's public link switch and the field with the link had no name: a screen reader said "checkbox, not
// checked" and nothing about a public link (WCAG 4.1.2, 1.3.1).
patch(
    'packages/drive/modals/sharingModal/internal/PublicSharing/PublicSharing.tsx',
    `<Toggle checked={!!url} loading={isLoading} onChange={handleToggle} />`,
    "<Toggle checked={!!url} loading={isLoading} onChange={handleToggle} aria-label={c('Title').t`Public link`} />",
    'public link switch name'
);
patch(
    'packages/drive/modals/sharingModal/internal/PublicSharing/CopyPublicLink.tsx',
    `                readOnly
                value={url ?? getAppHref('', APPS.PROTONDRIVE)}`,
    `                readOnly
                aria-label={c('Title').t` + '`Public link`' + `}
                value={url ?? getAppHref('', APPS.PROTONDRIVE)}`,
    'public link field name'
);

// File and folder names cut in the middle ("report…25.txt") had their full name in an aria-label
// on a <span>, which ARIA does not allow there (screen readers may not read it), and the visible
// parts hidden from them. The two parts are read instead: together they are the whole name.
patch(
    'packages/components/components/ellipsis/MiddleEllipsis.tsx',
    `            <span
                aria-label={text}
                title=`,
    `            <span
                title=`,
    'middle ellipsis name: no aria-label on a span'
);
patch(
    'packages/components/components/ellipsis/MiddleEllipsis.tsx',
    `<span ref={ref} className="text-ellipsis text-pre" aria-hidden="true">`,
    `<span ref={ref} className="text-ellipsis text-pre">`,
    'middle ellipsis name: start read'
);
patch(
    'packages/components/components/ellipsis/MiddleEllipsis.tsx',
    `<span className="shrink-0 text-pre" aria-hidden="true">`,
    `<span className="shrink-0 text-pre">`,
    'middle ellipsis name: end read'
);

// The file list's checkboxes had no name (WCAG 4.1.2): "Select all" in the header, "Select item"
// on each row (the row itself is announced with the item's name next to it).
for (const file of ['packages/drive/components/DriveExplorer/DriveExplorerHeader.tsx', 'packages/drive/components/DriveExplorer/GridHeader.tsx']) {
    patch(
        file,
        `data-testid="checkbox-select-all"`,
        "data-testid=\"checkbox-select-all\" aria-label={c('Action').t`Select all`}",
        'select-all checkbox name'
    );
}
patch(
    'packages/drive/components/DriveExplorer/cells/CheckboxCell.tsx',
    `import { type MouseEvent, useCallback } from 'react';
`,
    `import { type MouseEvent, useCallback } from 'react';

import { c } from 'ttag';
`,
    'row checkbox: ttag'
);
patch(
    'packages/drive/components/DriveExplorer/cells/CheckboxCell.tsx',
    `<Checkbox className="expand-click-area" checked={isSelected} readOnly onClick={handleCheckboxClick} />`,
    "<Checkbox className=\"expand-click-area\" checked={isSelected} readOnly onClick={handleCheckboxClick} aria-label={c('Info').t`Select item`} />",
    'row checkbox name'
);

// Icon-only buttons with no name: cancelling a transfer, reporting a file in the transfer
// manager, and the theme button on the sign-in and sign-up pages (its icon's <title> sits in an
// SVG hidden from screen readers).
patch(
    'applications/drive/src/app/sections/transferManager/connectedComponents/TransferItem.tsx',
    `<IcCrossBig size={4} />`,
    "<IcCrossBig size={4} alt={c('Action').t`Cancel`} />",
    'transfer cancel button name'
);
patch(
    'applications/drive/src/app/sections/transferManager/connectedComponents/TransferItem.tsx',
    `<IcExclamationCircle size={4} />`,
    "<IcExclamationCircle size={4} alt={c('Action').t`Report`} />",
    'transfer report button name'
);
for (const [icon, mode] of [
    ['IcSun', 'Light'],
    ['IcMoon', 'Dark'],
    ['IcCircleHalfFilled', 'Auto'],
]) {
    patch(
        'applications/account/src/app/public-app/theme/publicThemeModeConfig.tsx',
        `<${icon} title={c('Theme').t` + '`Mode: ' + mode + '`' + `} />`,
        `<${icon} title={c('Theme').t` + '`Mode: ' + mode + '`' + `} alt={c('Theme').t` + '`Mode: ' + mode + '`' + `} />`,
        `theme button name (${mode})`
    );
}

// The theme button's names were built when the module loads, before the language is set, so the
// Arabic page said "Mode: Auto". Small components make ttag run at render time.
for (const [icon, mode] of [
    ['IcSun', 'Light'],
    ['IcMoon', 'Dark'],
    ['IcCircleHalfFilled', 'Auto'],
]) {
    const label = `c('Theme').t` + '`Mode: ' + mode + '`';
    patch(
        'applications/account/src/app/public-app/theme/publicThemeModeConfig.tsx',
        `icon: <${icon} title={${label}} alt={${label}} />,`,
        `icon: <VdMode${mode}Icon />,`,
        `theme button name at render (${mode})`
    );
    patch(
        'applications/account/src/app/public-app/theme/publicThemeModeConfig.tsx',
        'export const publicThemeModeConfig: Record<',
        `const VdMode${mode}Icon = () => <${icon} title={${label}} alt={${label}} />;\n\nexport const publicThemeModeConfig: Record<`,
        `theme button name component (${mode})`
    );
}

// The button shows the same element object on every render, so React kept the English one it drew
// before the language loaded; a fresh copy each render picks up the translation.
patch(
    'applications/account/src/app/public-app/theme/ThemeToggleDropdown.tsx',
    '{publicThemeModeConfig[mode].icon}',
    '{cloneElement(publicThemeModeConfig[mode].icon as ReactElement)}',
    'theme button icon re-rendered'
);
patch(
    'applications/account/src/app/public-app/theme/ThemeToggleDropdown.tsx',
    "import { useCallback, useRef, useState } from 'react';",
    "import { type ReactElement, cloneElement, useCallback, useRef, useState } from 'react';",
    'theme button icon re-rendered (import)'
);

// The Settings button pointed aria-controls at the settings panel while the panel is not in the
// page (an ARIA reference to nothing): only while it is open.
patch(
    'packages/components/components/drawer/drawerAppButtons/QuickSettingsAppButton.tsx',
    `    const { toggleDrawerApp } = useDrawer();`,
    `    const { toggleDrawerApp, appInView } = useDrawer();`,
    'settings button: drawer state'
);
patch(
    'packages/components/components/drawer/drawerAppButtons/QuickSettingsAppButton.tsx',
    `            aria-controls="drawer-app-proton-settings"`,
    `            aria-controls={appInView === DRAWER_NATIVE_APPS.QUICK_SETTINGS ? 'drawer-app-proton-settings' : undefined}`,
    'settings button: aria-controls only when open'
);

// The Account app's "back to the app" button was named by its tooltip ("Back to files") while it
// shows "Drive": a speech-input user saying what they see did not reach it (WCAG 2.5.3 Label in
// Name). Its name is its text; the tooltip stays.
patch(
    'packages/settings/src/AccountSidebar.tsx',
    `                                title={backButtonTitle}
                                aria-label={backButtonTitle}
`,
    `                                title={backButtonTitle}
`,
    'back button named by its text'
);

console.log(`a11y: ${applied} patches applied`);
