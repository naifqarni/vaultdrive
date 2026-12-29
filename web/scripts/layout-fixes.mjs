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
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`layout-fixes: ${file}: ${what} not patched, the code changed`);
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

// The sign-in page and the public link page are in the browser's language unless a "Locale"
// cookie says otherwise (getLocaleCodePublicApp), and nothing sets that cookie on a server of
// our own: someone who chose Arabic in an English browser got the sign-in page in English after
// signing out. Each app, once signed in, keeps the account's language in that cookie, on its own
// host and on the domain the apps share (drive.example.com -> example.com).
patch(
    'packages/account/bootstrap/index.ts',
    `}) => {
    return loadLocalesI18n({ locale: userSettings.Locale, locales, userSettings });
};`,
    `}) => {
    vdRememberLocale(userSettings.Locale);
    return loadLocalesI18n({ locale: userSettings.Locale, locales, userSettings });
};

// vaultdrive: the account's language for the pages shown signed out (web/scripts/layout-fixes.mjs).
const vdRememberLocale = (locale?: string) => {
    if (!locale || !/^[a-z]{2}_[A-Z]{2}$/.test(locale)) {
        return;
    }
    try {
        const host = window.location.hostname;
        const parent = /^[\\d.]+$/.test(host) ? '' : host.slice(host.indexOf('.') + 1);
        const base = \`Locale=\${locale}; path=/; max-age=31536000; samesite=lax\${window.location.protocol === 'https:' ? '; secure' : ''}\`;
        document.cookie = base;
        if (parent.includes('.')) {
            document.cookie = \`\${base}; domain=\${parent}\`;
        }
    } catch {
        // No cookies (a sandboxed frame): the signed-out pages follow the browser.
    }
};`,
    'remember the language for signed-out pages'
);

// Proton's default theme is the light one whatever the device prefers, and so is ours: someone who
// never chose a theme (and every visitor of a public link, who has no settings) gets light; dark
// and "sync with system" are a choice in Appearance (or the signed-out pages' switch).
// The public link page used Proton's light Snow theme, and the device's dark mode for a visitor
// without a saved theme. It now keeps the visitor's saved choice or our light default, like every
// other page (urlsBoot.ts and UrlsApp read this one function).
patch(
    'applications/drive/src/app/utils/publicThemeSetting.ts',
    `    return {
        ...themeSetting,
        Mode: storedThemeString ? themeSetting.Mode : ThemeModeSetting.Auto,
        LightTheme: ThemeTypes.Snow,
    };`,
    `    // vaultdrive (web/scripts/layout-fixes.mjs): no fixed theme; the visitor's choice, else light.
    void ThemeModeSetting;
    void ThemeTypes;
    return themeSetting;`,
    'public link page keeps the chosen theme'
);

// The sign-in form passes isSignInTitle to the layout's Header, which spreads what it doesn't know
// onto its <div>: React warns about an unknown DOM attribute on every sign-in page. Not passed on.
patch(
    'applications/account/src/app/public-app/layout/Header.tsx',
    `    headingLevel?: number;
}

const Header = ({ center, className, right, title, belowTitle, subTitle, onBack, headingLevel, ...rest }: Props) => {`,
    `    headingLevel?: number;
    /** Read by other layouts only (SignInLayoutHeaderProps); vaultdrive: web/scripts/layout-fixes.mjs. */
    isSignInTitle?: boolean;
}

const Header = ({
    center,
    className,
    right,
    title,
    belowTitle,
    subTitle,
    onBack,
    headingLevel,
    isSignInTitle: _isSignInTitle,
    ...rest
}: Props) => {`,
    'sign-in header passes no unknown attribute'
);

// On a phone the sidebar (the navigation drawer) hid its logo row, and with it the app switcher:
// in Calendar and the Account app a phone had no way to another app. The row shows at every
// width now, so the drawer has the switcher.
patch(
    'packages/components/components/sidebar/Sidebar.tsx',
    `'logo-container hidden md:flex shrink-0 justify-space-between items-center flex-nowrap gap-0.5',`,
    `'logo-container flex shrink-0 justify-space-between items-center flex-nowrap gap-0.5',`,
    'app switcher in the phone drawer (row)'
);
patch(
    'packages/components/components/sidebar/Sidebar.tsx',
    `className={clsx('hidden md:block w-custom h-custom grow-0 shrink-0', collapsed && 'my-2')}`,
    `className={clsx('block w-custom h-custom grow-0 shrink-0', collapsed && 'my-2')}`,
    'app switcher in the phone drawer (button)'
);

// PDF preview on a browser that cannot show a PDF in the page. Proton embeds the decrypted PDF in
// an <object>, which needs the browser's own PDF viewer. Android Chrome has none, so Drive never
// fetched the file for preview and stayed on "Loading preview"; an iPhone (and any Chromium whose
// viewer is off, as some company policies do) got the plugin's error. Now such a browser gets a
// "Preview not available on this device" screen with Download, and Open when the file is already
// in the page (iPhone: the system viewer in a new tab), as Google Drive and Dropbox do in their
// mobile web apps. The decrypted bytes stay in the browser, as before (a blob: URL).
const preview = 'packages/file-preview';
patch(
    `${preview}/UnsupportedPreview.tsx`,
    `    tooLarge?: boolean;
}`,
    `    tooLarge?: boolean;
    /** vaultdrive: this browser cannot show the file inline (a PDF on a phone). */
    device?: boolean;
    onOpen?: () => void;
}`,
    'PDF fallback props'
);
patch(
    `${preview}/UnsupportedPreview.tsx`,
    `    tooLarge = false,
}: Props) => {`,
    `    tooLarge = false,
    device = false,
    onOpen,
}: Props) => {`,
    'PDF fallback props (arguments)'
);
patch(
    `${preview}/UnsupportedPreview.tsx`,
    `    } else if (tooLarge) {`,
    `    } else if (device) {
        message = c('Info').t\`Preview not available on this device\`;
        subtext = onOpen
            ? c('Info').t\`Open or download the PDF to read it.\`
            : c('Info').t\`Download the PDF to read it in another app.\`;
    } else if (tooLarge) {`,
    'PDF fallback message'
);
patch(
    `${preview}/UnsupportedPreview.tsx`,
    `>{c('Action').t\`Download\`}</Button>
            )}`,
    `>{c('Action').t\`Download\`}</Button>
            )}
            {onOpen && (
                <Button
                    shape="outline"
                    size={!viewportWidth['<=small'] ? 'large' : undefined}
                    className="text-bold mt-8 ml-2"
                    onClick={onOpen}
                >{c('Action').t\`Open\`}</Button>
            )}`,
    'PDF fallback Open button'
);
patch(
    `${preview}/PDFPreview.tsx`,
    `import { c } from 'ttag';

interface PDFPreviewProps {
    filename?: string;
    contents: Uint8Array<ArrayBuffer>[];
}

const PDFPreview = ({ filename = 'preview.pdf', contents }: PDFPreviewProps) => {`,
    `import { c } from 'ttag';

import { hasPDFSupport, isMobile, openNewTab } from '@proton/shared/lib/helpers/browser';

import UnsupportedPreview from './UnsupportedPreview';
import type { DownloadHandler } from './useDownloading';

interface PDFPreviewProps {
    filename?: string;
    contents: Uint8Array<ArrayBuffer>[];
    onDownload?: DownloadHandler;
    downloadFeedback?: boolean;
}

/** vaultdrive: whether this browser shows a PDF inside the page. Phones show only the first page, or nothing. */
export const canShowPdfInline = () =>
    // eslint-disable-next-line compat/compat
    !isMobile() && !!hasPDFSupport() && navigator.pdfViewerEnabled !== false;

const PDFPreview = ({ filename = 'preview.pdf', contents, onDownload, downloadFeedback }: PDFPreviewProps) => {`,
    'PDF preview fallback'
);
patch(
    `${preview}/PDFPreview.tsx`,
    `    return (
        <>
            {url && (
                <object`,
    `    if (!canShowPdfInline()) {
        return (
            <div className="file-preview-container">
                <UnsupportedPreview
                    device
                    onDownload={onDownload}
                    downloadFeedback={downloadFeedback}
                    onOpen={url ? () => openNewTab(url) : undefined}
                />
            </div>
        );
    }

    return (
        <>
            {url && (
                <object`,
    'PDF preview fallback (render)'
);
patch(
    `${preview}/FilePreview.tsx`,
    `            return <PDFPreview contents={contents} filename={fileName} />;`,
    `            return (
                <PDFPreview
                    contents={contents}
                    filename={fileName}
                    onDownload={onDownload}
                    downloadFeedback={downloadFeedback}
                />
            );`,
    'PDF preview download'
);
patch(
    `${preview}/FilePreview.tsx`,
    `        // A thumbnail skips the early loader, but only images can render it --> keep loading until contents arrive
        if (isLoading) {`,
    `        // vaultdrive: a PDF the browser cannot show is never fetched for preview (isPreviewAvailable),
        // so the loader below would spin forever (Android Chrome).
        if (mimeType && isPDF(mimeType) && !contents && !hasPDFSupport()) {
            return (
                <div className="file-preview-container">
                    <UnsupportedPreview device onDownload={onDownload} downloadFeedback={downloadFeedback} />
                </div>
            );
        }

        // A thumbnail skips the early loader, but only images can render it --> keep loading until contents arrive
        if (isLoading) {`,
    'PDF fallback instead of an endless loader'
);
patch(
    `${preview}/FilePreview.tsx`,
    `import { isMinimumSafariVersion, isMobile, isSafari, isWebglSupported } from '@proton/shared/lib/helpers/browser';`,
    `import { hasPDFSupport, isMinimumSafariVersion, isMobile, isSafari, isWebglSupported } from '@proton/shared/lib/helpers/browser';`,
    'PDF fallback import'
);

console.log(`layout-fixes: ${applied} patches applied`);
