/**
 * Generates crypto compatibility test vectors by running Proton's own client
 * code: @protontech/crypto (SRP, OpenPGP via CryptoProxy) and the crypto layer
 * of @protontech/drive-sdk (DriveCrypto).
 *
 * Everything here is throwaway test material. The passwords and private keys
 * in the output exist only so the Go tests can decrypt what the client made.
 *
 * Usage: npm install && npm run generate
 */
import '@protontech/crypto/polyfill';

import { createHash, randomBytes } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';

import { armor, enums } from 'openpgp';

import { CryptoProxy } from '@protontech/crypto';
import { Api as CryptoApi } from '@protontech/crypto/proxy/endpoint/api.ts';
import { computeKeyPassword, generateKeySalt, getRandomSrpVerifier, getSrp } from '@protontech/crypto/srp';
import { DriveCrypto, OpenPGPCryptoWithCryptoProxy } from '@protontech/drive-sdk/src/crypto/index.ts';
import { UploadCryptoService } from '@protontech/drive-sdk/src/internal/upload/cryptoService.ts';

import { SRP_MODULUS_KEY } from './node_modules/@protontech/crypto/src/srp/constants.ts';

// A modulus signed by Proton's SRP modulus key. Clients refuse any modulus
// that is not signed by that key, so the server has to serve one of these.
// Both are public values taken from ProtonMail/go-srp's test suite.
// The modulus this repository's server actually serves (internal/srpmod),
// assembled into a cleartext signed message the same way the server does it.
const srpmodDir = new URL('../../internal/srpmod/', import.meta.url);
const SERVER_MODULUS = {
    id: 'srpmod',
    signed: [
        '-----BEGIN PGP SIGNED MESSAGE-----',
        'Hash: SHA256',
        '',
        readFileSync(new URL('modulus.asc', srpmodDir), 'utf8').trim(),
        armor(enums.armor.signature, readFileSync(new URL('modulus.sig', srpmodDir))).trim(),
    ].join('\n'),
};

const SIGNED_MODULI = [
    SERVER_MODULUS,
    {
        id: 'go-srp-test-1',
        signed: `-----BEGIN PGP SIGNED MESSAGE-----
Hash: SHA256

W2z5HBi8RvsfYzZTS7qBaUxxPhsfHJFZpu3Kd6s1JafNrCCH9rfvPLrfuqocxWPgWDH2R8neK7PkNvjxto9TStuY5z7jAzWRvFWN9cQhAKkdWgy0JY6ywVn22+HFpF4cYesHrqFIKUPDMSSIlWjBVmEJZ/MusD44ZT29xcPrOqeZvwtCffKtGAIjLYPZIEbZKnDM1Dm3q2K/xS5h+xdhjnndhsrkwm9U9oyA2wxzSXFL+pdfj2fOdRwuR5nW0J2NFrq3kJjkRmpO/Genq1UW+TEknIWAb6VzJJJA244K/H8cnSx2+nSNZO3bbo6Ys228ruV9A8m6DhxmS+bihN3ttQ==
-----BEGIN PGP SIGNATURE-----
Version: ProtonMail
Comment: https://protonmail.com

wl4EARYIABAFAlwB1j0JEDUFhcTpUY8mAAD8CgEAnsFnF4cF0uSHKkXa1GIa
GO86yMV4zDZEZcDSJo0fgr8A/AlupGN9EdHlsrZLmTA1vhIx+rOgxdEff28N
kvNM7qIK
=q6vu
-----END PGP SIGNATURE-----`,
    },
    {
        id: 'go-srp-test-2',
        signed: `-----BEGIN PGP SIGNED MESSAGE-----
Hash: SHA256

o4ycZ14/7LfHkuSKWNlpQEh6bwLMVKvo0MFqVq9wHXwkZ/zMcqYaVhqNvLyDB0WY5Uv/Bo23JQsox52lM+4jPydw9/A9saAj8erLCc3ZaZHxOl/a8tlYTq7FeDrbhSSgivwTKJ5Y9otla/U8FATZBxqi7nqDihS5/7x/yK3VRnEsBG1i5DcY1UQK3KD9i9v7N2QTuGFYnRCv0MFsHzrQZWvUa1NsUhozU5PSV5s7hZkb/p6J3B9ybD6+LzuLS9fyLMcVdxzn2WUXG7JLeBbqsoECUfq9KP2waTzVLELOenWUV1wbioceJsaiP97ViwNJdnKx1ICoYu2c+z8ctVcqlw==
-----BEGIN PGP SIGNATURE-----
Version: ProtonMail
Comment: https://protonmail.com

wl4EARYIABAFAlwB1j0JEDUFhcTpUY8mAAB02wD5AOhMNS/K6/nvaeRhTr5n
iDGMalQccYlb58XzUEhqf3sBAOcTsz0fP3PVdMQYBbqcBl9Y6LGIG9DF4B4H
ZeLCoyYN
=cAxM
-----END PGP SIGNATURE-----
`,
    },
];

const b64 = (u: Uint8Array) => Buffer.from(u).toString('base64');
const hex = (u: Uint8Array) => Buffer.from(u).toString('hex');
const utf8 = (s: string) => new TextEncoder().encode(s);
const sha256 = (u: Uint8Array) => new Uint8Array(createHash('sha256').update(u).digest());
const sha1hex = (u: Uint8Array) => createHash('sha1').update(u).digest('hex');
const sha512 = (u: Uint8Array) => new Uint8Array(createHash('sha512').update(u).digest());

CryptoApi.init({});
CryptoProxy.setEndpoint(new CryptoApi(), (endpoint) => endpoint.clearKeyStore());

// ---------------------------------------------------------------------------
// SRP. The client half is Proton's getSrp/getRandomSrpVerifier. The server
// half (choosing b and computing B) is done here with plain bigint math so a
// complete handshake can be recorded; the Go tests replay it with go-srp.
// ---------------------------------------------------------------------------
const SRP_LEN = 256;
const leToBig = (u: Uint8Array) => BigInt('0x' + (hex(Uint8Array.from(u).reverse()) || '0'));
const bigToLe = (n: bigint, len: number) => {
    const out = new Uint8Array(len);
    for (let i = 0; i < len; i++) {
        out[i] = Number(n & 0xffn);
        n >>= 8n;
    }
    return out;
};
const modPow = (base: bigint, exp: bigint, mod: bigint) => {
    let result = 1n;
    base %= mod;
    while (exp > 0n) {
        if (exp & 1n) {
            result = (result * base) % mod;
        }
        base = (base * base) % mod;
        exp >>= 1n;
    }
    return result;
};
const expandHash = (u: Uint8Array) =>
    Buffer.concat([0, 1, 2, 3].map((i) => sha512(Buffer.concat([u, Uint8Array.of(i)]))));

async function srpHandshake(signedModulus: string, username: string, password: string) {
    const { version, salt, verifier } = await getRandomSrpVerifier({ Modulus: signedModulus }, { username, password });

    const modulusB64 = signedModulus.split('\n').find((line) => /^[A-Za-z0-9+/]{340,}={0,2}$/.test(line.trim()))!;
    const modulusLe = new Uint8Array(Buffer.from(modulusB64, 'base64'));
    const N = leToBig(modulusLe);
    const g = 2n;
    const k = leToBig(expandHash(Buffer.concat([bigToLe(g, SRP_LEN), modulusLe]))) % N;
    const v = leToBig(Buffer.from(verifier, 'base64'));
    const serverSecretLe = new Uint8Array(randomBytes(SRP_LEN));
    const b = leToBig(serverSecretLe);
    const B = (k * v + modPow(g, b, N)) % N;
    const serverEphemeral = b64(bigToLe(B, SRP_LEN));

    const proofs = await getSrp(
        { Version: version, Modulus: signedModulus, ServerEphemeral: serverEphemeral, Salt: salt },
        { username, password },
    );
    const wrong = await getSrp(
        { Version: version, Modulus: signedModulus, ServerEphemeral: serverEphemeral, Salt: salt },
        { username, password: password + 'x' },
    );

    return {
        version,
        username,
        password,
        modulusBase64: modulusB64,
        salt,
        verifier,
        serverSecret: b64(serverSecretLe),
        serverEphemeral,
        clientEphemeral: proofs.clientEphemeral,
        clientProof: proofs.clientProof,
        expectedServerProof: proofs.expectedServerProof,
        sharedSession: b64(proofs.sharedSession),
        wrongPassword: {
            clientEphemeral: wrong.clientEphemeral,
            clientProof: wrong.clientProof,
        },
    };
}

// ---------------------------------------------------------------------------
// Drive crypto, through the SDK's DriveCrypto class.
// ---------------------------------------------------------------------------
const telemetry = {
    getLogger: () => ({ debug() {}, info() {}, warn() {}, error() {} }),
    recordMetric() {},
} as any;

const srpModule = {
    generateKeySalt,
    computeKeyPassword,
    getSrpVerifier: async (password: string) => {
        const { version, salt, verifier } = await getRandomSrpVerifier(
            { Modulus: SIGNED_MODULI[0].signed },
            { password },
        );
        return { modulusId: SIGNED_MODULI[0].id, version, salt, verifier };
    },
} as any;

const openPGP = new OpenPGPCryptoWithCryptoProxy(CryptoProxy as any);
const drive = new DriveCrypto(telemetry, openPGP, srpModule);
const upload = new UploadCryptoService(telemetry, drive, {} as any);

const exportUnlocked = (privateKey: any) => CryptoProxy.exportPrivateKey({ privateKey, passphrase: null });
const exportPublic = (key: any) => CryptoProxy.exportPublicKey({ key });
const sessionKeyOut = (sk: any) => ({
    data: b64(sk.data),
    algorithm: sk.algorithm,
    aeadAlgorithm: sk.aeadAlgorithm ?? null,
});

/**
 * Account keys the way Proton's web client creates them: a user key locked
 * with the bcrypt-derived key password, and an address key locked with a
 * random token that is encrypted to, and signed by, the user key.
 */
async function makeAccount(email: string, password: string, pqc: boolean) {
    const keySalt = generateKeySalt();
    const keyPassword = await computeKeyPassword(password, keySalt);
    const keyOptions: any = pqc
        ? { type: 'pqc', config: { v6Keys: true } }
        : { type: 'ecc', curve: 'ed25519Legacy' };

    const userKey = await CryptoProxy.generateKey({ userIDs: [{ name: email, email }], ...keyOptions });
    const addressKey = await CryptoProxy.generateKey({ userIDs: [{ name: email, email }], ...keyOptions });

    const token = hex(crypto.getRandomValues(new Uint8Array(32)));
    const { message: armoredToken, signature: armoredTokenSignature } = await CryptoProxy.encryptMessage({
        textData: token,
        encryptionKeys: userKey,
        signingKeys: userKey,
        detached: true,
    });

    return {
        refs: { userKey, addressKey },
        out: {
            email,
            password,
            keySalt,
            keyPassword,
            userKey: {
                armoredPrivateKey: await CryptoProxy.exportPrivateKey({ privateKey: userKey, passphrase: keyPassword }),
                armoredPublicKey: await exportPublic(userKey),
                fingerprint: userKey.getFingerprint(),
                version: userKey.getVersion(),
            },
            addressKey: {
                armoredPrivateKey: await CryptoProxy.exportPrivateKey({ privateKey: addressKey, passphrase: token }),
                armoredPublicKey: await exportPublic(addressKey),
                armoredToken,
                armoredTokenSignature,
                token,
                fingerprint: addressKey.getFingerprint(),
                version: addressKey.getVersion(),
            },
        },
    };
}

const keyOut = async (k: Awaited<ReturnType<DriveCrypto['generateKey']>>) => ({
    armoredKey: k.encrypted.armoredKey,
    armoredPassphrase: k.encrypted.armoredPassphrase,
    armoredPassphraseSignature: k.encrypted.armoredPassphraseSignature,
    passphrase: k.decrypted.passphrase,
    passphraseSessionKey: sessionKeyOut(k.decrypted.passphraseSessionKey),
    armoredPublicKey: await exportPublic(k.decrypted.key),
});

/** Mirrors SharesCryptoService.generateVolumeBootstrap. */
async function makeVolume(addressKey: any) {
    const shareKey = await drive.generateKey([addressKey], addressKey);
    const rootKey = await drive.generateKey([shareKey.decrypted.key], addressKey);
    const { armoredNodeName } = await drive.encryptNodeName('root', undefined, shareKey.decrypted.key, addressKey);
    const { armoredHashKey, hashKey } = await drive.generateHashKey(rootKey.decrypted.key);
    return {
        refs: { shareKey, rootKey, rootHashKey: hashKey },
        out: {
            share: await keyOut(shareKey),
            root: {
                ...(await keyOut(rootKey)),
                name: 'root',
                armoredName: armoredNodeName,
                armoredHashKey,
                hashKey: b64(hashKey),
            },
        },
    };
}

/** Mirrors NodesCryptoService.createFolder. */
async function makeFolder(name: string, parent: { key: any; hashKey: Uint8Array<ArrayBuffer> }, addressKey: any) {
    const nodeKey = await drive.generateKey([parent.key], addressKey);
    const { armoredNodeName } = await drive.encryptNodeName(name, undefined, parent.key, addressKey);
    const nameHash = await drive.generateLookupHash(name, parent.hashKey);
    const { armoredHashKey, hashKey } = await drive.generateHashKey(nodeKey.decrypted.key);
    const xattr = JSON.stringify({ Common: { ModificationTime: '2026-01-02T03:04:05.000Z' } });
    const { armoredExtendedAttributes } = await drive.encryptExtendedAttributes(xattr, nodeKey.decrypted.key, addressKey);
    return {
        refs: { nodeKey, hashKey },
        out: {
            ...(await keyOut(nodeKey)),
            name,
            armoredName: armoredNodeName,
            nameHash,
            armoredHashKey,
            hashKey: b64(hashKey),
            extendedAttributes: xattr,
            armoredExtendedAttributes,
        },
    };
}

/**
 * Mirrors the upload path: UploadCryptoService.generateFileCrypto, encryptBlock,
 * encryptThumbnail, the manifest built in StreamUploader.getManifest, and
 * commitFile. `enableAead` selects the node key flavour: the SDK always passes
 * true for new files; false reproduces files made by older clients.
 */
async function makeFile(
    name: string,
    blocks: Uint8Array<ArrayBuffer>[],
    thumbnails: { type: number; data: Uint8Array<ArrayBuffer> }[],
    parent: { key: any; hashKey: Uint8Array<ArrayBuffer> },
    addressKey: any,
    enableAead: boolean,
) {
    const nodeKey = await drive.generateKey([parent.key], addressKey, { enableAead });
    const { armoredNodeName } = await drive.encryptNodeName(name, undefined, parent.key, addressKey);
    const nameHash = await drive.generateLookupHash(name, parent.hashKey);
    const contentKey = await drive.generateContentKey(nodeKey.decrypted.key);
    const sessionKey = contentKey.decrypted.contentKeyPacketSessionKey;

    // Small-file rule from SmallFileBlockVerifier: the verification code is the
    // last 32 bytes of the content key packet.
    const verificationCode = contentKey.encrypted.contentKeyPacket.slice(-32);
    const draftKeys = {
        key: nodeKey.decrypted.key,
        contentKeyPacketSessionKey: sessionKey,
        signingKeys: { email: 'unused', addressId: 'unused', nameAndPassphraseSigningKey: addressKey, contentSigningKey: addressKey },
    } as any;

    const blocksOut = [];
    const blockHashes: Uint8Array[] = [];
    for (let i = 0; i < blocks.length; i++) {
        const encrypted = await upload.encryptBlock(
            (data) => upload.verifyBlock(sessionKey, verificationCode, data),
            draftKeys,
            blocks[i],
            i + 1,
        );
        const hash = new Uint8Array(await encrypted.hashPromise);
        blockHashes.push(hash);
        blocksOut.push({
            index: encrypted.index,
            plaintext: b64(blocks[i]),
            encrypted: b64(encrypted.encryptedData),
            sha256: b64(hash),
            armoredEncSignature: encrypted.armoredSignature,
            verificationToken: b64(encrypted.verificationToken),
        });
    }

    const thumbsOut = [];
    const thumbHashes: { type: number; hash: Uint8Array }[] = [];
    for (const thumbnail of thumbnails) {
        const encrypted = await upload.encryptThumbnail(draftKeys, { type: thumbnail.type, thumbnail: thumbnail.data } as any);
        const hash = new Uint8Array(await encrypted.hashPromise);
        thumbHashes.push({ type: thumbnail.type, hash });
        thumbsOut.push({
            type: thumbnail.type,
            plaintext: b64(thumbnail.data),
            encrypted: b64(encrypted.encryptedData),
            sha256: b64(hash),
        });
    }

    // Manifest: thumbnail hashes ordered by type, then block hashes ordered by index.
    thumbHashes.sort((a, b) => a.type - b.type);
    const manifest = new Uint8Array(Buffer.concat([...thumbHashes.map((t) => t.hash), ...blockHashes]));

    const content = Buffer.concat(blocks);
    const xattr = JSON.stringify({
        Common: {
            ModificationTime: '2026-01-02T03:04:05.000Z',
            Size: content.length,
            BlockSizes: blocks.map((block) => block.length),
            Digests: { SHA1: sha1hex(content) },
        },
    });
    const commit = await upload.commitFile(draftKeys, manifest, xattr);

    return {
        ...(await keyOut(nodeKey)),
        enableAead,
        name,
        armoredName: armoredNodeName,
        nameHash,
        contentKeyPacket: contentKey.encrypted.base64ContentKeyPacket,
        armoredContentKeyPacketSignature: contentKey.encrypted.armoredContentKeyPacketSignature,
        contentSessionKey: sessionKeyOut(sessionKey),
        verificationCode: b64(verificationCode),
        blocks: blocksOut,
        thumbnails: thumbsOut,
        manifest: b64(manifest),
        armoredManifestSignature: commit.armoredManifestSignature,
        extendedAttributes: xattr,
        armoredExtendedAttributes: commit.armoredExtendedAttributes,
        contentSha1: sha1hex(content),
    };
}

// Deterministic "file content" so the vectors are easy to eyeball.
const pattern = (length: number, seed: number) => {
    const out = new Uint8Array(length);
    for (let i = 0; i < length; i++) {
        out[i] = (i * 31 + seed) & 0xff;
    }
    return out;
};

async function makeDriveTree(account: Awaited<ReturnType<typeof makeAccount>>) {
    const addressKey = account.refs.addressKey;
    const volume = await makeVolume(addressKey);
    const root = { key: volume.refs.rootKey.decrypted.key, hashKey: volume.refs.rootHashKey };
    const folder = await makeFolder('Documents 文档', root, addressKey);
    const inFolder = { key: folder.refs.nodeKey.decrypted.key, hashKey: folder.refs.hashKey };

    const thumbnails = [
        { type: 2, data: pattern(900, 7) },
        { type: 1, data: pattern(300, 3) },
    ];
    const fileAead = await makeFile('photo.jpg', [pattern(5000, 1), pattern(1234, 2)], thumbnails, inFolder, addressKey, true);
    const fileLegacy = await makeFile('notes.txt', [utf8('hello proton drive\n')], [], inFolder, addressKey, false);
    const fileEmpty = await makeFile('empty.bin', [], [], inFolder, addressKey, true);

    // Rename: the SDK reuses the name session key (encryptNodeName with sessionKey).
    const nameSessionKey = await drive.decryptSessionKey(folder.out.armoredName, root.key);
    const renamed = await drive.encryptNodeName('Renamed', nameSessionKey, root.key, addressKey);
    const rename = {
        newName: 'Renamed',
        armoredName: renamed.armoredNodeName,
        nameHash: await drive.generateLookupHash('Renamed', root.hashKey),
    };

    return { volume, folder, out: { ...volume.out, folder: folder.out, rename, files: [fileAead, fileLegacy, fileEmpty] } };
}

async function makeSharing(tree: Awaited<ReturnType<typeof makeDriveTree>>, inviter: any, invitee: any) {
    const shareSessionKey = tree.volume.refs.shareKey.decrypted.passphraseSessionKey;
    const invitation = await drive.encryptInvitation(shareSessionKey, invitee.refs.addressKey, inviter.refs.addressKey);
    const accept = await drive.acceptInvitation(invitation.base64KeyPacket, [invitee.refs.addressKey], invitee.refs.addressKey);
    const external = await drive.encryptExternalInvitation(shareSessionKey, inviter.refs.addressKey, 'outsider@example.com');

    const urlPassword = 'GeneratedPw12custom';
    const link = await drive.encryptPublicLinkPasswordAndSessionKey(urlPassword, inviter.refs.addressKey, shareSessionKey);

    return {
        contexts: {
            inviter: 'drive.share-member.inviter',
            member: 'drive.share-member.member',
            externalInvitation: 'drive.share-member.external-invitation',
        },
        shareSessionKey: sessionKeyOut(shareSessionKey),
        invitation: {
            keyPacket: invitation.base64KeyPacket,
            keyPacketSignature: invitation.base64KeyPacketSignature,
            sessionKeySignature: accept.base64SessionKeySignature,
        },
        externalInvitation: {
            inviteeEmail: 'outsider@example.com',
            signedPayload: 'outsider@example.com|' + b64(shareSessionKey.data),
            signature: external.base64ExternalInvitationSignature,
        },
        publicLink: {
            password: urlPassword,
            armoredPassword: link.armoredPassword,
            sharePassphraseKeyPacket: link.base64SharePassphraseKeyPacket,
            sharePasswordSalt: link.base64SharePasswordSalt,
            saltedPassphrase: await computeKeyPassword(urlPassword, link.base64SharePasswordSalt),
            srp: link.srp,
        },
    };
}

async function makePostQuantum() {
    const account = await makeAccount('pq@example.com', 'pq-password', true);
    const { userKey, addressKey } = account.refs;

    const describe = (key: any) => ({
        primaryAlgorithm: key.getAlgorithmInfo().algorithm,
        subkeyAlgorithms: key.subkeys.map((subkey: any) => subkey.getAlgorithmInfo().algorithm),
    });

    const plaintext = 'post-quantum hello';
    const { message: armoredMessage } = await CryptoProxy.encryptMessage({
        textData: plaintext,
        encryptionKeys: addressKey,
        signingKeys: addressKey,
    });
    const signedData = utf8('signed with ML-DSA-65 + Ed25519');
    const armoredSignature = await CryptoProxy.signMessage({
        binaryData: signedData,
        signingKeys: addressKey,
        detached: true,
        format: 'armored',
    });

    // The same Drive bootstrap, rooted in a post-quantum address key. The
    // share key passphrase is then protected by ML-KEM-768 + X25519.
    const tree = await makeDriveTree(account);

    return {
        account: account.out,
        userKeyAlgorithms: describe(userKey),
        addressKeyAlgorithms: describe(addressKey),
        message: { plaintext, armoredMessage },
        signature: { data: b64(signedData), armoredSignature },
        drive: tree.out,
    };
}

async function main() {
    const alice = await makeAccount('alice@example.com', 'correct horse battery staple', false);
    const bob = await makeAccount('bob@example.com', 'bob-password', false);
    const tree = await makeDriveTree(alice);

    const vectors = {
        about: {
            generatedBy: 'tools/cryptovectors/generate.mts',
            packages: { '@protontech/crypto': '2.2.0', '@protontech/drive-sdk': '0.25.0' },
            warning: 'Test material only. Every key and password here is public and must never be used for real data.',
        },
        srp: {
            // The key every client has compiled in to check the modulus signature.
            modulusKey: SRP_MODULUS_KEY,
            modulusKeyFingerprint: (await CryptoProxy.importPublicKey({ armoredKey: SRP_MODULUS_KEY })).getFingerprint(),
            signedModuli: SIGNED_MODULI,
            handshakes: [
                await srpHandshake(SIGNED_MODULI[0].signed, 'alice', alice.out.password),
                await srpHandshake(SIGNED_MODULI[1].signed, 'bob', 'pässwörd ✓ unicode'),
                await srpHandshake(SIGNED_MODULI[2].signed, 'carol', 'x'),
            ],
            keyPasswords: [
                { password: alice.out.password, salt: alice.out.keySalt, keyPassword: alice.out.keyPassword },
                { password: 'pässwörd ✓ unicode', salt: b64(Uint8Array.from({ length: 16 }, (_, i) => i)), keyPassword: '' },
            ],
        },
        accounts: { alice: alice.out, bob: bob.out },
        drive: tree.out,
        sharing: await makeSharing(tree, alice, bob),
        postQuantum: await makePostQuantum(),
    };
    const unicode = vectors.srp.keyPasswords[1];
    unicode.keyPassword = await computeKeyPassword(unicode.password, unicode.salt);

    const target = process.argv[2] ?? 'vectors.json';
    writeFileSync(target, JSON.stringify(vectors, null, 2) + '\n');
    console.log(`wrote ${target}`);
    await CryptoProxy.releaseEndpoint();
}

await main();
