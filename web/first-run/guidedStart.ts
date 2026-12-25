// The guided start's logic, apart from its words and its look (VdGuidedStart.tsx): which steps a
// person sees, how another part of the app opens it again, and how a link asks for it. A
// vaultdrive addition (web/first-run, copied by web/scripts/first-run.mjs to
// packages/components/containers/vdFirstRun). It imports nothing, so `node --test` runs it as it is.
//
// Whether the guided start has been seen is the account's own welcome flag on the server
// (UserSettings.WelcomeFlag and Flags.Welcomed, internal/server/account_settings.go), the flag
// Proton's welcome dialogs used: so it shows once per person, on their first sign-in, in whichever
// app they open first, and not again on another browser.

export type StepID = 'welcome' | 'protection' | 'recovery' | 'sharing' | 'files';

/** Every person gets the same five steps, in this order; only some lines in them differ. */
export const STEPS: StepID[] = ['welcome', 'protection', 'recovery', 'sharing', 'files'];

/**
 * Who is reading, as far as the words depend on it.
 * - managed: the organization keeps a copy of the account's keys (User.Private 0 in an
 *   organization), so its administrators can recover it, and its owner can sign in to it.
 * - private: only the person's own password and recovery methods unlock the keys.
 * - personal: an account in no named organization.
 */
export type Custody = 'managed' | 'private' | 'personal';

export const custody = (user: { isPrivate?: boolean } | undefined, orgName: string | undefined): Custody =>
    !orgName ? 'personal' : user?.isPrivate ? 'private' : 'managed';

/** The page's own host, for "on files.example.sa". The full host: it is what the address bar shows. */
export const pageHost = (loc?: { host?: string }): string => loc?.host || '';

/** The event that opens the guided start again, from the account menu or elsewhere. */
export const GUIDE_EVENT = 'vd:guided-start';

/** Opens the guided start where a VdGuidedStartHost is mounted (Drive, Calendar, Account). */
export const openGuidedStart = () => {
    if (typeof window !== 'undefined') {
        window.dispatchEvent(new Event(GUIDE_EVENT));
    }
};

/** A link can ask for the guided start with ?tour=start (the help site's "Take the tour"). */
export const TOUR_PARAM = 'tour';
export const tourRequested = (search: string): boolean => {
    try {
        const v = new URLSearchParams(search).get(TOUR_PARAM);
        return v === 'start' || v === '1';
    } catch {
        return false;
    }
};

/** The same search without the tour parameter, so a reload does not open it again. */
export const withoutTour = (search: string): string => {
    const p = new URLSearchParams(search);
    p.delete(TOUR_PARAM);
    const s = p.toString();
    return s ? `?${s}` : '';
};

/** One step forward or back, kept inside the list. */
export const move = (index: number, by: number, total = STEPS.length): number =>
    Math.max(0, Math.min(total - 1, index + by));
