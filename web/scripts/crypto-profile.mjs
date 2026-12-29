#!/usr/bin/env node
// Post-quantum key profiles, standard or CNSA, for every key (docs/crypto-cnsa.md).
//
//   node web/scripts/crypto-profile.mjs <WebClients checkout>             before pnpm install
//   node web/scripts/crypto-profile.mjs <WebClients checkout> --deps      after pnpm install
//
// Run after web/scripts/pqc-default.mjs, whose background upgrade this extends.
//
// Source (first form):
//   - web/pqc/cryptoProfile.ts becomes @proton/shared/lib/keys/vaultdriveCryptoProfile: it asks
//     the server for the profile and points the shared key generation config at it.
//   - The older Drive code makes share, folder and file keys as Curve25519 (v4) keys; it makes
//     post-quantum keys of the profile instead.
//   - The post-quantum address key step skips only addresses that already have a key of the
//     current profile, so switching the profile gives the account keys of the new one.
//   - The key list in settings names the CNSA algorithms.
// Dependencies (--deps), all on files pnpm installed into node_modules (each file is replaced,
// not edited in place, since pnpm hard-links node_modules to its shared store):
//   - @protontech/openpgp is rebuilt with the CNSA algorithms (web/openpgp/build.sh).
//   - @protontech/crypto accepts keys with those algorithms where it checks key algorithms.
//   - The Drive SDK makes share, folder and file keys as post-quantum keys of the profile, not
//     Curve25519 (v4) keys.
//
// Every patch is a plain text replacement that warns and is skipped when the upstream code has
// moved, like the other scripts in this folder.
import { execFileSync } from 'node:child_process';
import { copyFileSync, existsSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const src = process.argv[2];
const deps = process.argv.includes('--deps');
if (!src || !existsSync(join(src, 'packages'))) {
    console.error('usage: node web/scripts/crypto-profile.mjs <WebClients checkout> [--deps]');
    process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));

let applied = 0;
let warnings = 0;

function patchFile(path, label, why, edits) {
    if (!existsSync(path)) {
        console.warn(`crypto-profile: warning: ${label} not found, skipped`);
        warnings++;
        return;
    }
    let text = readFileSync(path, 'utf8');
    const before = text;
    for (const [find, to, earlier = []] of edits) {
        if (text.includes(to)) {
            continue; // already applied
        }
        // An earlier version of this patch, applied to a node_modules that the build keeps
        // between runs (web/build.sh cleans the checkout but not node_modules).
        // Each earlier version comes as [its text, the text that makes it this version].
        const old = earlier.find(([e, n]) => text.includes(e) && text.replace(e, () => n).includes(to));
        if (old) {
            text = text.replace(old[0], () => old[1]);
            applied++;
            continue;
        }
        if (!text.includes(find)) {
            console.warn(`crypto-profile: warning: ${label}: ${why}: ${find.slice(0, 80)} not found, skipped`);
            warnings++;
            continue;
        }
        text = text.replace(find, () => to);
        applied++;
    }
    if (text !== before) {
        // A new file, so a hard link into pnpm's store is not written through.
        rmSync(path);
        writeFileSync(path, text);
    }
}

const patch = (file, why, edits) => patchFile(join(src, file), file, why, edits);

if (!deps) {
    copyFileSync(join(here, '../pqc/cryptoProfile.ts'), join(src, 'packages/shared/lib/keys/vaultdriveCryptoProfile.ts'));
    patch('packages/shared/package.json', 'export the profile module', [
        [
            '        "./lib/keys/driveKeys": "./lib/keys/driveKeys.ts",\n',
            '        "./lib/keys/driveKeys": "./lib/keys/driveKeys.ts",\n        "./lib/keys/vaultdriveCryptoProfile": "./lib/keys/vaultdriveCryptoProfile.ts",\n',
        ],
    ]);
    patch('packages/shared/lib/keys/driveKeys.ts', 'post-quantum share, folder and file keys', [
        [
            '    const keyGenConfigs = KEYGEN_CONFIGS[KEYGEN_TYPES.CURVE25519];\n',
            '    // vaultdrive: post-quantum keys of the server\'s profile (web/scripts/crypto-profile.mjs).\n' +
                '    const keyGenConfigs = await getDriveKeyGenConfig();\n',
        ],
        [
            "import { KEYGEN_CONFIGS, KEYGEN_TYPES } from '../constants';\n",
            "import { KEYGEN_CONFIGS, KEYGEN_TYPES } from '../constants';\nimport { getDriveKeyGenConfig } from './vaultdriveCryptoProfile';\n",
        ],
    ]);
    patch('packages/account/addressKeys/pqcActions.ts', 'add keys of the current profile', [
        [
            "import { KEYGEN_CONFIGS } from '@proton/shared/lib/constants';\n",
            "import { KEYGEN_CONFIGS } from '@proton/shared/lib/constants';\nimport { isCryptoProfileKey } from '@proton/shared/lib/keys/vaultdriveCryptoProfile';\n",
        ],
        [
            '                    if (addressKeys.some((key) => key.privateKey.isPrivateKeyV6())) {\n',
            '                    if (addressKeys.some((key) => key.privateKey.isPrivateKeyV6() && isCryptoProfileKey(key.privateKey))) {\n',
        ],
    ]);
    patch('packages/shared/lib/keys/keyAlgorithm.ts', 'name the CNSA algorithms', [
        [
            '        case \'pqc_mlkem_x25519\':\n            return `PQC (ML-KEM) + ECC (Curve25519) hybrid`;\n',
            '        case \'pqc_mlkem_x25519\':\n            return `PQC (ML-KEM) + ECC (Curve25519) hybrid`;\n' +
                "        case 'pqc_mldsa87_p521' as string:\n            return `PQC (ML-DSA-87) + ECC (NIST P-521) hybrid, CNSA 2.0`;\n" +
                "        case 'pqc_mlkem1024_p521' as string:\n            return `PQC (ML-KEM-1024) + ECC (NIST P-521) hybrid, CNSA 2.0`;\n",
        ],
        [
            "                return isKeyGenConfigV6(keyGenConfig) && keyGenConfig.type === 'pqc';\n",
            "                return isKeyGenConfigV6(keyGenConfig) && keyGenConfig.type === 'pqc';\n" +
                "            case 'pqc_mldsa87_p521' as string:\n            case 'pqc_mlkem1024_p521' as string:\n" +
                "                return isKeyGenConfigV6(keyGenConfig) && (keyGenConfig.type as string) === 'pqc-cnsa';\n",
        ],
    ]);
} else {
    // The OpenPGP.js build's stderr goes to stdout: npm's deprecation warnings there are not patch
    // skips, and patch_step (web/build-deps.sh) fails the build on every stderr line it does not
    // know. A failed build still stops here, by its exit status.
    execFileSync(join(here, '../openpgp/build.sh'), [src], { stdio: ['inherit', 'inherit', 1] });

    const pnpm = join(src, 'node_modules/.pnpm');
    const pkgDirs = (prefix, inner) =>
        readdirSync(pnpm)
            .filter((d) => d.startsWith(prefix))
            .map((d) => join(pnpm, d, 'node_modules', inner))
            .filter((d) => existsSync(d));

    // @protontech/crypto's algorithm allow-lists (key import with compatibility checks, key
    // strength checks).
    const cryptoPkgs = pkgDirs('@protontech+crypto@', '@protontech/crypto');
    for (const pkg of cryptoPkgs) {
        patchFile(join(pkg, 'src/pmcrypto/key/check.ts'), '@protontech/crypto check.ts', 'accept CNSA keys', [
            [
                '        enums.publicKey.pqc_mlkem_x25519,\n        enums.publicKey.pqc_mldsa_ed25519,\n    ]);',
                '        enums.publicKey.pqc_mlkem_x25519,\n        enums.publicKey.pqc_mldsa_ed25519,\n        // vaultdrive: the CNSA profile (web/scripts/crypto-profile.mjs)\n        38 as enums.publicKey,\n        42 as enums.publicKey,\n    ]);',
            ],
            [
                '        enums.publicKey.pqc_mlkem_x25519,\n        enums.publicKey.pqc_mldsa_ed25519,\n    ];',
                '        enums.publicKey.pqc_mlkem_x25519,\n        enums.publicKey.pqc_mldsa_ed25519,\n        // vaultdrive: the CNSA profile (web/scripts/crypto-profile.mjs)\n        38 as enums.publicKey,\n        42 as enums.publicKey,\n    ];',
            ],
        ]);
    }
    if (!cryptoPkgs.length) {
        console.warn('crypto-profile: warning: @protontech/crypto not installed, skipped');
        warnings++;
    }

    // The Drive SDK's node keys.
    const sdkPkgs = pkgDirs('@protontech+drive-sdk@', '@protontech/drive-sdk');
    for (const pkg of sdkPkgs) {
        patchFile(join(pkg, 'dist/crypto/openPGPCrypto.js'), 'drive-sdk openPGPCrypto.js', 'post-quantum node keys', [
            [
                "        const privateKey = await this.cryptoProxy.generateKey({\n            userIDs: [\n                {\n                    name: 'Drive key'\n                }\n            ],\n            type: 'ecc',\n            curve: 'ed25519Legacy',\n            config: {\n                aeadProtect: options.enableAead\n            }\n        });",
                "        // vaultdrive: post-quantum keys of the server's profile (web/scripts/crypto-profile.mjs).\n" +
                    "        // Signed-in apps set the profile before Drive starts; a page that never signs in (a\n" +
                    "        // public link) asks the server; without an answer no key is made.\n" +
                    "        const profile = await (globalThis.__vaultdriveCryptoProfile ??= fetch('/api/core/v4/crypto/profile', { credentials: 'same-origin' })\n" +
                    "            .then((r) => (r.ok ? r.json() : Promise.reject(new Error('crypto profile: ' + r.status))))\n" +
                    "            .then((j) => (j.Profile === 'cnsa' || j.Profile === 'standard' ? j.Profile : Promise.reject(new Error('crypto profile: none named'))))\n" +
                    "            // Fail closed: no key without a profile. The failure is not kept, so the next key asks again.\n" +
                    "            .catch((e) => { globalThis.__vaultdriveCryptoProfile = undefined; throw e; }));\n" +
                    "        const privateKey = await this.cryptoProxy.generateKey({\n            userIDs: [\n                {\n                    name: 'Drive key'\n                }\n            ],\n" +
                    "            type: profile === 'cnsa' ? 'pqc-cnsa' : 'pqc',\n            config: {\n                v6Keys: true,\n                aeadProtect: options.enableAead\n            }\n        });",
                // PR 187's version, which fell back to the standard profile.
                [
                    [
                        "        // public link) asks the server once.\n" +
                            "        const profile = await (globalThis.__vaultdriveCryptoProfile ??= fetch('/api/core/v4/crypto/profile', { credentials: 'same-origin' })\n" +
                            "            .then((r) => (r.ok ? r.json() : {}))\n" +
                            "            .then((j) => (j.Profile === 'cnsa' ? 'cnsa' : 'standard'), () => 'standard'));\n",
                        "        // public link) asks the server; without an answer no key is made.\n" +
                            "        const profile = await (globalThis.__vaultdriveCryptoProfile ??= fetch('/api/core/v4/crypto/profile', { credentials: 'same-origin' })\n" +
                            "            .then((r) => (r.ok ? r.json() : Promise.reject(new Error('crypto profile: ' + r.status))))\n" +
                            "            .then((j) => (j.Profile === 'cnsa' || j.Profile === 'standard' ? j.Profile : Promise.reject(new Error('crypto profile: none named'))))\n" +
                            "            // Fail closed: no key without a profile. The failure is not kept, so the next key asks again.\n" +
                            "            .catch((e) => { globalThis.__vaultdriveCryptoProfile = undefined; throw e; }));\n",
                    ],
                ],
            ],
        ]);
    }
    if (!sdkPkgs.length) {
        console.warn('crypto-profile: warning: @protontech/drive-sdk not installed, skipped');
        warnings++;
    }
}

console.log(`crypto-profile${deps ? ' --deps' : ''}: ${applied} patches applied${warnings ? `, ${warnings} warnings` : ''}`);
