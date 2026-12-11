// vaultdrive: the post-quantum profile of new keys (web/scripts/crypto-profile.mjs, docs/crypto-cnsa.md).
//
// Every key the apps make is a v6 post-quantum key. The server says which kind
// (GET /core/v4/crypto/profile):
//   standard  ML-DSA-65 + Ed25519 and ML-KEM-768 + X25519 (Proton's own, OpenPGP.js type 'pqc')
//   cnsa      ML-DSA-87 + ECDSA P-521 and ML-KEM-1024 + ECDH P-521 (type 'pqc-cnsa',
//             draft-ietf-openpgp-nist-bp-comp algorithms 42 and 38)
// Account keys follow KEYGEN_CONFIGS[KEYGEN_TYPES.PQC], which this module points at the profile.
// Share, folder and file keys are made by the Drive SDK and the older Drive code, which read
// the same profile through globalThis.__vaultdriveCryptoProfile (a promise of 'standard' or
// 'cnsa', set here, or fetched by the SDK patch itself on pages that never sign in, such as
// public links).
import type { Api } from '../interfaces/Api';
import { KEYGEN_CONFIGS, KEYGEN_TYPES } from '../constants';

export type CryptoProfile = 'standard' | 'cnsa';

export const CRYPTO_PROFILE_ALGORITHMS = {
    standard: { type: 'pqc', signing: 'pqc_mldsa_ed25519', encryption: 'pqc_mlkem_x25519' },
    cnsa: { type: 'pqc-cnsa', signing: 'pqc_mldsa87_p521', encryption: 'pqc_mlkem1024_p521' },
} as const;

let current: CryptoProfile = 'standard';

export const getCryptoProfile = () => current;

export const setCryptoProfile = (profile: unknown) => {
    current = profile === 'cnsa' ? 'cnsa' : 'standard';
    // The shared key generation config every account key flow uses.
    (KEYGEN_CONFIGS[KEYGEN_TYPES.PQC] as { type?: string }).type = CRYPTO_PROFILE_ALGORITHMS[current].type;
    (globalThis as any).__vaultdriveCryptoProfile = Promise.resolve(current);
    return current;
};

/** Whether a key is a key of the current profile (its primary key's algorithm). */
export const isCryptoProfileKey = (key: { getAlgorithmInfo: () => { algorithm: string } }) =>
    key.getAlgorithmInfo().algorithm === CRYPTO_PROFILE_ALGORITHMS[current].signing;

/** Asks the server for the profile. On failure the apps keep making standard keys. */
export const loadCryptoProfile = async (api: Api): Promise<CryptoProfile> => {
    try {
        const { Profile } = await api<{ Profile?: string }>({ url: 'core/v4/crypto/profile', method: 'get', silence: true });
        return setCryptoProfile(Profile);
    } catch (e) {
        console.warn('crypto profile', e);
        return setCryptoProfile(current);
    }
};

/**
 * The profile for share, folder and file keys. The signed-in apps set it before they make any;
 * a page that never signs in (a public link, a Docs page opened on its own) asks the server once.
 * The Drive SDK patch in web/scripts/crypto-profile.mjs does the same.
 */
export const getDriveCryptoProfile = (): Promise<CryptoProfile> =>
    ((globalThis as any).__vaultdriveCryptoProfile ??= fetch('/api/core/v4/crypto/profile', { credentials: 'same-origin' })
        .then((r) => (r.ok ? r.json() : {}))
        .then(
            (j: { Profile?: string }) => (j.Profile === 'cnsa' ? 'cnsa' : 'standard'),
            () => 'standard'
        ));

/** generateKey options for a share, folder or file key of the profile. */
export const getDriveKeyGenConfig = async () => {
    const profile = await getDriveCryptoProfile();
    return { type: CRYPTO_PROFILE_ALGORITHMS[profile].type, config: { v6Keys: true as const } } as any;
};
