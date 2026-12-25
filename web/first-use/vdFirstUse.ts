// The guided first use of Drive (VdFirstUse.tsx): which steps a person sees, and where the
// walkthrough picks up again. Kept apart from the component so it can be tested without React.
//
// Every sentence the walkthrough says about protection has to be true of this server
// (the security review's ui-security-claims.md). What decides the wording:
//   - managed: the organization holds a copy of the account's keys (User.Private === 0). Its
//     administrators can open the account ("Access account", POST /core/v4/members/{id}/auth),
//     and the member is emailed each time (mailAdminSignIn). A private account (Private === 1)
//     is out of their reach.
//   - admin: an organization administrator (User.Role === 2) also gets the organization step.

export type StepId = 'welcome' | 'encrypt' | 'keys' | 'sharing' | 'organization' | 'done';

export interface Person {
    /** User.Role === USER_ROLES.ADMIN_ROLE */
    admin: boolean;
    /** User.Private === 0: the organization manages this account's keys */
    managed: boolean;
}

export const stepsFor = (person: Person): StepId[] =>
    person.admin
        ? ['welcome', 'encrypt', 'keys', 'organization', 'sharing', 'done']
        : ['welcome', 'encrypt', 'keys', 'sharing', 'done'];

export const personOf = (user: { Role?: number; Private?: number } | undefined): Person => ({
    admin: user?.Role === 2,
    managed: user?.Private === 0,
});

// Where the person was, so that a walk out to Settings (to save a recovery phrase, say) or a
// reload comes back to the same step. Per tab, and only the step's name: nothing about the
// account is kept.
const KEY = 'vd:first-use:step';

export const savedStep = (steps: StepId[], storage: Pick<Storage, 'getItem'> | undefined): number => {
    try {
        const at = steps.indexOf((storage?.getItem(KEY) || '') as StepId);
        return at < 0 ? 0 : at;
    } catch {
        return 0;
    }
};

export const saveStep = (step: StepId | undefined, storage: Pick<Storage, 'setItem' | 'removeItem'> | undefined) => {
    try {
        if (step) {
            storage?.setItem(KEY, step);
        } else {
            storage?.removeItem(KEY);
        }
    } catch {
        // Private windows can refuse storage; the walkthrough then starts at the top.
    }
};

/** The event the account menu's "Take the tour again" sends, and `?tour` on any Drive address. */
export const REPLAY_EVENT = 'vd:first-use';

export const wantsReplay = (search: string) => new URLSearchParams(search).has('tour');

/** Recovery phrase state, from User.MnemonicStatus (MNEMONIC_STATUS: 3 is SET). */
export const hasRecoveryPhrase = (user: { MnemonicStatus?: number } | undefined) => user?.MnemonicStatus === 3;

/** A phrase saved before a user key was added (MNEMONIC_STATUS.OUTDATED, 2) no longer recovers every file. */
export const recoveryPhraseOutdated = (user: { MnemonicStatus?: number } | undefined) => user?.MnemonicStatus === 2;
