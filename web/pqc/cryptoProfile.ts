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
    if (profile !== 'cnsa' && profile !== 'standard') {
        throw new Error('crypto profile: the server named no profile');
    }
    current = profile;
    // The shared key generation config every account key flow uses.
    (KEYGEN_CONFIGS[KEYGEN_TYPES.PQC] as { type?: string }).type = CRYPTO_PROFILE_ALGORITHMS[current].type;
    (globalThis as any).__vaultdriveCryptoProfile = Promise.resolve(current);
    return current;
};

/** Whether a key is a key of the current profile (its primary key's algorithm). */
export const isCryptoProfileKey = (key: { getAlgorithmInfo: () => { algorithm: string } }) =>
    key.getAlgorithmInfo().algorithm === CRYPTO_PROFILE_ALGORITHMS[current].signing;

/**
 * Asks the server for the profile. It fails closed: when the server cannot be asked, or names no
 * profile, this throws and no profile is set, so no key is made on a guess (the server refuses
 * keys weaker than its profile anyway). The next attempt asks again.
 */
export const loadCryptoProfile = async (api: Api): Promise<CryptoProfile> => {
    const { Profile } = await api<{ Profile?: string }>({ url: 'core/v4/crypto/profile', method: 'get', silence: true });
    return setCryptoProfile(Profile);
};

/**
 * The profile for share, folder and file keys. The signed-in apps set it before they make any;
 * a page that never signs in (a public link, a Docs page opened on its own) asks the server once.
 * The Drive SDK patch in web/scripts/crypto-profile.mjs does the same.
 */
export const getDriveCryptoProfile = (): Promise<CryptoProfile> =>
    ((globalThis as any).__vaultdriveCryptoProfile ??= fetch('/api/core/v4/crypto/profile', { credentials: 'same-origin' })
        .then((r) => (r.ok ? r.json() : Promise.reject(new Error(`crypto profile: ${r.status}`))))
        .then((j: { Profile?: string }) =>
            j.Profile === 'cnsa' || j.Profile === 'standard' ? j.Profile : Promise.reject(new Error('crypto profile: none named'))
        )
        // Fail closed: no key without a profile. The failure is not kept, so the next key asks again.
        .catch((e: unknown) => {
            (globalThis as any).__vaultdriveCryptoProfile = undefined;
            throw e;
        }));

/** generateKey options for a share, folder or file key of the profile. */
export const getDriveKeyGenConfig = async () => {
    const profile = await getDriveCryptoProfile();
    return { type: CRYPTO_PROFILE_ALGORITHMS[profile].type, config: { v6Keys: true as const } } as any;
};
