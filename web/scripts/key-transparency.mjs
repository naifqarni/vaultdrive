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
//      client served from somewhere other than the server it checks. Such a
//      build keeps verification on whatever the server says (its toggles, its
//      clock), and warns users when the server turns warnings on or with
//      KT_BUILD_MODE=warn (default log).
//   2. The CT log list, which the clients use to check the certificates' SCTs
//      and which turns key transparency off 70 days after it was made, is
//      Google's current list when it can be fetched at build time
//      (https://www.gstatic.com/ct/log_list/v3/log_list.json), else the one
//      the pinned client came with. The clients also take Google's current
//      list from the server (/api/kt/ct-log-list, internal/server/kt_ctlist.go)
//      when it is newer than the compiled one, after checking Google's
//      signature themselves, so a deployed build keeps verifying for as long as
//      the server keeps its list fresh; the server cannot make one up.
//
// With KT_E2E_TEST=1 (the browser tests only, never a release build), the
// clients also trust the test certificate authority's roots from
// window.__vaultdriveKTTest, accept certificates without SCTs (the test
// authority adds none) and log key transparency errors to the console.
//
// Usage: node key-transparency.mjs <path-to-WebClients>
import { verify } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.argv[2];
if (!root) {
    console.error('usage: key-transparency.mjs <path-to-WebClients>');
    process.exit(2);
}
const marker = 'vaultdrive (web/scripts/key-transparency.mjs)';

// Google's key for its CT log lists
// (https://www.gstatic.com/ct/log_list/v3/log_list_pubkey.pem; RSA 4096,
// SHA-256 of the DER f1d8b68e50210d8e73d9a3e97f571773c52d7f28c0b1a71beee81d8562e6fd85).
const googleLogListKey = `-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEAsu0BHGnQ++W2CTdyZyxv
HHRALOZPlnu/VMVgo2m+JZ8MNbAOH2cgXb8mvOj8flsX/qPMuKIaauO+PwROMjiq
fUpcFm80Kl7i97ZQyBDYKm3MkEYYpGN+skAR2OebX9G2DfDqFY8+jUpOOWtBNr3L
rmVcwx+FcFdMjGDlrZ5JRmoJ/SeGKiORkbbu9eY1Wd0uVhz/xI5bQb0OgII7hEj+
i/IPbJqOHgB8xQ5zWAJJ0DmG+FM6o7gk403v6W3S8qRYiR84c50KppGwe4YqSMkF
bLDleGQWLoaDSpEWtESisb4JiLaY4H+Kk0EyAhPSb+49JfUozYl+lf7iFN3qRq/S
IXXTh6z0S7Qa8EYDhKGCrpI03/+qprwy+my6fpWHi6aUIk4holUCmWvFxZDfixox
K0RlqbFDl2JXMBquwlQpm8u5wrsic1ksIv9z8x9zh4PJqNpCah0ciemI3YGRQqSe
/mRRXBiSn9YQBUPcaeqCYan+snGADFwHuXCd9xIAdFBolw9R9HTedHGUfVXPJDiF
4VusfX6BRR/qaadB+bqEArF/TzuDUr6FvOR4o8lUUxgLuZ/7HO+bHnaPFKYHHSm+
+z1lVDhhYuSZ8ax3T0C3FZpb7HMjZtpEorSV5ElKJEJwrhrBCMOD8L01EoSPrGlS
1w22i9uGHMn/uGQKo28u7AsCAwEAAQ==
-----END PUBLIC KEY-----
`;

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
const buildMode = process.env.KT_BUILD_MODE || 'log';
if (!['log', 'warn'].includes(buildMode)) {
    console.error('key-transparency: KT_BUILD_MODE must be log or warn');
    process.exit(1);
}
if (buildDomain !== '' && process.env.KT_E2E_TEST === '1') {
    console.error('key-transparency: KT_E2E_TEST is for the browser tests, not a build with KT_BUILD_DOMAIN');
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
        '// Read once, when the app loads, and frozen: later changes to the global do nothing.\n' +
        'const vaultdriveKT = ((): Readonly<{ domain: string; vrfKey: string }> | undefined => {\n' +
        `    const kt = ${source};\n` +
        "    if (!kt || typeof kt.domain !== 'string' || typeof kt.vrfKey !== 'string') {\n" +
        '        return undefined;\n' +
        '    }\n' +
        '    if (!/^[0-9a-f]{64}$/.test(kt.vrfKey) || !/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\\.)+[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(kt.domain)) {\n' +
        '        return undefined;\n' +
        '    }\n' +
        '    return Object.freeze({ domain: kt.domain, vrfKey: kt.vrfKey });\n' +
        '})();\n' +
        'export const getVaultdriveKT = () => vaultdriveKT;\n' +
        `// ${marker}: true when KT_BUILD_DOMAIN compiled the settings in.\n` +
        `export const vaultdriveKTPinned: boolean = ${buildDomain !== '' ? 'true' : 'false'};\n` +
        `// ${marker}: KT_BUILD_MODE=warn, warnings on whatever the server says.\n` +
        `export const vaultdriveKTPinnedWarn: boolean = ${buildDomain !== '' && buildMode === 'warn' ? 'true' : 'false'};\n\n` +
        '/**\n * Derive which base domain is being used, whether production or test\n */'
);
// With the settings compiled in, the server cannot turn verification off: it is
// on whatever its feature flags say, with warnings when the server turns them on
// or the build does (KT_BUILD_MODE=warn).
patch(
    'packages/key-transparency/lib/helpers/ktActivation.ts',
    'export const getKTFlag = ({ logOnly, showUI }: { logOnly: boolean; showUI: boolean }): KtFeatureEnum => {\n',
    'export const getKTFlag = ({ logOnly, showUI }: { logOnly: boolean; showUI: boolean }): KtFeatureEnum => {\n' +
        `    // ${marker}: KT_BUILD_DOMAIN, always on.\n` +
        '    if (vaultdriveKTPinned) {\n' +
        '        return showUI || vaultdriveKTPinnedWarn ? KtFeatureEnum.ENABLE_UI : KtFeatureEnum.ENABLE_CORE;\n' +
        '    }\n'
);
patch(
    'packages/key-transparency/lib/helpers/ktActivation.ts',
    '        if (mailSettings?.KT === KEY_TRANSPARENCY_SETTING.ENABLED) {\n',
    `        // ${marker}: KT_BUILD_MODE=warn, warnings shown whatever the mail settings say.\n` +
        '        if (vaultdriveKTPinnedWarn || mailSettings?.KT === KEY_TRANSPARENCY_SETTING.ENABLED) {\n'
);
// With the settings compiled in, the server's clock (the Date header, which
// serverTime() follows) cannot turn key transparency off: a skewed clock leaves
// it on, where verification then fails, and the CT list's age is measured on
// this device's clock.
patch(
    'packages/key-transparency/lib/shared/ktStatus.ts',
    '    const keyTransparencyDataAge = serverTime().getTime() - ctLogTimestamp.getTime();\n',
    `    // ${marker}: KT_BUILD_DOMAIN, this device's clock.\n` +
        '    const keyTransparencyDataAge = (vaultdriveKTPinned ? Date.now() : serverTime().getTime()) - ctLogTimestamp.getTime();\n'
);
patch(
    'packages/key-transparency/lib/shared/ktStatus.ts',
    '    if (Math.abs(timeOffset) > 24 * HOUR) {\n',
    `    // ${marker}: KT_BUILD_DOMAIN, a skewed server clock does not turn it off.\n` +
        '    if (!vaultdriveKTPinned && Math.abs(timeOffset) > 24 * HOUR) {\n'
);
patch(
    'packages/key-transparency/lib/shared/ktStatus.ts',
    "import { getBaseDomain } from '../helpers/utils';\n",
    `// ${marker}: vaultdriveKTPinned.\n` + "import { getBaseDomain, vaultdriveKTPinned } from '../helpers/utils';\n"
);
patch(
    'packages/key-transparency/lib/helpers/ktActivation.ts',
    "import { KtFeatureEnum, isKTActive } from '../shared/ktStatus';\n",
    "import { KtFeatureEnum, isKTActive } from '../shared/ktStatus';\n" +
        `// ${marker}: vaultdriveKTPinned.\n` +
        "import { vaultdriveKTPinned, vaultdriveKTPinnedWarn } from './utils';\n"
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
        list = await fetchLogList();
    } catch (e) {
        console.warn(`key-transparency: CT log list not fetched (${e.message}); keeping the one from ${pinned[1]}`);
    }
    let effective = pinned[1];
    if (list && Date.parse(list.log_list_timestamp) > Date.parse(pinned[1])) {
        writeFileSync(
            path,
            text.replace(m[0], `// ${marker}: Google's CT log list at build time.\nexport const ctLogs = ${JSON.stringify(list, null, 4)};\n`)
        );
        effective = list.log_list_timestamp;
    }
    // The clients turn key transparency off 70 days after the list was made.
    const age = Math.floor((Date.now() - Date.parse(effective)) / 86400000);
    console.log(
        `key-transparency: CT log list of ${effective} (${age} days old; without a newer one from the server, ` +
            `key transparency stops ${70 - age} days from now)`
    );
    if (age > 30 && process.env.KT_E2E_TEST !== '1' && process.env.KT_ALLOW_OLD_CT_LIST !== '1') {
        console.error(
            'key-transparency: the CT log list is over 30 days old, so key transparency would switch itself off soon after ' +
                'this build is deployed unless the server serves a newer one. Let the build reach www.gstatic.com, or set ' +
                'KT_ALLOW_OLD_CT_LIST=1 when the server keeps its own list (docs/key-transparency.md, "The CT log list").'
        );
        process.exit(1);
    }
}

// 3. A newer CT log list from the server. The clients check Google's
// signature on it (RSASSA-PKCS1-v1_5, SHA-256, Google's key above) and its
// shape, and use it, for the 70-day check and for the SCTs, only when it is
// newer than the compiled one. Anything else (no list, a failed request, a
// bad signature) leaves the compiled list, so the server can neither make up
// a list nor roll the clients back.
{
    const path = join(root, certs);
    const text = readFileSync(path, 'utf8');
    if (!text.includes('export const vaultdriveCtLogs')) {
        const spki = googleLogListKey.replace(/-----[A-Z ]+-----|\s/g, '');
        writeFileSync(
            path,
            text +
                `
// ${marker}: Google's CT log list from the server, when newer than ctLogs.
const vaultdriveGoogleLogListKey = '${spki}';
const vaultdriveValidLogList = (list: any): boolean =>
    !!list &&
    typeof list.log_list_timestamp === 'string' &&
    !Number.isNaN(Date.parse(list.log_list_timestamp)) &&
    Array.isArray(list.operators) &&
    list.operators.length > 0 &&
    list.operators.every(
        (op: any) =>
            !!op &&
            typeof op.name === 'string' &&
            Array.isArray(op.logs) &&
            Array.isArray(op.tiled_logs) &&
            [...op.logs, ...op.tiled_logs].every(
                (log: any) =>
                    !!log &&
                    typeof log.log_id === 'string' &&
                    /^[A-Za-z0-9+/]{43}=$/.test(log.log_id) &&
                    typeof log.key === 'string' &&
                    /^[A-Za-z0-9+/]+=*$/.test(log.key) &&
                    (log.state === undefined || (typeof log.state === 'object' && log.state !== null))
            )
    );
const vaultdriveFetchCtLogs = async (): Promise<typeof ctLogs> => {
    const res = await fetch('/api/kt/ct-log-list', { credentials: 'omit', cache: 'no-cache' });
    if (!res.ok) {
        return ctLogs;
    }
    const body = await res.json();
    if (typeof body?.LogList !== 'string' || typeof body?.Signature !== 'string') {
        return ctLogs;
    }
    const data = Uint8Array.fromBase64(body.LogList);
    const key = await crypto.subtle.importKey(
        'spki',
        Uint8Array.fromBase64(vaultdriveGoogleLogListKey),
        { name: 'RSASSA-PKCS1-v1_5', hash: 'SHA-256' },
        false,
        ['verify']
    );
    if (!(await crypto.subtle.verify('RSASSA-PKCS1-v1_5', key, Uint8Array.fromBase64(body.Signature), data))) {
        console.warn('[KeyTransparency] the server sent a CT log list without a valid Google signature; ignored');
        return ctLogs;
    }
    const list = JSON.parse(new TextDecoder().decode(data));
    if (!vaultdriveValidLogList(list) || Date.parse(list.log_list_timestamp) <= Date.parse(ctLogs.log_list_timestamp)) {
        return ctLogs;
    }
    return list as typeof ctLogs;
};
let vaultdriveCtLogsPromise: Promise<typeof ctLogs> | undefined;
// The list to use: fetched once per page, again after a failed request.
export const vaultdriveCtLogs = (): Promise<typeof ctLogs> => {
    if (!vaultdriveCtLogsPromise) {
        vaultdriveCtLogsPromise = vaultdriveFetchCtLogs().catch(() => {
            vaultdriveCtLogsPromise = undefined;
            return ctLogs;
        });
    }
    return vaultdriveCtLogsPromise;
};
`
        );
    }
}
patch(
    'packages/key-transparency/lib/shared/ktStatus.ts',
    '    const { KT_DATA_VALIDITY_PERIOD, ctLogs } = await importCertificates();\n',
    `    // ${marker}: the server's CT log list when newer.\n` +
        '    const { KT_DATA_VALIDITY_PERIOD, vaultdriveCtLogs } = await importCertificates();\n' +
        '    const ctLogs = await vaultdriveCtLogs();\n'
);
patch(
    'packages/key-transparency/lib/shared/ktStatus.ts',
    '    if (keyTransparencyDataAge > KT_DATA_VALIDITY_PERIOD) {\n        return false;\n',
    '    if (keyTransparencyDataAge > KT_DATA_VALIDITY_PERIOD) {\n' +
        `        // ${marker}: say why, rather than switch off silently.\n` +
        "        console.warn('[KeyTransparency] off: the CT log list of ' + ctLogs.log_list_timestamp + ' is over 70 days old and the server has no newer one (docs/key-transparency.md)');\n" +
        '        return false;\n'
);
patch(
    'packages/key-transparency/lib/verification/verifyCertificates.ts',
    '    const { ctLogs } = await importCertificates();\n',
    `    // ${marker}: the server's CT log list when newer.\n` + '    const ctLogs = await (await importCertificates()).vaultdriveCtLogs();\n'
);

// Google's CT log list, checked against Google's signature
// (https://googlechrome.github.io/CertificateTransparency/log_lists.html).
async function fetchLogList() {
    const base = 'https://www.gstatic.com/ct/log_list/v3/';
    const get = async (name) => {
        const res = await fetch(base + name, { signal: AbortSignal.timeout(20000) });
        if (!res.ok) {
            throw new Error(`${name}: HTTP ${res.status}`);
        }
        return Buffer.from(await res.arrayBuffer());
    };
    // Fetched together, the two can straddle an update of the list: try again once.
    let json, sig;
    for (let attempt = 0; ; attempt++) {
        [json, sig] = await Promise.all([get('log_list.json'), get('log_list.sig')]);
        if (verify('sha256', json, googleLogListKey, sig)) {
            break;
        }
        if (attempt === 1) {
            throw new Error('bad signature');
        }
    }
    const list = JSON.parse(json.toString('utf8'));
    if (!Array.isArray(list.operators) || list.operators.length === 0 || Number.isNaN(Date.parse(list.log_list_timestamp))) {
        throw new Error('not a v3 log list');
    }
    for (const op of list.operators) {
        if (typeof op.name !== 'string' || !Array.isArray(op.logs) || !Array.isArray(op.tiled_logs)) {
            throw new Error('an operator without a name, logs or tiled_logs');
        }
        for (const log of [...op.logs, ...op.tiled_logs]) {
            if (
                typeof log.log_id !== 'string' ||
                !/^[A-Za-z0-9+/]{43}=$/.test(log.log_id) ||
                typeof log.key !== 'string' ||
                !/^[A-Za-z0-9+/]+=*$/.test(log.key) ||
                (log.state !== undefined && (typeof log.state !== 'object' || log.state === null))
            ) {
                throw new Error('a log with a malformed ID, key or state');
            }
        }
    }
    return list;
}

// The browser tests only.
if (process.env.KT_E2E_TEST === '1') {
    patch(
        certs,
        'export const rootCertificates: Map<KT_CERTIFICATE_ISSUER, string[]> = new Map([\n',
        `// ${marker}: KT_E2E_TEST, the page is served from this machine.\n` +
            'const vaultdriveKTTestHost = () => {\n' +
            "    const host: string = (globalThis as any).location?.hostname ?? '';\n" +
            "    return host === 'localhost' || host === '127.0.0.1' || host.endsWith('.vaultdrive.localhost');\n" +
            '};\n\n' +
            'export const rootCertificates: Map<KT_CERTIFICATE_ISSUER, string[]> = new Map([\n'
    );
    patch(
        certs,
        '    [KT_CERTIFICATE_ISSUER.LETSENCRYPT, letsEncryptCerts],\n',
        `    // ${marker}: KT_E2E_TEST, the test authority's roots instead of Let's Encrypt's.\n` +
            '    // Only on a loopback host: anywhere else the real roots stay.\n' +
            '    [KT_CERTIFICATE_ISSUER.LETSENCRYPT, vaultdriveKTTestHost() && Array.isArray((globalThis as any).__vaultdriveKTTest?.roots) ? (globalThis as any).__vaultdriveKTTest.roots : letsEncryptCerts],\n'
    );
    patch(
        'packages/key-transparency/lib/verification/verifyEpochs.ts',
        '    await verifySCT(epochCert, issuerCert);\n',
        `    // ${marker}: KT_E2E_TEST, the test authority adds no SCTs (loopback hosts only).\n` +
            "    if (!['localhost', '127.0.0.1'].includes((globalThis as any).location?.hostname ?? '') && !((globalThis as any).location?.hostname ?? '').endsWith('.vaultdrive.localhost')) {\n" +
            '        await verifySCT(epochCert, issuerCert);\n' +
            '    }\n'
    );
    patch(
        'packages/key-transparency/lib/helpers/utils.ts',
        'export const ktSentryReport = (errorMessage: string, ktErrorType: KT_ERROR_TYPE, extra?: { [key: string]: any }) => {\n',
        'export const ktSentryReport = (errorMessage: string, ktErrorType: KT_ERROR_TYPE, extra?: { [key: string]: any }) => {\n' +
            `    // ${marker}: KT_E2E_TEST, for the tests to see.\n` +
            "    console.warn('[KeyTransparency]', errorMessage);\n"
    );
    // The server's CT log list (3 above): the spec cannot get Google to sign a list, so on a
    // loopback host it may set its own key (window.__vaultdriveKTTestLogListKey, SPKI base64)
    // to sign lists with, and the choice is logged for it to see.
    patch(
        certs,
        '        Uint8Array.fromBase64(vaultdriveGoogleLogListKey),\n',
        `        // ${marker}: KT_E2E_TEST, the spec's own key on a loopback host.\n` +
            "        Uint8Array.fromBase64(vaultdriveKTTestHost() && typeof (globalThis as any).__vaultdriveKTTestLogListKey === 'string' ? (globalThis as any).__vaultdriveKTTestLogListKey : vaultdriveGoogleLogListKey),\n"
    );
    patch(
        certs,
        '    if (!vaultdriveValidLogList(list) || Date.parse(list.log_list_timestamp) <= Date.parse(ctLogs.log_list_timestamp)) {\n        return ctLogs;\n',
        '    if (!vaultdriveValidLogList(list) || Date.parse(list.log_list_timestamp) <= Date.parse(ctLogs.log_list_timestamp)) {\n' +
            `        // ${marker}: KT_E2E_TEST, for the tests to see.\n` +
            "        console.info('[vaultdrive-kt-test] CT log list: compiled ' + ctLogs.log_list_timestamp + ', not the server\\'s ' + list?.log_list_timestamp);\n" +
            '        return ctLogs;\n'
    );
    patch(
        certs,
        '    return list as typeof ctLogs;\n};\n',
        `    // ${marker}: KT_E2E_TEST, for the tests to see.\n` +
            "    console.info('[vaultdrive-kt-test] CT log list: the server\\'s ' + list.log_list_timestamp);\n" +
            '    return list as typeof ctLogs;\n};\n'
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
