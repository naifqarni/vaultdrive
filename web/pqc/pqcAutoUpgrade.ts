// vaultdrive: post-quantum keys by default (web/scripts/pqc-default.mjs, docs/crypto.md section 10).
//
// Runs in the background after the app has loaded. It first asks the server which post-quantum
// profile new keys use (standard or CNSA, web/pqc/cryptoProfile.ts). An account without keys of
// that profile gets them, the way the Encryption and keys opt-in makes them: SupportPgpV6Keys, a
// v6 user key, the address key tokens re-encrypted to it, and a v6 key for every address. The
// account's other keys stay, so switching the profile back and forth loses nothing. It needs no prompt: the server accepts these keys without the password for a while
// after a sign-in (internal/server/keys_pqc.go). A step that fails is tried again at the next
// sign-in.
import type { ThunkAction, UnknownAction } from '@reduxjs/toolkit';

import type { ProtonThunkArguments } from '@proton/redux-shared-store-types/interface';
import { CacheType } from '@proton/redux-utilities/interface';
import { getSilentApi } from '@proton/shared/lib/api/helpers/customConfig';
import { replaceAddressTokens } from '@proton/shared/lib/api/keys';
import { getReplacedAddressKeyTokens } from '@proton/shared/lib/keys/addressKeys';
import { isCryptoProfileKey, loadCryptoProfile } from '@proton/shared/lib/keys/vaultdriveCryptoProfile';
import { getDecryptedUserKeysHelper } from '@proton/shared/lib/keys/getDecryptedUserKeys';
import { splitKeys } from '@proton/shared/lib/keys/keys';

import { addressesThunk } from '../addresses';
import { userThunk } from '../user';
import { userKeysThunk } from '../userKeys';
import { userSettingsThunk } from '../userSettings';
import { addressKeysThunk } from './index';
import { generatePqcAddressKeys, generatePqcUserKey, optInToPqc } from './pqcActions';

let current: Promise<void> | undefined;

/**
 * Settles once a running upgrade has ended, at once when none runs. A recovery phrase made while
 * the upgrade runs would miss the new user key, and the server marks such a phrase outdated
 * (internal/server/keys_pqc.go), so the Account app waits for this before making one
 * (web/scripts/pqc-default.mjs). It waits 30 seconds at most: a phrase made after that, without the
 * new key, is marked outdated by the server and the app offers a new one.
 */
export const waitForPqcUpgrade = (): Promise<void> =>
    current
        ? Promise.race([current.catch(() => undefined), new Promise<void>((resolve) => setTimeout(resolve, 30_000))])
        : Promise.resolve();

export const autoUpgradePqc = (): ThunkAction<Promise<void>, any, ProtonThunkArguments, UnknownAction> => {
    return async (dispatch, _, extra) => {
        if (current) {
            return current;
        }
        const run = async () => {
            await loadCryptoProfile(getSilentApi(extra.api));
            const [user, userSettings, userKeys] = await Promise.all([
                dispatch(userThunk()),
                dispatch(userSettingsThunk()),
                dispatch(userKeysThunk()),
            ]);
            // Members whose keys their organization manages, and sessions without the account's
            // own keys, are left alone.
            if (!user.isSelf || !user.isPrivate || !userKeys.length) {
                return;
            }
            if (!userSettings.Flags.SupportPgpV6Keys) {
                await dispatch(optInToPqc());
            }
            if (!userKeys.some(({ privateKey }) => privateKey.isPrivateKeyV6() && isCryptoProfileKey(privateKey))) {
                await dispatch(generatePqcUserKey());
                // The address keys below are encrypted to the new user key, so load it first.
                await dispatch(userKeysThunk({ cache: CacheType.None }));
            }
            const addresses = await dispatch(addressesThunk());
            for (const address of addresses) {
                const keys = await dispatch(addressKeysThunk({ addressID: address.ID }));
                if (!keys.some(({ privateKey }) => privateKey.isPrivateKeyV6() && isCryptoProfileKey(privateKey))) {
                    await dispatch(generatePqcAddressKeys());
                    break;
                }
            }
            // Every address key token, the new v6 ones too, ends up encrypted to the v6 user
            // key: the client makes a new address key's token with the user keys it loaded
            // earlier, which may not hold the new one yet. Tokens already encrypted to it are
            // skipped, so this is a no-op once done.
            const freshUser = await dispatch(userThunk({ cache: CacheType.None }));
            const freshKeys = await getDecryptedUserKeysHelper(freshUser, extra.authentication.getPassword());
            const primary = freshKeys[0];
            if (primary?.privateKey.isPrivateKeyV6() && isCryptoProfileKey(primary.privateKey)) {
                const result = await getReplacedAddressKeyTokens({
                    addresses: await dispatch(addressesThunk({ cache: CacheType.None })),
                    privateKeys: splitKeys(freshKeys).privateKeys,
                    privateKey: primary.privateKey,
                });
                if (result.AddressKeyTokens.length) {
                    await getSilentApi(extra.api)(replaceAddressTokens(result));
                }
            }
        };
        current = run();
        try {
            await current;
        } finally {
            current = undefined;
        }
    };
};
