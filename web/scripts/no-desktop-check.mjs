#!/usr/bin/env node
// Drive's welcome dialog asks proton.me which desktop app versions exist
// (proton.me/download/drive/<platform>/version.json), for a "Get the desktop app" step. On a
// vaultdrive server that is a request to an outside host from every new account's first visit,
// and minimal.mjs takes that step out anyway. This makes the dialog skip it without asking:
// with no download found, Proton's own code leaves the step out. The Devices page and the
// "Get the apps" dialog, which a person opens to download an app, still ask.
// e2e/tests/office-isolation.spec.ts fails on any request to another host.
//
// Usage: node no-desktop-check.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: no-desktop-check.mjs <path-to-WebClients>');
    process.exit(2);
}

const file = 'applications/drive/src/app/modals/DriveOnboardingModal/useDriveOnboardingModalState.ts';
const from = 'const { downloads: desktopDownloads, isLoading: isDesktopDownloadsLoading } = useDesktopDownloads();';
const to =
    '// vaultdrive (web/scripts/no-desktop-check.mjs): no request to proton.me for the desktop app step.\n' +
    "    const { downloads: desktopDownloads, isLoading: isDesktopDownloadsLoading }: Pick<ReturnType<typeof useDesktopDownloads>, 'downloads' | 'isLoading'> = { downloads: [], isLoading: false };";
const path = join(root, file);
const text = readFileSync(path, 'utf8');
if (text.includes(from)) {
    writeFileSync(path, text.replace(from, to));
    console.log('no-desktop-check: applied');
} else if (text.includes(to)) {
    console.log('no-desktop-check: already applied');
} else {
    console.warn(`no-desktop-check: ${file}: the desktop downloads call moved, not patched`);
}
