#!/usr/bin/env node
// Post-quantum keys by default (docs/crypto.md, section 10).
//
//   node web/scripts/pqc-default.mjs <WebClients checkout>
//
// Proton's web apps make post-quantum keys only when a user opts in on the Encryption and keys
// page. A vaultdrive server gives every account those keys: this adds web/pqc/pqcAutoUpgrade.ts
// to the checkout and runs it when Drive or the Account app has loaded. Accounts that already
// have the keys are left as they are; new accounts get them at their first sign-in, right after
// sign-up, before Drive makes their first volume.
//
// Like the other scripts in this folder, every patch is a plain text replacement that warns and
// is skipped when the upstream code has moved, and it edits tracked files only (plus the one new
// file), so `git checkout -- . && git clean -f packages` undoes it.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const src = process.argv[2];
if (!src || !existsSync(join(src, 'packages'))) {
    console.error('usage: node web/scripts/pqc-default.mjs <WebClients checkout>');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));

let applied = 0;
let warnings = 0;

function patch(file, why, edits) {
    const path = join(src, file);
    if (!existsSync(path)) {
        return;
    }
    let text = readFileSync(path, 'utf8');
    for (const [find, to] of edits) {
        if (text.includes(to)) {
            continue; // already applied
        }
        if (!text.includes(find)) {
            console.warn(`pqc-default: warning: ${file}: ${why}: ${find.slice(0, 80)} not found, skipped`);
            warnings++;
            continue;
        }
        text = text.replace(find, to);
        applied++;
    }
    writeFileSync(path, text);
}

copyFileSync(join(here, '../pqc/pqcAutoUpgrade.ts'), join(src, 'packages/account/addressKeys/pqcAutoUpgrade.ts'));

// The new file is reached through @proton/account's exports map.
patch('packages/account/package.json', 'export the upgrade', [
    [
        '        "./addressKeys/pqcActions": "./addressKeys/pqcActions.ts",\n',
        '        "./addressKeys/pqcActions": "./addressKeys/pqcActions.ts",\n        "./addressKeys/pqcAutoUpgrade": "./addressKeys/pqcAutoUpgrade.ts",\n',
    ],
]);

const postLoad = '        await bootstrap.postLoad({ appName, authentication, ...userData, history });\n';
const importLine = ["import { ", "import { autoUpgradePqc } from '@proton/account/addressKeys/pqcAutoUpgrade';\nimport { "];
// Drive waits for it (20 seconds at most), once its event loop runs and before it shows any files: a new account's
// first volume is then made with the post-quantum address key. Later sign-ins find the keys in
// place and wait for nothing.
const started = '        eventManager.start();\n';
patch('applications/drive/src/app/bootstrap.ts', 'upgrade to post-quantum keys before Drive starts', [
    [
        started,
        started +
            '        // vaultdrive: post-quantum keys by default (web/scripts/pqc-default.mjs).\n' +
            '        await Promise.race([\n' +
            "            store.dispatch(autoUpgradePqc()).catch((e: unknown) => console.warn('post-quantum keys', e)),\n" +
            '            new Promise((resolve) => setTimeout(resolve, 20_000)),\n' +
            '        ]);\n',
    ],
    importLine,
]);
// The Account app runs it in the background, once its event managers are in the store.
const complete = "        dispatch(bootstrapEvent({ type: 'complete' }));\n";
patch('applications/account/src/app/private-app/bootstrap.ts', 'start the post-quantum upgrade after the app loads', [
    [
        complete,
        complete +
            '        // vaultdrive: post-quantum keys by default (web/scripts/pqc-default.mjs).\n' +
            "        void store.dispatch(autoUpgradePqc()).catch((e: unknown) => console.warn('post-quantum keys', e));\n",
    ],
    importLine,
]);

// The first recovery phrase is made only once the post-quantum keys exist. A phrase holds copies of
// the user keys it was made with, and a reset must include every user key, so a phrase made at
// sign-up (v4 keys only) would stop covering the account as soon as the upgrade above adds the v6
// user key, and the server would mark it outdated (internal/server/keys_pqc.go). Sign-up therefore
// skips its recovery phrase step (both sign-up flows), and the Account app's recovery kit waits for
// a running upgrade before it makes a phrase. The first-use guide sends new users to it.
patch('applications/account/src/app/public-app/single-signup-v2/SingleSignupContainerV2.tsx', 'no recovery phrase at sign-up', [
    ['        return generateMnemonic;\n    })();', '        return generateMnemonic && false;\n    })();'],
]);
patch('applications/account/src/app/public-app/signupCtx/context/helpers/handleSetupUser.ts', 'no recovery phrase at sign-up', [
    ['        recoveryPhraseData = deferKeySetup\n            ? undefined', '        recoveryPhraseData = true || deferKeySetup\n            ? undefined'],
]);
patch('packages/account/recovery/recoveryKit/recoveryPhraseActions.ts', 'recovery phrase after the post-quantum keys', [
    ['        const data = await generateDeferredMnemonicData({', '        // vaultdrive: a phrase covers only the keys that exist when it is made.\n        await waitForPqcUpgrade();\n        const data = await generateDeferredMnemonicData({'],
    ["import { selectMnemonicData } from '../mnemonic';\n", "import { waitForPqcUpgrade } from '../../addressKeys/pqcAutoUpgrade';\nimport { selectMnemonicData } from '../mnemonic';\n"],
]);

// Members whose keys their organization manages don't get the opt-in either, as Proton's apps already
// don't offer them a new user key (UserKeysSection's canGenerateUserKey): the apps send no copy of the
// key for the organization, so an administrator could never change their password again. The server
// refuses the key too (refuseKeyOrgCannotOpen in internal/server/keys_pqc.go).
patch('packages/settings/src/containers/mail/routes.tsx', 'no post-quantum opt-in for managed members', [
    [
        '                        available: isCryptoPostQuantumOptInEnabled && user.isSelf,\n',
        '                        available: isCryptoPostQuantumOptInEnabled && user.isSelf && user.isPrivate,\n',
    ],
]);

console.log(`pqc-default: ${applied} patches applied${warnings ? `, ${warnings} warnings` : ''}`);
