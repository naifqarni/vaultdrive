// vaultdrive: the guided start, FSS's first-use walkthrough, in place of Proton's "Welcome to
// Proton Drive" and Calendar welcome dialogs. Five screens, one at a time: whose server this is,
// how files are protected, the person's way back in, sharing, and bringing files in. Every
// sentence about security is a fact the code makes true, said plainly: no padlocks, no alarms.
// What each claim rests on:
//   - encrypted on this device, names too, server cannot read: Proton's Drive client encrypts
//     contents and names before upload; the server stores armored blocks (docs/crypto.md).
//   - password never sent, keys stored locked: SRP sign-in (internal/server/limit_srp.go,
//     account_keys.go stores the armored, passphrase-locked private keys).
//   - what the server sees: sizes, times, tree, sharing (security review, ui-security-claims.md).
//   - managed accounts: the organization holds a copy of the member's keys; "access account" is
//     Owner only, refused for private members, and written to the audit log as
//     member.admin_sign_in (internal/server/org_admin.go authAsMember, audit.go); an
//     administrator letting a new device in is member.device_admin_reset (auth_devices.go).
//   - private accounts: no organization copy of their keys (org_admin.go, unprivatization).
//   - recovery: the phrase is the only reset method (docs/two-factor-and-recovery.md); a recovery
//     phrase is offered to private accounts only (getIsMnemonicAvailable).
//   - link key after #: Drive share URLs carry the generated password in the fragment.
//   - calendar: start, end, time zones, RRULE and attendees are cleartext (docs/calendar.md).
//   - outside sharing set by administrators: the Outside sharing policy (web/outside-sharing).
//   - Activity page: docs/activity.md.
//
// Copied by web/scripts/first-run.mjs to packages/components/containers/vdFirstRun, and shown by
// VdGuidedStartHost.tsx. Lays out with logical properties, so it reads the same in Arabic.
import { useContext, useState } from 'react';
import type { ReactNode } from 'react';

import { c } from 'ttag';

import { useOrganization } from '@proton/account/organization/hooks';
import { useUser } from '@proton/account/user/hooks';
import { useUserSettings } from '@proton/account/userSettings/hooks';
import { Button } from '@proton/atoms/Button/Button';
import { ButtonLike } from '@proton/atoms/Button/ButtonLike';
import { ledgerHost } from '@proton/components/components/ledger/LedgerHostChip';
import { LedgerMark } from '@proton/components/components/ledger/LedgerLockup';
import SettingsLink from '@proton/components/components/link/SettingsLink';
import ModalTwo, { ModalContext } from '@proton/components/components/modalTwo/Modal';
import useAuthentication from '@proton/components/hooks/useAuthentication';
import { IcArrowRight } from '@proton/icons/icons/IcArrowRight';
import { IcCheckmark } from '@proton/icons/icons/IcCheckmark';
import { IcCross } from '@proton/icons/icons/IcCross';
import { IcDesktop } from '@proton/icons/icons/IcDesktop';
import { IcServers } from '@proton/icons/icons/IcServers';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS } from '@proton/shared/lib/constants';
import { MNEMONIC_STATUS } from '@proton/shared/lib/interfaces/User';

import { type Custody, STEPS, type StepID, custody, move } from './guidedStart';
import './VdGuidedStart.scss';

export type GuideApp = 'drive' | 'calendar' | 'account';

const stepName = (id: StepID): string => {
    switch (id) {
        case 'welcome':
            return c('vd:FirstRun').t`Your organization's server`;
        case 'protection':
            return c('vd:FirstRun').t`How your files are protected`;
        case 'recovery':
            return c('vd:FirstRun').t`Your recovery`;
        case 'sharing':
            return c('vd:FirstRun').t`Sharing the safe way`;
        case 'files':
            return c('vd:FirstRun').t`Bring your files`;
    }
};

// One fact: a short name, and the sentence that says it.
const Fact = ({ name, children, testId }: { name: string; children: ReactNode; testId?: string }) => (
    <div className="vd-guide-fact" data-testid={testId}>
        <dt>{name}</dt>
        <dd>{children}</dd>
    </div>
);

const Value = ({ children }: { children: ReactNode }) => (
    <bdi className="ledger-v" dir="ltr">
        {children}
    </bdi>
);

// Device -> encrypted -> server, drawn as three plates and two arrows (decision 7: encryption
// shown in words where it happens).
const Flow = ({ host }: { host: string }) => (
    <ol className="vd-guide-flow" aria-label={c('vd:FirstRun').t`Where your files are encrypted`}>
        <li className="vd-guide-flow-node">
            <IcDesktop size={5} className="vd-guide-flow-icon" />
            <span className="vd-guide-flow-name">{c('vd:FirstRun').t`This device`}</span>
            <span className="vd-guide-flow-note">{c('vd:FirstRun').t`Encrypts each file and its name`}</span>
        </li>
        <li className="vd-guide-flow-link" aria-hidden="true">
            <span className="vd-guide-flow-tag">{c('vd:FirstRun').t`Encrypted`}</span>
            <IcArrowRight size={4} className="vd-guide-flow-arrow" />
        </li>
        <li className="vd-guide-flow-node">
            <IcServers size={5} className="vd-guide-flow-icon" />
            <span className="vd-guide-flow-name">
                <Value>{host}</Value>
            </span>
            <span className="vd-guide-flow-note">{c('vd:FirstRun').t`Stores only the encrypted copy`}</span>
        </li>
    </ol>
);

const Status = ({ done, children }: { done: boolean; children: ReactNode }) => (
    <span className={done ? 'vd-guide-status vd-guide-status--done' : 'vd-guide-status'}>
        {done && <IcCheckmark size={4} />}
        {children}
    </span>
);

const Title = ({ children }: { children: ReactNode }) => {
    const { id } = useContext(ModalContext);
    return (
        <h2 className="vd-guide-title" id={id} data-testid="vd-guide-title">
            {children}
        </h2>
    );
};

const Lead = ({ children }: { children: ReactNode }) => {
    const { id } = useContext(ModalContext);
    return (
        <p className="vd-guide-lead" id={`${id}-description`}>
            {children}
        </p>
    );
};

const helpHref = () => {
    if (typeof window === 'undefined') {
        return '/help/';
    }
    const ar = (document.documentElement.lang || '').startsWith('ar');
    const drive = getAppHref('/', APPS.PROTONDRIVE).replace(/\/+$/, '');
    return `${drive}/help/${ar ? 'ar/' : ''}`;
};

export interface VdGuidedStartProps {
    open: boolean;
    app: GuideApp;
    /** Called when the person finishes or skips: both mean "seen". */
    onDone: () => void;
    onExit?: () => void;
}

export const VdGuidedStart = ({ open, app, onDone, onExit }: VdGuidedStartProps) => {
    const [user] = useUser();
    const [organization] = useOrganization();
    const [userSettings] = useUserSettings();
    const authentication = useAuthentication();
    const [index, setIndex] = useState(0);

    const step = STEPS[index];
    const last = index === STEPS.length - 1;
    const org = organization?.Name || '';
    // The deployment's domain, as the host chip shows it in every app.
    const host = ledgerHost();
    const who: Custody = custody(user, org);
    const email = user?.Email || user?.Name || '';
    const phraseSet = user?.MnemonicStatus === MNEMONIC_STATUS.SET;
    const recoveryFile = !!user?.Keys?.some((k) => !!k.RecoverySecret);
    const twoFactorOn = !!userSettings?.['2FA']?.Enabled;
    const localID = authentication?.localID;
    const migrateHref = getAppHref('/migrate-nextcloud', APPS.PROTONDRIVE, localID);
    const n = index + 1;
    const total = STEPS.length;

    const body = (): ReactNode => {
        switch (step) {
            case 'welcome':
                return (
                    <>
                        <Title>
                            {org ? c('vd:FirstRun').t`Welcome to ${org}` : c('vd:FirstRun').t`Welcome to FSS`}
                        </Title>
                        <Lead>
                            {org
                                ? c('vd:FirstRun')
                                      .t`This is where ${org} keeps its files, documents and calendars. Five short steps show you how your work is kept safe here.`
                                : c('vd:FirstRun')
                                      .t`This is where your files, documents and calendars are kept. Five short steps show you how your work is kept safe here.`}
                        </Lead>
                        <hr className="ledger-rule vd-guide-rule" />
                        <dl className="vd-guide-facts" data-testid="vd-guide-whose">
                            {org && <Fact name={c('vd:FirstRun').t`Organization`}>{org}</Fact>}
                            <Fact name={c('vd:FirstRun').t`Server`}>
                                <Value>{host}</Value>
                            </Fact>
                            {email && (
                                <Fact name={c('vd:FirstRun').t`Signed in as`}>
                                    <bdi className="email" dir="ltr">
                                        {email}
                                    </bdi>
                                </Fact>
                            )}
                        </dl>
                        <p className="vd-guide-note">
                            {c('vd:FirstRun')
                                .t`Sign in only on pages at ${host}. Nobody at your organization or on this server needs your password, so never give it to anyone.`}
                        </p>
                    </>
                );
            case 'protection':
                return (
                    <>
                        <Title>{stepName('protection')}</Title>
                        <Lead>
                            {c('vd:FirstRun')
                                .t`Your files are encrypted on this device before they are uploaded. ${host} keeps them, but cannot read them.`}
                        </Lead>
                        <Flow host={host} />
                        <dl className="vd-guide-facts" data-testid="vd-guide-protection">
                            <Fact name={c('vd:FirstRun').t`Files and names`}>
                                {c('vd:FirstRun')
                                    .t`Encrypted on your device, and opened only on the devices of people who are allowed to open them.`}
                            </Fact>
                            <Fact name={c('vd:FirstRun').t`Your password and keys`}>
                                {c('vd:FirstRun')
                                    .t`Your password is never sent to the server. Your keys are stored there only in locked form, and are unlocked on your device when you sign in.`}
                            </Fact>
                            <Fact name={c('vd:FirstRun').t`What the server sees`}>
                                {c('vd:FirstRun')
                                    .t`Only what it needs to work: file sizes, dates, how folders are arranged, and who shares with whom. Not what is in your files, and not their names.`}
                            </Fact>
                            {who === 'managed' && (
                                <Fact name={c('vd:FirstRun').t`Your administrators`} testId="vd-guide-admins">
                                    {c('vd:FirstRun')
                                        .t`${org} manages your account, so its administrators can recover it for you, and its owner can sign in to it. Each time is recorded in the organization's audit log.`}
                                </Fact>
                            )}
                            {who === 'private' && (
                                <Fact name={c('vd:FirstRun').t`Your administrators`} testId="vd-guide-admins">
                                    {c('vd:FirstRun')
                                        .t`Your account is private: ${org}'s administrators manage it, but hold no key that opens your files.`}
                                </Fact>
                            )}
                            {app === 'calendar' && (
                                <Fact name={c('vd:FirstRun').t`Calendar`}>
                                    {c('vd:FirstRun')
                                        .t`Event titles, descriptions and locations are encrypted. Times, repeats and guests are not, so that invitations and free/busy work.`}
                                </Fact>
                            )}
                        </dl>
                    </>
                );
            case 'recovery':
                return (
                    <>
                        <Title>{c('vd:FirstRun').t`Keep a way back in`}</Title>
                        <Lead>
                            {who === 'managed'
                                ? c('vd:FirstRun')
                                      .t`If you forget your password, ask an administrator of ${org}. The organization keeps a copy of your account keys, so it can help you back in without losing your files.`
                                : c('vd:FirstRun')
                                      .t`Only you hold the keys to your account. If you forget your password, a recovery phrase or recovery file is the only way to open your files again: without one, they stay encrypted for good.`}
                        </Lead>
                        <hr className="ledger-rule vd-guide-rule" />
                        <dl className="vd-guide-facts" data-testid="vd-guide-recovery">
                            {who !== 'managed' && (
                                <Fact name={c('vd:FirstRun').t`Recovery phrase`}>
                                    <Status done={phraseSet}>
                                        {phraseSet ? c('vd:FirstRun').t`Set up` : c('vd:FirstRun').t`Not set up yet`}
                                    </Status>
                                </Fact>
                            )}
                            {who !== 'managed' && (
                                <Fact name={c('vd:FirstRun').t`Recovery file`}>
                                    <Status done={recoveryFile}>
                                        {recoveryFile
                                            ? c('vd:FirstRun').t`Set up`
                                            : c('vd:FirstRun').t`Not set up yet`}
                                    </Status>
                                </Fact>
                            )}
                            <Fact name={c('vd:FirstRun').t`Two-factor sign-in`}>
                                <Status done={twoFactorOn}>
                                    {twoFactorOn
                                        ? c('vd:FirstRun').t`On: a stolen password alone is not enough`
                                        : c('vd:FirstRun').t`Off: add a code from an app or a security key`}
                                </Status>
                            </Fact>
                        </dl>
                        <div className="vd-guide-actions">
                            {who !== 'managed' && (
                                <ButtonLike as={SettingsLink} path="/recovery" color="norm" data-testid="vd-guide-recovery-link">
                                    {phraseSet ? c('vd:FirstRun').t`Review recovery` : c('vd:FirstRun').t`Set up recovery`}
                                </ButtonLike>
                            )}
                            {!twoFactorOn && (
                                <ButtonLike as={SettingsLink} path="/account-password" shape="outline">
                                    {c('vd:FirstRun').t`Set up two-factor sign-in`}
                                </ButtonLike>
                            )}
                        </div>
                        <p className="vd-guide-note">
                            {c('vd:FirstRun').t`Settings open in a new tab; this guide stays here.`}
                        </p>
                    </>
                );
            case 'sharing':
                return (
                    <>
                        <Title>{stepName('sharing')}</Title>
                        <Lead>
                            {c('vd:FirstRun')
                                .t`Share by adding people, not by sending copies. Each person opens the file with their own account, and you can take access back at any time.`}
                        </Lead>
                        <hr className="ledger-rule vd-guide-rule" />
                        <dl className="vd-guide-facts" data-testid="vd-guide-sharing">
                            <Fact name={org ? c('vd:FirstRun').t`People at ${org}` : c('vd:FirstRun').t`People you add`}>
                                {c('vd:FirstRun')
                                    .t`Add them by name or address. The file's key is encrypted to their account, so it opens for them and nobody else you have not added.`}
                            </Fact>
                            {org && (
                                <Fact name={c('vd:FirstRun').t`People outside`}>
                                    {c('vd:FirstRun')
                                        .t`Whether you can share outside ${org}, and with whom, is set by its administrators.`}
                                </Fact>
                            )}
                            <Fact name={c('vd:FirstRun').t`Links`}>
                                {c('vd:FirstRun')
                                    .t`A link carries its key after the # sign, a part browsers never send to the server. Anyone with the whole link can open it, so share it like a password, and give it an end date.`}
                            </Fact>
                            <Fact name={c('vd:FirstRun').t`Activity`}>
                                {c('vd:FirstRun')
                                    .t`Drive's Activity page shows who shared, changed or removed your files, and when.`}
                            </Fact>
                        </dl>
                    </>
                );
            case 'files':
                return (
                    <>
                        <Title>{stepName('files')}</Title>
                        <Lead>
                            {c('vd:FirstRun')
                                .t`Upload from this device, or move your files over from your old cloud service. Either way they are encrypted here before they are stored.`}
                        </Lead>
                        <hr className="ledger-rule vd-guide-rule" />
                        <ul className="vd-guide-cards">
                            <li className="vd-guide-card">
                                <h3>{c('vd:FirstRun').t`Upload files`}</h3>
                                <p>
                                    {c('vd:FirstRun')
                                        .t`In Drive, choose New, then Upload, or drag files and folders onto the page.`}
                                </p>
                            </li>
                            <li className="vd-guide-card">
                                <h3>{c('vd:FirstRun').t`Move from old cloud`}</h3>
                                <p>{c('vd:FirstRun').t`Bring your files and folders over from your old cloud service.`}</p>
                                <a href={migrateHref} className="vd-guide-card-link" data-testid="vd-guide-migrate">
                                    {c('vd:FirstRun').t`Move from old cloud`}
                                </a>
                            </li>
                            {user?.isAdmin && org && (
                                <li className="vd-guide-card" data-testid="vd-guide-admin-card">
                                    <h3>{c('vd:FirstRun').t`Set up ${org}`}</h3>
                                    <p>
                                        {c('vd:FirstRun')
                                            .t`As an administrator, choose sign-in rules, sharing, the watermark, and invite people.`}
                                    </p>
                                    <SettingsLink path="/organization-overview" className="vd-guide-card-link">
                                        {c('vd:FirstRun').t`Open the organization setup`}
                                    </SettingsLink>
                                </li>
                            )}
                        </ul>
                        <p className="vd-guide-note">
                            {c('vd:FirstRun').t`Questions later? Read the help pages, or open this guide again from your account menu.`}{' '}
                            <a href={helpHref()} target="_blank" rel="noreferrer">
                                {c('vd:FirstRun').t`Help pages`}
                            </a>
                        </p>
                    </>
                );
        }
    };

    const finishText =
        app === 'calendar'
            ? c('vd:FirstRun').t`Start using Calendar`
            : app === 'account'
              ? c('vd:FirstRun').t`Done`
              : c('vd:FirstRun').t`Start using Drive`;

    return (
        <ModalTwo
            open={open}
            size="large"
            fullscreenOnMobile
            disableCloseOnEscape={false}
            onClose={onDone}
            onExit={onExit}
            className="vd-guide"
            data-testid="vd-guided-start"
            data-step={step}
        >
            <div className="vd-guide-frame">
                <nav className="vd-guide-rail" aria-label={c('vd:FirstRun').t`Guided start`}>
                    <div className="vd-guide-brand">
                        <LedgerMark size={24} />
                        <span>{c('vd:FirstRun').t`Guided start`}</span>
                    </div>
                    <ol className="vd-guide-steps">
                        {STEPS.map((id, i) => (
                            <li key={id}>
                                <button
                                    type="button"
                                    className="vd-guide-step"
                                    aria-current={i === index ? 'step' : undefined}
                                    data-done={i < index ? '' : undefined}
                                    onClick={() => setIndex(i)}
                                >
                                    <span className="vd-guide-step-n" aria-hidden="true">
                                        {i < index ? <IcCheckmark size={3} /> : i + 1}
                                    </span>
                                    <span className="vd-guide-step-name">{stepName(id)}</span>
                                </button>
                            </li>
                        ))}
                    </ol>
                </nav>
                <section className="vd-guide-main">
                    <div className="vd-guide-top">
                        <span className="vd-guide-eyebrow" data-testid="vd-guide-count">
                            {c('vd:FirstRun').t`Step ${n} of ${total}`}
                            <span className="vd-guide-eyebrow-name"> · {stepName(step)}</span>
                        </span>
                        <button
                            type="button"
                            className="vd-guide-close"
                            onClick={onDone}
                            title={c('vd:FirstRun').t`Close the guide`}
                            data-testid="vd-guide-close"
                        >
                            <IcCross size={4} alt={c('vd:FirstRun').t`Close the guide`} />
                        </button>
                    </div>
                    <div className="vd-guide-meter" aria-hidden="true">
                        {STEPS.map((id, i) => (
                            <span key={id} data-on={i <= index ? '' : undefined} />
                        ))}
                    </div>
                    <div className="vd-guide-body">{body()}</div>
                    <footer className="vd-guide-footer">
                        {index === 0 ? (
                            <Button shape="ghost" onClick={onDone} data-testid="vd-guide-skip">
                                {c('vd:FirstRun').t`Skip for now`}
                            </Button>
                        ) : (
                            <Button shape="outline" onClick={() => setIndex(move(index, -1))} data-testid="vd-guide-back">
                                {c('vd:FirstRun').t`Back`}
                            </Button>
                        )}
                        <Button
                            color="norm"
                            onClick={() => (last ? onDone() : setIndex(move(index, 1)))}
                            data-testid={last ? 'vd-guide-finish' : 'vd-guide-next'}
                        >
                            {last ? finishText : c('vd:FirstRun').t`Next`}
                        </Button>
                    </footer>
                </section>
            </div>
        </ModalTwo>
    );
};

export default VdGuidedStart;
