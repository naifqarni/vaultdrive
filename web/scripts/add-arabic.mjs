#!/usr/bin/env node
// Adds an Arabic (ar_SA) translation to Proton apps that do not ship one.
//
// At the pinned WebClients commits only the Account app (and a few apps we do not build) has
// ar_SA. Drive and Docs reuse most of their interface from shared packages (@proton/components,
// @proton/shared, ...) whose strings Account's ar_SA.json already translates. This script
// builds ar_SA.json for an app from Account's Arabic: every message that also appears in the
// app's own catalogue gets Account's translation; the app's own messages stay English. It
// then lists ar_SA in the app's locales.json so the language picker offers it.
//
// Right-to-left layout needs nothing from us: @proton/components sets <html dir="rtl"> for ar*
// languages and the stylesheets use logical properties.
//
// Usage: node add-arabic.mjs <path-to-WebClients> <app> [<app> ...]
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const [root, ...apps] = process.argv.slice(2);
if (!root || apps.length === 0) {
    console.error('usage: add-arabic.mjs <path-to-WebClients> <app> [<app> ...]');
    process.exit(2);
}

const LOCALE = 'ar_SA';
const source = JSON.parse(readFileSync(join(root, 'applications/account/locales', `${LOCALE}.json`), 'utf8'));
const sourceContexts = source.contexts || {};

for (const app of apps) {
    const dir = join(root, 'applications', app, 'locales');
    const configPath = join(dir, 'config', 'locales.json');
    const config = JSON.parse(readFileSync(configPath, 'utf8'));
    if (existsSync(join(dir, `${LOCALE}.json`))) {
        console.log(`add-arabic: ${app} already ships ${LOCALE}; left as is`);
        continue;
    }

    // The app's catalogue: the union of message IDs in its other translations.
    const wanted = new Map();
    for (const file of readdirSync(dir).filter((f) => f.endsWith('.json'))) {
        const catalogue = JSON.parse(readFileSync(join(dir, file), 'utf8'));
        for (const [ctx, msgs] of Object.entries(catalogue.contexts || {})) {
            if (!wanted.has(ctx)) {
                wanted.set(ctx, new Set());
            }
            for (const id of Object.keys(msgs)) {
                wanted.get(ctx).add(id);
            }
        }
    }

    let total = 0;
    let translated = 0;
    const contexts = {};
    for (const [ctx, ids] of wanted) {
        for (const id of ids) {
            total++;
            const msg = sourceContexts[ctx]?.[id];
            if (msg) {
                (contexts[ctx] ||= {})[id] = msg;
                translated++;
            }
        }
    }

    writeFileSync(join(dir, `${LOCALE}.json`), JSON.stringify({ headers: source.headers, contexts }));
    config[LOCALE] = JSON.parse(readFileSync(join(root, 'applications/account/locales/config/locales.json'), 'utf8'))[LOCALE];
    writeFileSync(configPath, JSON.stringify(config, null, 2) + '\n');
    const pct = total ? Math.round((100 * translated) / total) : 0;
    console.log(`add-arabic: ${app}: ${translated} of ${total} messages in Arabic (${pct}%), the rest in English`);
}
