#!/usr/bin/env node
// Completes the Arabic (ar_SA) translation of the Proton apps we build.
//
// At the pinned WebClients commits only the Account app (and a few apps we do not build) ships
// ar_SA, and even Account's leaves about 1,500 messages in English. This script gives every app
// named on the command line an ar_SA.json made from two sources:
//
//   1. web/locales/ar_SA.json, our translation of every message the apps use that (2) leaves
//      in English, plus a few corrections of (2). Keys are Proton's message IDs, by context;
//      plural messages have the six Arabic plural forms. Where it has a message, it wins.
//   2. Account's own ar_SA.json from Proton's translators. Drive and Docs share most of their
//      interface with it through @proton/components and @proton/shared.
//
// It also makes each app's locales.json list English and ar_SA only, so the language pickers offer
// those two.
//
// Run it after brand.mjs: with BRAND_DOMAIN set, the names brand.mjs puts in the message IDs
// ("Proton Drive" -> BRAND_NAME) are put in web/locales' keys and texts too.
//
// Right-to-left layout comes from @proton/components, which sets <html dir="rtl"> for ar*
// languages; the stylesheets use logical properties.
//
// Digits: Western (0-9) in every language and app (web/locales/western-digits.ts, called first
// by @proton/shared's i18n), so Intl's Arabic-Indic default (٠١٢) no longer sits next to the
// 0-9 of date-fns and the size helpers. The Account app's time format examples ("1:00pm",
// "13:00") are written in the interface's language ("1:00 م" in Arabic).
//
// Usage: node add-arabic.mjs <path-to-WebClients> <app> [<app> ...]
import { copyFileSync, existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const [root, ...apps] = process.argv.slice(2);
if (!root || apps.length === 0) {
    console.error('usage: add-arabic.mjs <path-to-WebClients> <app> [<app> ...]');
    process.exit(2);
}

const LOCALE = 'ar_SA';
const here = dirname(fileURLToPath(import.meta.url));
const readJSON = (path) => JSON.parse(readFileSync(path, 'utf8'));

const domain = process.env.BRAND_DOMAIN || '';
const brand = domain ? process.env.BRAND_NAME || 'vaultdrive' : '';
// The same host rewrite as brand.mjs: pm.me, proton.me and friends become the brand's domain.
const hosts = /(?<![\w.-])((?:[a-z0-9-]+\.)*)(?:proton\.me|protonmail\.com|protonmail\.ch|protonvpn\.com|pm\.me)\b/g;
const rebrand = (s) =>
    brand
        ? s
              .replace(hosts, (_, sub) => `${sub}${domain}`)
              .replace(/\bProton Drive\b/g, brand)
              .replace(/\bProton Docs\b/g, `${brand} Docs`)
              .replace(/\bProton Calendar\b/g, `${brand} Calendar`)
              .replace(/\bProton Sheets\b/g, `${brand} Sheets`)
              .replace(/\bProton Account\b/g, `${brand} Account`)
              .replace(/\bProton AG\b/g, brand)
        : s;

const accountPath = join(root, 'applications/account/locales', `${LOCALE}.json`);
const proton = readJSON(accountPath);
const ours = readJSON(join(here, '..', 'locales', `${LOCALE}.json`));
const label = readJSON(join(root, 'applications/account/locales/config/locales.json'))[LOCALE];

// The two sources merged: ours wins, so web/locales can also correct one of Proton's messages
// (for example a sentence whose word order breaks in right-to-left text).
const merged = {};
const oursHas = new Set();
for (const [ctx, msgs] of Object.entries(proton.contexts || {})) {
    for (const [id, forms] of Object.entries(msgs)) {
        if (forms.some((f) => f)) {
            (merged[ctx] ||= {})[id] = forms;
        }
    }
}
for (const [ctx, msgs] of Object.entries(ours.contexts)) {
    for (const [id, forms] of Object.entries(msgs)) {
        (merged[rebrand(ctx)] ||= {})[rebrand(id)] = forms.map(rebrand);
        oursHas.add(`${rebrand(ctx)}\u0004${rebrand(id)}`);
    }
}

// The apps each of vaultdrive's own message contexts is shown in; any other "vd:" context is
// Drive's. The watermark has a page in Account (the organization's) and a section in Drive's
// sharing dialog.
const vdApps = {
    'vd:OrgSSO': ['account'],
    // The sign-in page's "Sign in with single sign-on" button (web/scripts/org-signin.mjs).
    'vd:OrgSignIn': ['account'],
    // The organization's overview page (web/org-overview) is Account's; the reminder to set up
    // the organization's key (web/org-setup) is in Account (the gate) and Drive (the notice).
    'vd:OrgOverview': ['account'],
    'vd:OrgSetup': ['account', 'drive'],
    'vd:OutsideSharing': ['account'],
    // Sessions and devices (web/org-sessions) and the "Session limit reached" page's list
    // (web/session-limit) are Account's.
    'vd:Sessions': ['account'],
    'vd:SessionLimit': ['account'],
    // The organization policy sections and Records and reports page (web/org-policies).
    'vd:OrgPolicies': ['account'],
    'vd:Signup': ['account'],
    // The app switcher is in every app (web/apps).
    'vd:Apps': ['account', 'drive', 'calendar', 'docs'],
    // Ledger's theme names, lockup and host chip are in every app (web/ledger).
    'vd:Ledger': ['account', 'drive', 'calendar', 'docs'],
    // The accent colour picker is on Account's Appearance page (web/ledger/accent).
    'vd:Accent': ['account'],
    // The FSS parts (account menu, storage, sign-in, settings) are in every app (web/fss-parts).
    'vd:Parts': ['account', 'drive', 'calendar'],
    'vd:Watermark': ['account', 'drive'],
    // Drive's words, and the storage meter ("of ... used") at the foot of every app's sidebar.
    'vd:Files': ['account', 'drive', 'calendar'],
};
// A context with a qualifier ("vd:OrgOverview storage", for a message that needs its own
// context) is shown where its base context is.
const appsOf = (ctx) => vdApps[ctx] || vdApps[ctx.split(' ')[0]] || ['drive'];

// The shared package every app imports (packages/shared): Western digits, before anything else.
const sharedEdit = (file, what, from, to) => {
    const path = join(root, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.error(`add-arabic: ${file}: cannot find where to ${what}`);
        process.exit(1);
    }
    writeFileSync(path, text.replace(from, to));
};
copyFileSync(join(here, '..', 'locales', 'western-digits.ts'), join(root, 'packages/shared/lib/i18n/vdWesternDigits.ts'));
sharedEdit(
    'packages/shared/lib/i18n.ts',
    'load the Western digits first',
    "import { enUSLocale } from './i18n/dateFnLocales';\n",
    "import { vdWesternDigits } from './i18n/vdWesternDigits';\nimport { enUSLocale } from './i18n/dateFnLocales';\n"
);
sharedEdit(
    'packages/shared/lib/i18n.ts',
    'call the Western digits',
    '\nexport let dateLocale = ',
    '\n// vaultdrive (web/scripts/add-arabic.mjs): 0-9 in every language.\nvdWesternDigits();\n\nexport let dateLocale = '
);
// The time format choices show a time in the interface's language, not always "1:00pm".
const timeSelector = 'packages/components/containers/general/TimeFormatSelector.tsx';
if (existsSync(join(root, timeSelector))) {
    sharedEdit(
        timeSelector,
        'name the time formats in the interface language',
        `        { title: '1:00pm', value: SETTINGS_TIME_FORMAT.H12 },
        { title: '13:00', value: SETTINGS_TIME_FORMAT.H24 },`,
        `        // vaultdrive (web/scripts/add-arabic.mjs): 1 pm in the interface's language ("1:00 م").
        { title: vdTimeExample('h12', '1:00pm'), value: SETTINGS_TIME_FORMAT.H12 },
        { title: vdTimeExample('h23', '13:00'), value: SETTINGS_TIME_FORMAT.H24 },`
    );
    sharedEdit(
        timeSelector,
        'add the time example helper',
        "interface Props {\n",
        `const vdTimeExample = (hourCycle: 'h12' | 'h23', english: string) => {
    if (!localeCode.toLowerCase().startsWith('ar')) {
        return english;
    }
    return new Intl.DateTimeFormat(getIntlLocale(localeCode), { hour: 'numeric', minute: '2-digit', hourCycle, timeZone: 'UTC' }).format(
        Date.UTC(2000, 0, 1, 13)
    );
};

interface Props {
`
    );
    sharedEdit(
        timeSelector,
        'import the interface language',
        "import { dateLocaleCode } from '@proton/shared/lib/i18n';\nimport { getBrowserLocale } from '@proton/shared/lib/i18n/helper';\n",
        "import { dateLocaleCode, localeCode } from '@proton/shared/lib/i18n';\nimport { getBrowserLocale, getIntlLocale } from '@proton/shared/lib/i18n/helper';\n"
    );
}

for (const app of apps) {
    const dir = join(root, 'applications', app, 'locales');
    const configPath = join(dir, 'config', 'locales.json');

    // The app's catalogue: the union of message IDs in its other translations.
    const wanted = new Map();
    for (const file of readdirSync(dir).filter((f) => f.endsWith('.json') && f !== `${LOCALE}.json`)) {
        for (const [ctx, msgs] of Object.entries(readJSON(join(dir, file)).contexts || {})) {
            if (!wanted.has(ctx)) {
                wanted.set(ctx, new Set());
            }
            for (const id of Object.keys(msgs)) {
                wanted.get(ctx).add(id);
            }
        }
    }

    let total = 0;
    let fromProton = 0;
    let fromUs = 0;
    const contexts = {};
    for (const [ctx, ids] of wanted) {
        for (const id of ids) {
            total++;
            const msg = merged[ctx]?.[id];
            if (msg) {
                (contexts[ctx] ||= {})[id] = msg;
                if (oursHas.has(`${ctx}\u0004${id}`)) {
                    fromUs++;
                } else {
                    fromProton++;
                }
            }
        }
    }

    // vaultdrive's own pages (context "vd:...", such as the Activity page from activity.mjs) are in
    // no Proton catalogue, so they are added as they are, each to the apps its page is in.
    // ttag refuses two messages of a context that differ only in their placeholders' names
    // ("Open ${ DRIVE_APP_NAME }", "Open ${ applicationName }") and finds either by its shape, so
    // a message whose shape the context already has is left out.
    const shape = (id) => {
        let n = 0;
        return id.replace(/\$\{[^}]*\}/g, () => `\${${n++}}`);
    };
    for (const [ctx, msgs] of Object.entries(ours.contexts)) {
        if (ctx.startsWith('vd:') && appsOf(ctx).includes(app)) {
            const shapes = new Set();
            contexts[ctx] = {};
            for (const [id, forms] of Object.entries(msgs)) {
                total++;
                fromUs++;
                if (!shapes.has(shape(id))) {
                    shapes.add(shape(id));
                    contexts[ctx][id] = forms;
                }
            }
        }
    }

    // Our components and patches also use Proton's own contexts ("Action", "Label", ...) for
    // messages no Proton catalogue has (the link email codes, Teams). Every such message of
    // web/locales goes to every app, or the app would show it in English.
    // A message whose shape the app already has is left out (see above).
    for (const [ctx, msgs] of Object.entries(ours.contexts)) {
        if (ctx.startsWith('vd:')) {
            continue;
        }
        const shapes = new Set(Object.keys(contexts[rebrand(ctx)] || {}).map(shape));
        for (const [id, forms] of Object.entries(msgs)) {
            const key = rebrand(id);
            if (!contexts[rebrand(ctx)]?.[key] && !shapes.has(shape(key))) {
                shapes.add(shape(key));
                (contexts[rebrand(ctx)] ||= {})[key] = forms.map(rebrand);
                fromUs++;
                total++;
            }
        }
    }

    writeFileSync(join(dir, `${LOCALE}.json`), JSON.stringify({ headers: proton.headers, contexts }));
    // The language pickers offer English and Arabic only: our own pages exist in those two, so any
    // other language would show a mix of it and English.
    const config = readJSON(configPath);
    writeFileSync(configPath, JSON.stringify({ en_US: config.en_US || 'English', [LOCALE]: label }, null, 2) + '\n');
    const missing = total - fromProton - fromUs;
    console.log(
        `add-arabic: ${app}: ${total} messages, ${fromProton} from Proton's Arabic, ${fromUs} from web/locales, ${missing} left in English`
    );
}
