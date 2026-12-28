#!/usr/bin/env node
// The Account app's "Session limit reached" page, for organizations' browser and device limits
// (internal/server/org_session_limits.go, docs/org-sessions.md):
//
//   - No "Upgrade to 2 devices or more": Proton sells more devices with a plan; here the limit is
//     the organization's. The same button and upgrade sentences go from the lite app's
//     "Sign out on all devices" page.
//   - The page lists the person's other browsers or devices that take a place, each with a Sign
//     out button (web/session-limit/VdSessionChoice.tsx), next to "Sign out of all other
//     devices". After signing out one, the page says so and continues as after signing out all.
//   - Its pictures are ours, in the brand's Graphite, instead of Proton's purple ones.
//   - It loads the person's language (web/session-limit/VdPublicLocale.tsx): reached from another
//     app it was always in English, because the standalone routes skip AccountPublicApp.
//
// Usage: node web/scripts/session-limit.mjs <path-to-WebClients>
//
// Like the other patch scripts, a patch whose upstream code moved is skipped with a warning.
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: session-limit.mjs <path-to-WebClients>');
    process.exit(2);
}
const app = join(root, 'applications/account/src/app');
const fork = join(app, 'public-app/fork');
const page = join(fork, 'SessionLimit.tsx');
const routes = join(app, 'public-app/PublicAppStandaloneRoutes.tsx');
const signOutDir = join(app, 'lite-app/actions/sign-out');
const signOut = join(signOutDir, 'SignOutContent.tsx');
if (!existsSync(page) || !existsSync(routes)) {
    console.warn('session-limit: not patched, the session limit page moved');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '../session-limit');
copyFileSync(join(src, 'VdSessionChoice.tsx'), join(fork, 'VdSessionChoice.tsx'));
copyFileSync(join(src, 'VdPublicLocale.tsx'), join(fork, 'VdPublicLocale.tsx'));
for (const dir of [fork, signOutDir]) {
    if (existsSync(dir)) {
        copyFileSync(join(src, 'vd-sign-out-devices.svg'), join(dir, 'vd-sign-out-devices.svg'));
        copyFileSync(join(src, 'vd-signed-out-devices.svg'), join(dir, 'vd-signed-out-devices.svg'));
    }
}

let applied = 0;
let skipped = 0;
const patch = (file, from, to) => {
    if (!existsSync(file)) {
        console.warn(`session-limit: ${file}: not patched, the file moved`);
        skipped++;
        return;
    }
    const text = readFileSync(file, 'utf8');
    if (text.includes(to)) {
        return;
    }
    if (!text.includes(from)) {
        console.warn(`session-limit: ${file}: not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(file, text.replace(from, to));
    applied++;
};

const pictures = [
    [
        `import signOutDevicesImg from '@proton/styles/assets/img/illustrations/sign-out-devices.svg';`,
        `import signOutDevicesImg from './vd-sign-out-devices.svg';`,
    ],
    [
        `import signedOutDevicesImg from '@proton/styles/assets/img/illustrations/signed-out-devices.svg';`,
        `import signedOutDevicesImg from './vd-signed-out-devices.svg';\nimport VdSessionChoice, { type VdCallApi } from './VdSessionChoice';`,
    ],
];
for (const [from, to] of pictures) {
    patch(page, from, to);
}

// The page's props: the API on its signed-in session, for the list.
patch(
    page,
    `    /** Saves the fork before the page leaves for the upgrade. */\n    onUpgrade: () => void;\n}`,
    `    /** Saves the fork before the page leaves for the upgrade. */\n    onUpgrade: () => void;\n    /** The API on this page's signed-in session (VdSessionChoice). */\n    callApi?: VdCallApi;\n}`
);
patch(
    page,
    `const SessionLimit = ({ state, onBack, onRetry, onSignOutOthers, onUpgrade }: Props) => {\n    const { app, errorMessage, localID, canPay } = state;`,
    `const SessionLimit = ({ state, onBack, onRetry, onSignOutOthers, onUpgrade, callApi }: Props) => {\n    const { app, errorMessage, localID } = state;\n    // The organization's limit, not a plan's: nothing to buy (web/scripts/session-limit.mjs).\n    const canPay = false;\n    // Signed out of one sign-in from the list, rather than of all of them.\n    const [vdOne, setVdOne] = useState(false);`
);

// After signing out one, the next page says one was signed out.
patch(
    page,
    `{c('Title').t\`Other devices signed out\`}</h1>`,
    `{vdOne ? c('vd:SessionLimit').t\`Signed out\` : c('Title').t\`Other devices signed out\`}</h1>`
);
patch(
    page,
    `                            {c('Description')
                                .t\`Your other sessions have been ended. You can now continue signing in to \${appName}.\`}`,
    `                            {vdOne
                                ? c('vd:SessionLimit').t\`That sign-in has ended. You can now continue signing in to \${appName}.\`
                                : c('Description')
                                      .t\`Your other sessions have been ended. You can now continue signing in to \${appName}.\`}`
);

// The list, in place of the message (shown instead when the list can't be had).
patch(
    page,
    `                    <Text margin="small" className="mt-4">
                        <span dangerouslySetInnerHTML={{ __html: html }} />
                    </Text>`,
    `                    {token && callApi ? (
                        <VdSessionChoice
                            token={token}
                            callApi={callApi}
                            disabled={loading}
                            onSignedOut={() => {
                                setVdOne(true);
                                setSignedOutState(state);
                            }}
                            fallback={
                                <Text margin="small" className="mt-4">
                                    <span dangerouslySetInnerHTML={{ __html: html }} />
                                </Text>
                            }
                        />
                    ) : (
                        <Text margin="small" className="mt-4">
                            <span dangerouslySetInnerHTML={{ __html: html }} />
                        </Text>
                    )}`
);
patch(
    page,
    `                                run(async () => {
                                    await onSignOutOthers(token);
                                    setSignedOutState(state);
                                })`,
    `                                run(async () => {
                                    await onSignOutOthers(token);
                                    setVdOne(false);
                                    setSignedOutState(state);
                                })`
);

// The page in the person's language (web/session-limit/VdPublicLocale.tsx).
patch(routes, `import SessionLimit from './fork/SessionLimit';`, `import SessionLimit from './fork/SessionLimit';\nimport VdPublicLocale from './fork/VdPublicLocale';`);
patch(
    routes,
    `                <Route path={ACCOUNT_PATHS.SESSION_LIMIT}>
                    <SessionLimit`,
    `                <Route path={ACCOUNT_PATHS.SESSION_LIMIT}>
                    <VdPublicLocale>
                    <SessionLimit`
);
patch(
    routes,
    `                            publicApp.send({ type: 'upgrade.started', session: locationState.payload.session })
                        }
                    />
                </Route>`,
    `                            publicApp.send({ type: 'upgrade.started', session: locationState.payload.session })
                        }
                    />
                    </VdPublicLocale>
                </Route>`
);
patch(
    routes,
    `                        onSignOutOthers={(token) =>`,
    `                        callApi={(args) =>
                            getUIDApi(
                                locationState.payload.session.data.UID,
                                services.api
                            )({
                                ...args,
                                silence: true,
                            })
                        }
                        onSignOutOthers={(token) =>`
);

// The lite app's "Sign out on all devices" page: our pictures, and nothing to buy.
patch(
    signOut,
    `import signOutOfAllDevices from '@proton/styles/assets/img/illustrations/sign-out-devices.svg';
import signedOutOfAllDevices from '@proton/styles/assets/img/illustrations/signed-out-devices.svg';`,
    `import signOutOfAllDevices from './vd-sign-out-devices.svg';
import signedOutOfAllDevices from './vd-signed-out-devices.svg';`
);
if (existsSync(signOut)) {
    const text = readFileSync(signOut, 'utf8');
    if (text.includes('false && user.canPay &&')) {
        // patched already
    } else if (text.includes('user.canPay &&')) {
        writeFileSync(signOut, text.replaceAll('user.canPay &&', 'false && user.canPay &&'));
        applied++;
    } else {
        console.warn(`session-limit: ${signOut}: upgrade offers not found, the code changed`);
        skipped++;
    }
}

console.log(`session-limit: page patched, ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
