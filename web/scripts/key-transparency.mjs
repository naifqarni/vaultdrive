#!/usr/bin/env node
// Key transparency for a vaultdrive server (docs/key-transparency.md, phase 4).
//
// Proton's web clients verify keys against the key transparency log only on
// Proton's own domains, with Proton's VRF key and KT domain compiled in. This
// lets them verify against the vaultdrive server's log instead, and changes
// nothing else: every check (VRF proofs, Merkle paths, the epoch chain, the
// epoch certificate's chain to Let's Encrypt or ZeroSSL, its SCTs from known
// CT logs, its name) stays Proton's own code.
//
//   1. getBaseDomain() returns the server's KT domain, and the VRF key is the
//      server's, both from window.__vaultdriveKT, which each app's page loads
//      from the server's /api/kt/config.js before its code. With the server's
//      key transparency off that is null and the clients keep their own
//      check (Proton domains only), so key transparency stays off.
//      With KT_BUILD_DOMAIN and KT_BUILD_VRF_KEY set at build time, those are
//      compiled in instead and the server's script is not read: for a web
//      client served from somewhere other than the server it checks.
//   2. The CT log list, which the clients use to check the certificates' SCTs
//      and which turns key transparency off 70 days after it was made, is
//      Google's current list when it can be fetched at build time
//      (https://www.gstatic.com/ct/log_list/v3/log_list.json), else the one
//      the pinned client came with. Rebuild at least every 70 days.
//
// With KT_E2E_TEST=1 (the browser tests only, never a release build), the
// clients also trust the test certificate authority's roots from
// window.__vaultdriveKTTest, accept certificates without SCTs (the test
// authority adds none) and log key transparency errors to the console.
//
// Usage: node key-transparency.mjs <path-to-WebClients>
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: key-transparency.mjs <path-to-WebClients>');
    process.exit(2);
}
const marker = 'vaultdrive (web/scripts/key-transparency.mjs)';

function patch(file, from, to) {
    const path = join(root, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(marker) && text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.error(`key-transparency: ${file}: the code to patch moved; update web/scripts/key-transparency.mjs`);
        process.exit(1);
    }
    writeFileSync(path, text.replace(from, to));
}

const buildDomain = process.env.KT_BUILD_DOMAIN || '';
const buildKey = process.env.KT_BUILD_VRF_KEY || '';
if ((buildDomain === '') !== (buildKey === '')) {
    console.error('key-transparency: set both KT_BUILD_DOMAIN and KT_BUILD_VRF_KEY, or neither');
    process.exit(1);
}
if (buildKey !== '' && !/^[0-9a-f]{64}$/.test(buildKey)) {
    console.error('key-transparency: KT_BUILD_VRF_KEY must be 64 lowercase hex digits');
    process.exit(1);
}
if (buildDomain !== '' && !/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(buildDomain)) {
    console.error('key-transparency: KT_BUILD_DOMAIN is not a domain name');
    process.exit(1);
}
const source =
    buildDomain !== ''
        ? `{ domain: ${JSON.stringify(buildDomain)}, vrfKey: ${JSON.stringify(buildKey)} }`
        : '(globalThis as any).__vaultdriveKT';

// 1. The server's KT domain and VRF key. A value that is not a domain name and
// a 32-byte hex key is ignored, which leaves key transparency off.
patch(
    'packages/key-transparency/lib/helpers/utils.ts',
    'export const getBaseDomain = (sendReport: boolean = true) => {\n',
    'export const getBaseDomain = (sendReport: boolean = true) => {\n' +
        `    // ${marker}: the vaultdrive server's KT domain.\n` +
        '    const vaultdriveKT = getVaultdriveKT();\n' +
        '    if (vaultdriveKT) {\n' +
        '        return vaultdriveKT.domain as KT_DOMAINS;\n' +
        '    }\n'
);
patch(
    'packages/key-transparency/lib/helpers/utils.ts',
    '/**\n * Derive which base domain is being used, whether production or test\n */',
    `// ${marker}: the vaultdrive server's key transparency settings, or undefined.\n` +
        'export const getVaultdriveKT = (): { domain: string; vrfKey: string } | undefined => {\n' +
        `    const kt = ${source};\n` +
        "    if (!kt || typeof kt.domain !== 'string' || typeof kt.vrfKey !== 'string') {\n" +
        '        return undefined;\n' +
        '    }\n' +
        '    if (!/^[0-9a-f]{64}$/.test(kt.vrfKey) || !/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\\.)+[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(kt.domain)) {\n' +
        '        return undefined;\n' +
        '    }\n' +
        '    return { domain: kt.domain, vrfKey: kt.vrfKey };\n' +
        '};\n\n' +
        '/**\n * Derive which base domain is being used, whether production or test\n */'
);
patch(
    'packages/key-transparency/lib/verification/verifyProofs.ts',
    'const getVRFKey = () => Uint8Array.fromHex(getBaseDomain() === KT_DOMAINS.PROD ? vrfHexKeyProd : vrfHexKeyDev);',
    `// ${marker}: the vaultdrive server's VRF key.\n` +
        'const getVRFKey = () =>\n' +
        '    Uint8Array.fromHex(getVaultdriveKT()?.vrfKey ?? (getBaseDomain() === KT_DOMAINS.PROD ? vrfHexKeyProd : vrfHexKeyDev));'
);
patch(
    'packages/key-transparency/lib/verification/verifyProofs.ts',
    "import { KT_ERROR_TYPE, getBaseDomain, throwKTError } from '../helpers/utils';",
    `// ${marker}: getVaultdriveKT.\n` +
        "import { KT_ERROR_TYPE, getBaseDomain, getVaultdriveKT, throwKTError } from '../helpers/utils';"
);

// The page loads the server's settings before the app's code.
if (buildDomain === '') {
    const tag = '<script src="/api/kt/config.js"></script>';
    for (const file of [
        'applications/drive/src/app.ejs',
        'applications/account/src/private.ejs',
        'applications/account/src/public.ejs',
        'applications/calendar/src/app.ejs',
    ]) {
        const path = join(root, file);
        const text = readFileSync(path, 'utf8');
        if (text.includes(tag)) {
            continue;
        }
        const base = text.match(/<base href="\/" ?\/?>/);
        if (!base) {
            console.error(`key-transparency: ${file}: no <base href="/">; update web/scripts/key-transparency.mjs`);
            process.exit(1);
        }
        writeFileSync(path, text.replace(base[0], `${base[0]}\n    <!-- ${marker} -->\n    ${tag}`));
    }
}

// 2. A current CT log list.
const certs = 'packages/key-transparency/lib/constants/certificates.ts';
{
    const path = join(root, certs);
    const text = readFileSync(path, 'utf8');
    const m = text.match(/export const ctLogs = (\{[\s\S]*?\n\});?\n/);
    const pinned = text.match(/log_list_timestamp: '([^']+)'/);
    if (!m || !pinned) {
        console.error(`key-transparency: ${certs}: no ctLogs list; update web/scripts/key-transparency.mjs`);
        process.exit(1);
    }
    let list;
    try {
        const res = await fetch('https://www.gstatic.com/ct/log_list/v3/log_list.json', { signal: AbortSignal.timeout(20000) });
        if (!res.ok) {
            throw new Error(`HTTP ${res.status}`);
        }
        list = await res.json();
        if (!Array.isArray(list.operators) || typeof list.log_list_timestamp !== 'string') {
            throw new Error('not a v3 log list');
        }
        for (const op of list.operators) {
            for (const log of [...(op.logs || []), ...(op.tiled_logs || [])]) {
                if (typeof log.log_id !== 'string' || typeof log.key !== 'string') {
                    throw new Error('a log without an ID or key');
                }
            }
        }
    } catch (e) {
        console.warn(`key-transparency: CT log list not fetched (${e.message}); keeping the one from ${pinned[1]}`);
    }
    if (list && Date.parse(list.log_list_timestamp) > Date.parse(pinned[1])) {
        writeFileSync(
            path,
            text.replace(m[0], `// ${marker}: Google's CT log list at build time.\nexport const ctLogs = ${JSON.stringify(list, null, 4)};\n`)
        );
        console.log(`key-transparency: CT log list of ${list.log_list_timestamp}`);
    }
}

// The browser tests only.
if (process.env.KT_E2E_TEST === '1') {
    patch(
        certs,
        '    [KT_CERTIFICATE_ISSUER.LETSENCRYPT, letsEncryptCerts],\n',
        `    // ${marker}: KT_E2E_TEST, the test authority's roots instead of Let's Encrypt's.\n` +
            '    [KT_CERTIFICATE_ISSUER.LETSENCRYPT, (globalThis as any).__vaultdriveKTTest?.roots ?? []],\n'
    );
    patch(
        'packages/key-transparency/lib/verification/verifyEpochs.ts',
        '    await verifySCT(epochCert, issuerCert);\n',
        `    // ${marker}: KT_E2E_TEST, the test authority adds no SCTs.\n    void verifySCT;\n    void issuerCert;\n`
    );
    patch(
        'packages/key-transparency/lib/helpers/utils.ts',
        'export const ktSentryReport = (errorMessage: string, ktErrorType: KT_ERROR_TYPE, extra?: { [key: string]: any }) => {\n',
        'export const ktSentryReport = (errorMessage: string, ktErrorType: KT_ERROR_TYPE, extra?: { [key: string]: any }) => {\n' +
            `    // ${marker}: KT_E2E_TEST, for the tests to see.\n` +
            "    console.warn('[KeyTransparency]', errorMessage);\n"
    );
    for (const file of ['applications/drive/src/app.ejs', 'applications/account/src/private.ejs', 'applications/account/src/public.ejs', 'applications/calendar/src/app.ejs']) {
        const path = join(root, file);
        const text = readFileSync(path, 'utf8');
        const tag = '<script src="/kt-test-roots.js"></script>';
        if (!text.includes(tag)) {
            writeFileSync(path, text.replace('<script src="/api/kt/config.js"></script>', `<script src="/api/kt/config.js"></script>\n    ${tag}`));
        }
    }
}
console.log('key-transparency: applied');
