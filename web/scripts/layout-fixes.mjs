#!/usr/bin/env node
// Small fixes to the Proton web apps for phone-sized screens, right-to-left text and the Arabic
// interface (tests/locales-themes.spec.ts walks them).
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

// Drive's layout button names its list icon with a literal "List layout", so screen readers
// and its tooltip say it in English whatever the language; the legacy toolbar's copy of it is
// translated (c('Action')), and so is this one now.
patch(
    'applications/drive/src/app/sections/folders/buttons/LayoutButton.tsx',
    '<IcGrid3 alt="List layout" />',
    "<IcGrid3 alt={c('Action').t`List layout`} />",
    'list layout label'
);

// The public link page prices a Drive plan for its sign-up upsell (POST
// payments/v5/subscription/check) even when the upsell is off. A server that sells no plans
// (GET payments/v4/plans is empty) refuses it, and the refusal showed a red "Payments are not
// available" toast to every visitor, over the Download button on a phone, and an uncaught
// error. No plans, no price to ask for.
patch(
    'applications/drive/src/app/sections/publicPage/CreateAccountButton.tsx',
    '            if (currency) {\n                setHasError(false);',
    '            if (currency && plansResult?.plans?.length) {\n                setHasError(false);',
    'no plan price check without plans'
);
patch(
    'applications/drive/src/app/sections/publicPage/CreateAccountButton.tsx',
    '    }, [currency, codesKey]);',
    '    }, [currency, codesKey, plansResult?.plans?.length]);',
    'no plan price check without plans (dependency)'
);

console.log(`layout-fixes: ${applied} patches applied`);
