// What the organization Overview page shows, worked out from GET /core/v4/organizations/overview
// (internal/server/org_overview.go): how full the organization is, how well its accounts are
// protected, and the setup steps an administrator has left. A vaultdrive addition, copied into
// the Account app with OrgOverviewPage.tsx by web/scripts/org-overview.mjs. It imports nothing,
// so that `node --test` runs it as it is; the page puts the words around it.

export type Overview = {
    Name: string;
    CreateTime: number;
    KeyReady: boolean;
    Seats: { Used: number; Max: number };
    Storage: { Used: number; Assigned: number; Max: number };
    Members: { Active: number; Admins: number; Invited: number; Suspended: number };
    Security: { TwoFactorRequired: 0 | 1 | 2; WithoutTwoFactor: number; WithoutRecovery: number };
    Domain: { Domain: string; Verified: boolean; CheckTime: number; CheckError: string } | null;
    SSO: { Available: boolean; Configured?: boolean; Enabled: boolean; Required: boolean; Users: number; Domain?: string };
    SCIM: { Enabled: boolean; Users: number };
    Sharing: { Policy: 0 | 1 | 2; Guests: number; LinkedOrganizations: number; PendingLinks: number };
    SharedDrives: number;
    // Older servers leave these two out.
    Subscription?: { Plan: string; Title: string; License: License | null };
    Policies?: { Watermark: { Enabled: boolean; Locked: boolean } };
};

// The license that covers the organization (internal/server/license.go): its own, with seats
// and storage, or the server's, with its state and dates only.
export type License = {
    ID: string;
    Customer?: string;
    State: 'active' | 'grace' | 'read_only' | string;
    Seats?: number;
    Storage?: number;
    Expires: number;
    GraceEnds: number;
    DaysLeft?: number | null;
};

// The subscription's state, for the badge on the Subscription card. A plan without a license
// (licensing off) is simply active. A license ending within 30 days is flagged ahead of time.
export type SubState = 'active' | 'ending' | 'grace' | 'read_only';
export const subscriptionState = (l: License | null | undefined): SubState => {
    if (!l) {
        return 'active';
    }
    if (l.State === 'read_only') {
        return 'read_only';
    }
    if (l.State === 'grace') {
        return 'grace';
    }
    return l.Expires > 0 && typeof l.DaysLeft === 'number' && l.DaysLeft <= 30 ? 'ending' : 'active';
};

// done: nothing left to do. todo: the administrator can do it now. attention: something is
// wrong or exposed and should be looked at first. operator: only the server's operator can
// start it (a domain, single sign-on), so the page says whom to ask.
export type StepState = 'done' | 'todo' | 'attention' | 'operator';

export type StepID = 'key' | 'domain' | 'sso' | 'scim' | 'require2fa' | 'twoFactor' | 'recovery' | 'sharing';

export type Step = { id: StepID; state: StepState; count?: number };

// Where each step is done, as paths of the organization settings (Proton's routes.ts, plus
// vaultdrive's own pages). The custom domain has no page here: the server's operator sets it
// and checks its DNS records (docs/admin.md, "Custom domains").
export const STEP_PATHS: Record<StepID, string> = {
    key: '/multi-user-support',
    domain: '',
    sso: '/single-sign-on',
    scim: '/single-sign-on',
    require2fa: '/authentication-security',
    twoFactor: '/authentication-security',
    recovery: '/authentication-security',
    sharing: '/outside-sharing',
};

// A share of a whole, 0 to 100, rounded down so that "100%" means all of it. Nothing of
// nothing is 0, and more than the whole is 100.
export const percent = (part: number, whole: number): number => {
    if (!(whole > 0) || !(part > 0)) {
        return 0;
    }
    return Math.min(100, Math.floor((part * 100) / whole));
};

// How the Proton Meter colours a level: success below 80%, warning to 90%, danger above.
export type Level = 'ok' | 'high' | 'full';
export const level = (part: number, whole: number): Level => {
    const p = whole > 0 ? (part * 100) / whole : 0;
    return p >= 90 ? 'full' : p >= 80 ? 'high' : 'ok';
};

// The share of active accounts that have something: two-factor sign-in, or a way to recover.
// An organization with no active accounts yet counts as fully covered.
export const coverage = (active: number, without: number): number => {
    if (!(active > 0)) {
        return 100;
    }
    return percent(Math.max(0, active - without), active);
};

export const steps = (o: Overview): Step[] => {
    const out: Step[] = [];
    out.push({ id: 'key', state: o.KeyReady ? 'done' : 'attention' });
    out.push({
        id: 'domain',
        state: !o.Domain ? 'operator' : o.Domain.Verified ? 'done' : o.Domain.CheckError ? 'attention' : 'todo',
    });
    out.push({
        id: 'sso',
        state: !o.SSO.Available ? 'operator' : o.SSO.Enabled ? 'done' : 'todo',
    });
    // Provisioning only makes sense once people sign in through the identity provider.
    if (o.SSO.Available) {
        out.push({ id: 'scim', state: o.SCIM.Enabled ? 'done' : 'todo' });
    }
    out.push({ id: 'require2fa', state: o.Security.TwoFactorRequired === 2 || o.SSO.Required ? 'done' : 'todo' });
    out.push({
        id: 'twoFactor',
        // Accounts that sign in through the provider get their second factor there.
        state: o.Security.WithoutTwoFactor === 0 || o.SSO.Required ? 'done' : 'attention',
        count: o.Security.WithoutTwoFactor,
    });
    out.push({
        id: 'recovery',
        state: o.Security.WithoutRecovery === 0 ? 'done' : 'todo',
        count: o.Security.WithoutRecovery,
    });
    // Sharing with guests and linked organizations is the default; reviewing it is a step only
    // while it is still the default, and done once an administrator has chosen.
    out.push({ id: 'sharing', state: o.Sharing.Policy === 0 ? 'todo' : 'done' });
    return out;
};

// How far setup is, counting only the steps the administrator can do themselves.
export const readiness = (all: Step[]): { done: number; total: number } => {
    const own = all.filter((s) => s.state !== 'operator');
    return { done: own.filter((s) => s.state === 'done').length, total: own.length };
};

// Steps in the order to show them: what needs attention, then what is left, then what only the
// operator can start, then what is done. Within each group, the order of steps().
const rank: Record<StepState, number> = { attention: 0, todo: 1, operator: 2, done: 3 };
export const ordered = (all: Step[]): Step[] =>
    all
        .map((s, i) => ({ s, i }))
        .sort((a, b) => rank[a.s.state] - rank[b.s.state] || a.i - b.i)
        .map(({ s }) => s);

// Bytes as people read them, in powers of 1024 with the unit names the Account app uses
// elsewhere; locale decides the digits and the decimal mark (Arabic gets Arabic digits).
const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
export const bytes = (n: number, locale?: string): string => {
    let v = Math.max(0, n || 0);
    let u = 0;
    while (v >= 1024 && u < UNITS.length - 1) {
        v /= 1024;
        u++;
    }
    const digits = u === 0 || v >= 100 ? 0 : 1;
    return `${new Intl.NumberFormat(locale, { maximumFractionDigits: digits }).format(v)} ${UNITS[u]}`;
};

// The guided setup: the steps above grouped into the order an administrator works through them,
// with the two that steps() leaves out (the watermark, inviting people) and the optional move
// from an old cloud. The page shows one numbered stage after another and marks the first one
// not done as the current one.
export type StageID = 'key' | 'security' | 'sharing' | 'watermark' | 'invite' | 'migrate';
// optional: the administrator may skip it; it is not counted in the progress.
export type StageState = StepState | 'optional';
export type Stage = { id: StageID; state: StageState; optional: boolean; steps: Step[] };

export const STAGE_PATHS: Record<StageID, string> = {
    key: '/multi-user-support',
    security: '/authentication-security',
    sharing: '/outside-sharing',
    watermark: '/watermark',
    invite: '/users-addresses',
    // Drive's page, not a settings page (the page links to it in Drive).
    migrate: '/migrate-nextcloud',
};

// A stage made of several steps: attention wins, then anything left to do; steps only the
// operator can start do not hold it back.
const merged = (list: Step[]): StepState => {
    if (list.some((s) => s.state === 'attention')) {
        return 'attention';
    }
    if (list.some((s) => s.state === 'todo')) {
        return 'todo';
    }
    return list.some((s) => s.state === 'done') || list.length === 0 ? 'done' : 'operator';
};

export const guide = (o: Overview): Stage[] => {
    const all = steps(o);
    const pick = (...ids: StepID[]) => ids.flatMap((id) => all.filter((s) => s.id === id));
    const key = pick('key');
    const security = pick('require2fa', 'twoFactor', 'recovery', 'sso', 'scim', 'domain');
    const sharing = pick('sharing');
    const securityState = merged(security);
    return [
        { id: 'key', state: key[0].state, optional: false, steps: key },
        // Only the operator's steps left (a domain, single sign-on) counts as done here: the
        // administrator has nothing to do, and the rows say whom to ask.
        { id: 'security', state: securityState === 'operator' ? 'done' : securityState, optional: false, steps: security },
        { id: 'sharing', state: sharing[0].state, optional: false, steps: sharing },
        { id: 'watermark', state: o.Policies?.Watermark.Enabled ? 'done' : 'optional', optional: true, steps: [] },
        {
            id: 'invite',
            state: o.Members.Active > 1 || o.Members.Invited > 0 ? 'done' : 'todo',
            optional: false,
            steps: [],
        },
        { id: 'migrate', state: 'optional', optional: true, steps: [] },
    ];
};

// Progress over the stages that are not optional, and the stage to show as the current one:
// the first required one not done, else the first optional one not done, else none.
export const guideProgress = (stages: Stage[]): { done: number; total: number; current: StageID | null } => {
    const required = stages.filter((s) => !s.optional);
    const next = required.find((s) => s.state !== 'done') || stages.find((s) => s.state !== 'done' && s.id !== 'migrate');
    return {
        done: required.filter((s) => s.state === 'done').length,
        total: required.length,
        current: next ? next.id : null,
    };
};
