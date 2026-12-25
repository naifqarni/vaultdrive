// vaultdrive: where the guided start lives in an app. It opens by itself once, on a person's first
// sign-in (the account's welcome flag, as Proton's welcome dialogs did), and again whenever
// something calls openGuidedStart() (the account menu's "Take the tour") or a link carries
// ?tour=start (the help site). Closing it, at any step, marks it seen.
//
// Not opened while an administrator still has to create the organization's key: that prompt
// (web/org-setup) comes first, and the guide follows on the next visit.
//
// Copied by web/scripts/first-run.mjs to packages/components/containers/vdFirstRun, and mounted by
// Drive's and Calendar's MainContainer (auto) and the Account app's (on request only).
import { useEffect, useState } from 'react';

import { useOrganization } from '@proton/account/organization/hooks';
import { useUser } from '@proton/account/user/hooks';
import { useWelcomeFlags } from '@proton/account/welcomeFlags';

import { needsOrgSetup } from '../vdOrgSetup/vdOrgSetup';
import VdGuidedStart, { type GuideApp } from './VdGuidedStart';
import { GUIDE_EVENT, tourRequested, withoutTour } from './guidedStart';

export const VdGuidedStartHost = ({ app, auto = true }: { app: GuideApp; auto?: boolean }) => {
    const [user] = useUser();
    const [organization] = useOrganization();
    const { welcomeFlags, setDone } = useWelcomeFlags();
    const [asked, setAsked] = useState(() => typeof window !== 'undefined' && tourRequested(window.location.search));
    const [closed, setClosed] = useState(false);
    const [mounted, setMounted] = useState(false);

    useEffect(() => {
        const open = () => {
            setClosed(false);
            setMounted(true);
            setAsked(true);
        };
        window.addEventListener(GUIDE_EVENT, open);
        if (asked) {
            const { pathname, search, hash } = window.location;
            window.history.replaceState(window.history.state, '', `${pathname}${withoutTour(search)}${hash}`);
        }
        return () => window.removeEventListener(GUIDE_EVENT, open);
    }, []);

    const first = auto && !welcomeFlags.isDone && !needsOrgSetup(user, organization);
    const open = !closed && (asked || first);

    useEffect(() => {
        if (open) {
            setMounted(true);
        }
    }, [open]);

    if (!open && !mounted) {
        return null;
    }

    return (
        <VdGuidedStart
            open={open}
            app={app}
            onDone={() => {
                if (!welcomeFlags.isDone) {
                    setDone();
                }
                setClosed(true);
                setAsked(false);
            }}
            onExit={() => setMounted(false)}
        />
    );
};

export default VdGuidedStartHost;
