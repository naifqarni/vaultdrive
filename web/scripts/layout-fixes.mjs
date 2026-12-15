#!/usr/bin/env node
// Small layout fixes to the Proton web apps for phone-sized screens and right-to-left text.
// Each patch is skipped with a warning when the upstream code moved, so a newer WebClients pin
// still builds.
//
// Usage: node layout-fixes.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: layout-fixes.mjs <path-to-WebClients>');
    process.exit(2);
}

let applied = 0;
const patch = (file, from, to, what) => {
    let text;
    try {
        text = readFileSync(join(root, file), 'utf8');
    } catch {
        return; // not in this checkout (the Docs pin has no Account app, and so on)
    }
    if (!text.includes(from)) {
        if (!text.includes(to)) {
            console.warn(`layout-fixes: ${file}: ${what} not patched, the code changed`);
        }
        return;
    }
    writeFileSync(join(root, file), text.replace(from, to));
    applied++;
};

// Drive's file list on a phone: the Size column is a tenth of the width (39px on an iPhone), so
// "Size" and "12.3 KB" were cut off; in right-to-left text the cut fell on the start ("tes 0").
// A quarter of the width below the md breakpoint, and an ellipsis instead of a hard cut.
patch(
    'applications/drive/src/app/sections/commonDriveExplorerCells/SizeCell.tsx',
    "className: 'w-1/10',",
    "className: 'w-1/4 md:w-1/10',",
    'size column width'
);
patch(
    'applications/drive/src/app/sections/commonDriveExplorerCells/SizeCell.tsx',
    "return <span className={clsx('text-pre', className)}>{content}</span>;",
    "return <span className={clsx('text-pre text-ellipsis', className)}>{content}</span>;",
    'size cell ellipsis'
);

// The language button on the sign-in and sign-up pages: on a phone the globe was hidden and the
// language name cut to its first letter ("E") beside the logo. Phones show the globe alone (it
// carries the language's name for screen readers); wider screens the globe and the name.
patch(
    'applications/account/src/app/public-app/layout/LanguageSelect.tsx',
    `<IcGlobe className="mr-2 shrink-0 hidden sm:inline-block" />`,
    `<IcGlobe className="sm:mr-2 shrink-0" alt={LOCALES[localeCode]} />`,
    'language button globe on phones'
);
patch(
    'applications/account/src/app/public-app/layout/LanguageSelect.tsx',
    `<span className="text-ellipsis" lang={getLanguageCode(localeCode)}>`,
    `<span className={clsx('text-ellipsis', globe && 'hidden sm:inline')} lang={getLanguageCode(localeCode)}>`,
    'language button name on phones'
);

console.log(`layout-fixes: ${applied} patches applied`);
