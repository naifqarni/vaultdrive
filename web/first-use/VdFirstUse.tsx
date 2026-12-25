// vaultdrive: the guided first use of Drive (web/scripts/first-use.mjs puts it in place of
// Proton's onboarding dialog). One walkthrough for everyone, with one more step for an
// organization's administrators:
//
//   welcome       what protects their files, said once and plainly
//   encrypt       it happening: a first upload is encrypted in this browser before it leaves
//   keys          the recovery phrase, and why only they (or, for managed accounts, their
//                 organization) can restore access
//   organization  administrators only: the settings that make the organization ready
//   sharing       who can open a file, how links keep their key, and how to take access back
//   done          what is now protecting them, and "Move from old cloud"
//
// Every claim is true of this server (see vdFirstUse.ts for what decides the wording). The words
// "zero trust", "military-grade" and padlocks on everything stay out: the protection is shown in
// what happens, not in adjectives.
//
// It opens by itself while the account's welcome flag is unset, and again from the account
// menu's "Take the tour again" or any Drive address with ?tour. Closing it at any step counts as
// done, so it never nags. Nothing here touches keys: the recovery phrase is made on the Account
// app's own Recovery page, which the keys step links to.
import { useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';

import { c } from 'ttag';

import { useOrganization } from '@proton/account/organization/hooks';
import { useUser } from '@proton/account/user/hooks';
import { useUserSettings } from '@proton/account/userSettings/hooks';
import { useWelcomeFlags } from '@proton/account/welcomeFlags';
import { Button } from '@proton/atoms/Button/Button';
import { ButtonLike } from '@proton/atoms/Button/ButtonLike';
import { ledgerHost } from '@proton/components/components/ledger/LedgerHostChip';
import SettingsLink from '@proton/components/components/link/SettingsLink';
import ModalTwo from '@proton/components/components/modalTwo/Modal';
import ModalTwoContent from '@proton/components/components/modalTwo/ModalContent';
import ModalTwoFooter from '@proton/components/components/modalTwo/ModalFooter';
import { uploadManager } from '@proton/drive/modules/upload';
import { generateNodeUid } from '@proton/drive/sdk';
import { IcArrowRight } from '@proton/icons/icons/IcArrowRight';
import { IcCheckmark } from '@proton/icons/icons/IcCheckmark';
import { IcArrowsRotate } from '@proton/icons/icons/IcArrowsRotate';
import { IcBuildings } from '@proton/icons/icons/IcBuildings';
import { IcCircle } from '@proton/icons/icons/IcCircle';
import { IcCross } from '@proton/icons/icons/IcCross';
import { IcEye } from '@proton/icons/icons/IcEye';
import { IcFileArrowInUp } from '@proton/icons/icons/IcFileArrowInUp';
import { IcKey } from '@proton/icons/icons/IcKey';
import { IcLink } from '@proton/icons/icons/IcLink';
import { IcLock } from '@proton/icons/icons/IcLock';
import { IcDesktop } from '@proton/icons/icons/IcDesktop';
import { IcServers } from '@proton/icons/icons/IcServers';
import { IcShield } from '@proton/icons/icons/IcShield';
import { IcUser } from '@proton/icons/icons/IcUser';
import { IcUsers } from '@proton/icons/icons/IcUsers';
import { getWelcomeToText } from '@proton/shared/lib/apps/text';
import { DRIVE_APP_NAME } from '@proton/shared/lib/constants';
import { useNavigate } from 'react-router-dom-v5-compat';

import { useActiveShare } from '../legacy/hooks/drive/useActiveShare';
import { useUploadInput } from '../legacy/hooks/drive/useUploadInput';
import {
    REPLAY_EVENT,
    type StepId,
    hasRecoveryPhrase,
    recoveryPhraseOutdated,
    personOf,
    saveStep,
    savedStep,
    stepsFor,
    wantsReplay,
} from './vdFirstUse';
import './VdFirstUse.scss';

const session = () => (typeof window === 'undefined' ? undefined : window.sessionStorage);

// One line of the walkthrough: a short claim in weight, then the plain detail under it.
const Point = ({ icon, title, children }: { icon?: ReactNode; title: string; children: ReactNode }) => (
    <li className="vd-fu-point">
        <span className="vd-fu-point-icon" aria-hidden="true">
            {icon}
        </span>
        <span className="vd-fu-point-body">
            <span className="vd-fu-point-title">{title}</span>
            <span className="vd-fu-point-text">{children}</span>
        </span>
    </li>
);

// A line of the final summary: done (ink check) or still to do (ring, with where to do it).
const Fact = ({ done, children, action }: { done: boolean; children: ReactNode; action?: ReactNode }) => (
    <li className="vd-fu-fact" data-done={done ? 'true' : 'false'}>
        <span className="vd-fu-fact-mark" aria-hidden="true">
            {done ? <IcCheckmark size={4} /> : <IcCircle size={4} />}
        </span>
        <span className="vd-fu-fact-text">{children}</span>
        {action}
    </li>
);

// The encryption shown as what happens: this device locks the file, it travels already
// encrypted, and the server keeps only the locked copy.
const Flow = ({ host, file }: { host: string; file?: string }) => (
    <ol className="vd-fu-flow" data-active={file ? 'true' : 'false'} aria-label={c('vd:FirstUse').t`How a file is stored`}>
        <li className="vd-fu-flow-end">
            <IcDesktop className="vd-fu-flow-icon shrink-0" size={6} />
            <span className="vd-fu-flow-text">
                <span className="vd-fu-flow-place">{c('vd:FirstUse').t`This device`}</span>
                <span className="vd-fu-flow-what">{c('vd:FirstUse').t`Encrypted here, before anything is sent`}</span>
            </span>
        </li>
        <li className="vd-fu-flow-pill">
            <IcLock size={3.5} className="shrink-0" />
            <span>{c('vd:FirstUse').t`Encrypted`}</span>
        </li>
        <li className="vd-fu-flow-end vd-fu-flow-server">
            <span className="vd-fu-flow-text">
                <span className="vd-fu-flow-place">
                    <bdi dir="ltr">{host}</bdi>
                </span>
                <span className="vd-fu-flow-what">{c('vd:FirstUse').t`Stored encrypted, its name too. The server has no key to open it.`}</span>
            </span>
            <IcServers className="vd-fu-flow-icon shrink-0" size={6} />
        </li>
    </ol>
);

export const VdFirstUse = () => {
    const [user] = useUser();
    const [settings] = useUserSettings();
    const [organization] = useOrganization();
    const { welcomeFlags, setDone } = useWelcomeFlags();
    const navigate = useNavigate();
    const { defaultShareRoot } = useActiveShare();

    const person = personOf(user);
    const steps = useMemo(() => stepsFor(person), [person.admin, person.managed]);
    const [open, setOpen] = useState(false);
    const [at, setAt] = useState(0);
    const [uploaded, setUploaded] = useState<string>();

    const host = ledgerHost();
    const orgName = organization?.Name || '';
    const recovery = hasRecoveryPhrase(user);
    const outdated = recoveryPhraseOutdated(user);
    const twoStep = !!settings?.['2FA']?.Enabled;

    // First use: open by itself, at the step a walk to Settings or a reload left it on.
    useEffect(() => {
        if (!welcomeFlags.isDone) {
            setAt(savedStep(steps, session()));
            setOpen(true);
        }
    }, [welcomeFlags.isDone, steps]);

    // Again on request: the account menu's "Take the tour again", or ?tour in the address.
    useEffect(() => {
        const replay = () => {
            setAt(0);
            setUploaded(undefined);
            setOpen(true);
        };
        if (wantsReplay(window.location.search)) {
            replay();
            // Once open, the address loses ?tour, so a reload does not open it again.
            const url = new URL(window.location.href);
            url.searchParams.delete('tour');
            window.history.replaceState(window.history.state, '', url.toString());
        }
        window.addEventListener(REPLAY_EVENT, replay);
        return () => window.removeEventListener(REPLAY_EVENT, replay);
    }, []);

    const step: StepId = steps[Math.min(at, steps.length - 1)];

    useEffect(() => {
        if (open) {
            saveStep(step, session());
        }
    }, [open, step]);

    // A real first upload, always into the top of My files (never a folder a link happened to
    // open), through Drive's own upload queue: the transfer panel shows it encrypted and sent.
    const parent = generateNodeUid(defaultShareRoot.volumeId, defaultShareRoot.linkId);
    const upload = useUploadInput({
        onUpload: (files) => {
            setUploaded(files[0].name);
            void uploadManager.upload(files, parent);
        },
    });

    const finish = () => {
        saveStep(undefined, session());
        setOpen(false);
        if (!welcomeFlags.isDone) {
            setDone();
        }
    };
    const next = () => (at < steps.length - 1 ? setAt(at + 1) : finish());
    const back = () => setAt(Math.max(0, at - 1));

    if (!open || !user) {
        return null;
    }

    const recoveryLink = (
        <ButtonLike as={SettingsLink} path="/recovery" target="_blank" shape="outline" size="small" className="vd-fu-inline-action">
            {c('vd:FirstUse').t`Save a recovery phrase`}
        </ButtonLike>
    );

    const body: Record<StepId, { eyebrow: string; title: string; content: ReactNode }> = {
        welcome: {
            eyebrow: getWelcomeToText(DRIVE_APP_NAME),
            title: c('vd:FirstUse').t`Your files are locked before they leave this device`,
            content: (
                <ul className="vd-fu-points">
                    <Point icon={<IcLock />} title={c('vd:FirstUse').t`Encrypted on your device`}>
                        {c('vd:FirstUse')
                            .t`Every file and file name is encrypted in this browser before it is uploaded. The server stores only the encrypted copy and never holds the keys to open it.`}
                    </Point>
                    <Point icon={<IcKey />} title={c('vd:FirstUse').t`Your password stays with you`}>
                        {c('vd:FirstUse')
                            .t`The server checks your password without ever receiving it, so it cannot leak from there.`}
                    </Point>
                    {person.managed ? (
                        <Point icon={<IcUsers />} title={c('vd:FirstUse').t`Your organization manages this account`}>
                            {c('vd:FirstUse')
                                .t`It keeps a copy of your keys: its owner can sign in to your account, and administrators who manage users can restore your access. Each time is recorded in the organization's audit log, and you are emailed at any outside address on your account.`}
                        </Point>
                    ) : (
                        <Point icon={<IcShield />} title={c('vd:FirstUse').t`Only your account holds your keys`}>
                            {c('vd:FirstUse')
                                .t`Not the server, and not your organization's administrators: nobody can open your files unless you share them.`}
                        </Point>
                    )}
                </ul>
            ),
        },
        encrypt: {
            eyebrow: c('vd:FirstUse').t`See it happen`,
            title: c('vd:FirstUse').t`Upload a first file and watch it being encrypted`,
            content: (
                <>
                    <Flow host={host} file={uploaded} />
                    <div className="vd-fu-try">
                        <input
                            type="file"
                            hidden
                            ref={upload.inputRef}
                            onChange={upload.handleChange}
                            data-testid="vd-first-use-file"
                        />
                        <Button shape="outline" onClick={upload.handleClick} className="vd-fu-upload" data-testid="vd-first-use-upload">
                            <IcFileArrowInUp className="shrink-0" />
                            {uploaded ? c('vd:FirstUse').t`Upload another file` : c('vd:FirstUse').t`Choose a file to upload`}
                        </Button>
                        <p className="vd-fu-try-status" role="status">
                            {uploaded ? (
                                <>
                                    {c('vd:FirstUse').t`Encrypting on this device, then uploading to My files:`}{' '}
                                    <bdi className="vd-fu-file">{uploaded}</bdi>
                                    <span className="vd-fu-try-hint">
                                        {c('vd:FirstUse').t`The transfer panel shows each step. Every upload works this way.`}
                                    </span>
                                </>
                            ) : (
                                c('vd:FirstUse').t`Or skip this and upload later: every upload works the same way.`
                            )}
                        </p>
                    </div>
                    <p className="vd-fu-note">
                        {c('vd:FirstUse')
                            .t`To work, the server does see a few details: file sizes and types, dates, the folder layout and who you share with. Never what is inside your files or what they are called.`}
                    </p>
                </>
            ),
        },
        keys: {
            eyebrow: c('vd:FirstUse').t`Your keys`,
            title: c('vd:FirstUse').t`Keep a way back into your files`,
            content: (
                <>
                    <ul className="vd-fu-points">
                        <Point icon={<IcKey />} title={c('vd:FirstUse').t`Your password unlocks your keys`}>
                            {c('vd:FirstUse')
                                .t`Because the server cannot open your files, it cannot reset your way into them either. A recovery phrase is how you get back in if you forget your password.`}
                        </Point>
                        {person.managed ? (
                            <Point icon={<IcUsers />} title={c('vd:FirstUse').t`Your organization can help too`}>
                                {c('vd:FirstUse')
                                    .t`Your organization manages this account, so an administrator can also restore your access.`}
                            </Point>
                        ) : (
                            <Point icon={<IcShield />} title={c('vd:FirstUse').t`Only you can restore access`}>
                                {c('vd:FirstUse')
                                    .t`Your keys are yours alone, so without a recovery phrase a forgotten password can mean losing your files.`}
                            </Point>
                        )}
                        {person.admin ? (
                            <Point icon={<IcBuildings />} title={c('vd:FirstUse').t`Your account also unlocks the organization`}>
                                {c('vd:FirstUse')
                                    .t`As an administrator you hold the organization's key, so save your recovery phrase before anything else.`}
                            </Point>
                        ) : null}
                    </ul>
                    <div className="vd-fu-status" data-done={recovery ? 'true' : 'false'}>
                        {recovery ? (
                            <>
                                <IcCheckmark className="shrink-0" />
                                <span>{c('vd:FirstUse').t`You have saved a recovery phrase.`}</span>
                            </>
                        ) : (
                            <>
                                <span>
                                    {outdated
                                        ? c('vd:FirstUse')
                                              .t`Your recovery phrase is out of date: your keys changed since you saved it. Save a new one; it opens in a new tab.`
                                        : c('vd:FirstUse')
                                              .t`Not saved yet. It opens in a new tab; write it down or keep it in a password manager, not in this drive.`}
                                </span>
                                {recoveryLink}
                            </>
                        )}
                    </div>
                </>
            ),
        },
        organization: {
            eyebrow: orgName ? c('vd:FirstUse').t`Set up ${orgName}` : c('vd:FirstUse').t`Set up your organization`,
            title: c('vd:FirstUse').t`You set the rules. The content stays encrypted.`,
            content: (
                <>
                    <ul className="vd-fu-points">
                        <Point icon={<IcUsers />} title={c('vd:FirstUse').t`What administrators can do`}>
                            {c('vd:FirstUse')
                                .t`Add and remove people, require two-step sign-in, decide what can be shared outside, and read the audit log.`}
                        </Point>
                        <Point icon={<IcEye />} title={c('vd:FirstUse').t`What they cannot`}>
                            {c('vd:FirstUse')
                                .t`Open the files of members who keep their own keys. For accounts the organization manages, opening one is a deliberate step, recorded in the audit log each time.`}
                        </Point>
                    </ul>
                    <ul className="vd-fu-links">
                        {[
                            ['/organization-overview', c('vd:FirstUse').t`See what is left to set up`],
                            ['/users-addresses', c('vd:FirstUse').t`Invite people`],
                            ['/authentication-security', c('vd:FirstUse').t`Require two-step sign-in`],
                            ['/outside-sharing', c('vd:FirstUse').t`Choose what can be shared outside`],
                            ['/single-sign-on', c('vd:FirstUse').t`Connect single sign-on`],
                        ].map(([path, label]) => (
                            <li key={path}>
                                <SettingsLink path={path} target="_blank" className="vd-fu-link">
                                    <span>{label}</span>
                                    <IcArrowRight className="shrink-0 rtl:mirror" />
                                </SettingsLink>
                            </li>
                        ))}
                    </ul>
                    <p className="vd-fu-note">{c('vd:FirstUse').t`Each opens in a new tab, so you can come back here.`}</p>
                </>
            ),
        },
        sharing: {
            eyebrow: c('vd:FirstUse').t`Sharing`,
            title: c('vd:FirstUse').t`You decide who can open what, and for how long`,
            content: (
                <ul className="vd-fu-points">
                    <Point icon={<IcUser />} title={c('vd:FirstUse').t`Share with people by name`}>
                        {c('vd:FirstUse')
                            .t`Each person gets their own access, and the file stays encrypted for everyone else. Share shows exactly who can open it.`}
                        {person.managed
                            ? ` ${c('vd:FirstUse').t`Because your organization manages this account, its administrators can too.`}`
                            : null}
                    </Point>
                    <Point icon={<IcLink />} title={c('vd:FirstUse').t`Links carry their own key`}>
                        {c('vd:FirstUse')
                            .t`The key sits in the part of the link after #, which never reaches the server. Send a link like a password, and give it an end date.`}
                    </Point>
                    <Point icon={<IcArrowsRotate />} title={c('vd:FirstUse').t`Take access back at any time`}>
                        {c('vd:FirstUse')
                            .t`Remove a person or stop sharing, and they can no longer open it. Copies already downloaded stay with whoever downloaded them.`}
                    </Point>
                    <Point icon={<IcBuildings />} title={c('vd:FirstUse').t`Your organization's rules apply`}>
                        {c('vd:FirstUse').t`Sharing outside your organization follows the policy your administrators set.`}
                    </Point>
                </ul>
            ),
        },
        done: {
            eyebrow: c('vd:FirstUse').t`You're set up`,
            title: c('vd:FirstUse').t`What is protecting you now`,
            content: (
                <>
                    <ul className="vd-fu-facts">
                        <Fact done>
                            {c('vd:FirstUse').t`Files and their names are encrypted on your device before upload.`}
                        </Fact>
                        <Fact done>{c('vd:FirstUse').t`The server never receives your password, and keeps your keys only in encrypted form.`}</Fact>
                        <Fact done={recovery} action={recovery ? undefined : recoveryLink}>
                            {recovery
                                ? c('vd:FirstUse').t`A recovery phrase is saved.`
                                : outdated
                                  ? c('vd:FirstUse').t`Your recovery phrase is out of date.`
                                  : c('vd:FirstUse').t`No recovery phrase yet.`}
                        </Fact>
                        <Fact
                            done={twoStep}
                            action={
                                twoStep ? undefined : (
                                    <ButtonLike
                                        as={SettingsLink}
                                        path="/account-password#two-fa"
                                        target="_blank"
                                        shape="outline"
                                        size="small"
                                        className="vd-fu-inline-action"
                                    >
                                        {c('vd:FirstUse').t`Turn on`}
                                    </ButtonLike>
                                )
                            }
                        >
                            {twoStep
                                ? c('vd:FirstUse').t`Two-step sign-in is on.`
                                : c('vd:FirstUse').t`Two-step sign-in is off.`}
                        </Fact>
                    </ul>
                    <div className="vd-fu-move">
                        <div>
                            <span className="vd-fu-point-title">{c('vd:FirstUse').t`Bring your files with you`}</span>
                            <span className="vd-fu-point-text">
                                {c('vd:FirstUse')
                                    .t`Move from your old cloud: files are encrypted here as they arrive.`}
                            </span>
                        </div>
                        <Button
                            shape="outline"
                            onClick={() => {
                                finish();
                                navigate('/migrate-nextcloud');
                            }}
                            data-testid="vd-first-use-move"
                        >
                            {c('vd:FirstUse').t`Move from old cloud`}
                        </Button>
                    </div>
                    <p className="vd-fu-note">
                        {c('vd:FirstUse').t`You can take this tour again from your account menu.`}
                    </p>
                </>
            ),
        },
    };

    const { eyebrow, title, content } = body[step];
    const last = at === steps.length - 1;
    // ttag looks messages up by their template, so the counter's values are plain names.
    const stepNumber = at + 1;
    const stepCount = steps.length;

    return (
        <ModalTwo
            open
            onClose={finish}
            size="large"
            fullscreenOnMobile
            className="vd-first-use"
            data-testid="vd-first-use"
            data-step={step}
        >
            <ModalTwoContent className="vd-fu-content">
                <div className="vd-fu-progress" aria-hidden="true">
                    {steps.map((s, i) => (
                        <span key={s} data-on={i <= at ? 'true' : 'false'} />
                    ))}
                </div>
                <div className="vd-fu-head">
                    <span className="vd-fu-meta">
                        {c('vd:FirstUse').t`Step ${stepNumber} of ${stepCount}`}
                        <span aria-hidden="true"> · </span>
                        <span className="vd-fu-eyebrow">{eyebrow}</span>
                    </span>
                    <Button
                        icon
                        shape="ghost"
                        size="small"
                        className="vd-fu-close shrink-0"
                        onClick={finish}
                        title={c('vd:FirstUse').t`Close the tour`}
                        data-testid="vd-first-use-close"
                    >
                        <IcCross alt={c('vd:FirstUse').t`Close the tour`} />
                    </Button>
                </div>
                <h2 className="vd-fu-title" id="vd-first-use-title">
                    {title}
                </h2>
                {content}
            </ModalTwoContent>
            <ModalTwoFooter className="vd-fu-footer">
                {at === 0 ? (
                    <Button shape="ghost" onClick={finish} data-testid="vd-first-use-skip">
                        {c('vd:FirstUse').t`Skip the tour`}
                    </Button>
                ) : (
                    <Button shape="outline" onClick={back} data-testid="vd-first-use-back">
                        {c('vd:FirstUse').t`Back`}
                    </Button>
                )}
                <Button color="norm" onClick={next} data-testid="vd-first-use-next">
                    {last
                        ? c('vd:FirstUse').t`Start using Drive`
                        : at === 0
                          ? c('vd:FirstUse').t`Show me`
                          : c('vd:FirstUse').t`Next`}
                </Button>
            </ModalTwoFooter>
        </ModalTwo>
    );
};

export default VdFirstUse;
