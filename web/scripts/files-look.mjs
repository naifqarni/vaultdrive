#!/usr/bin/env node
// Gives Drive's file pages a Nextcloud Files look (web/files-look/files-look.scss): the brand
// band with the sidebar and list as one card, Nextcloud's navigation entries and its file list
// columns. Styles only; nothing in the app's behaviour changes.
//
// Usage: node web/scripts/files-look.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: files-look.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/drive/src/app');
if (!existsSync(app)) {
    console.log('files-look: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));

copyFileSync(join(here, '../files-look/files-look.scss'), join(app, '_vaultdrive-files-look.scss'));

const scss = join(app, 'app.scss');
const text = readFileSync(scss, 'utf8');
const line = "@use './vaultdrive-files-look';";
const after = "@use './legacy/components/sections/sections';";
if (text.includes(line)) {
    console.log('files-look: already applied');
} else if (!text.includes(after)) {
    console.warn('files-look: app.scss: stylesheet not added, the code changed');
} else {
    writeFileSync(scss, text.replace(after, `${after}\n${line}`));
    console.log('files-look: stylesheet added');
}
