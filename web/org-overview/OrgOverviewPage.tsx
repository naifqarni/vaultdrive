// The "Overview" page of an organization's settings: the first page its administrators see.
// It answers these questions at a glance, from one read of GET /core/v4/organizations/overview
// (internal/server/org_overview.go):
//
//   - What does the organization have? Its plan, and the license that covers it.
//   - How full is the organization? Seats and the storage pool, with what is assigned.
//   - How well are its accounts protected? Two-factor sign-in and recovery, with reminders.
//   - What is left to set up? A checklist that links to the page where each step is done,
//     and says whom to ask for the steps only the server's operator can start.
//   - What does it enforce? Each policy as it stands, with a link to the page that sets it.
//
// web/scripts/org-overview.mjs adds the page to the Account app, with overview.ts next to it.
// Everything here lays out with logical properties, so it reads the same in Arabic.
import type { CSSProperties, ReactNode } from 'react';
import { useEffect, useState } from 'react';

import { c, msgid } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import { ButtonLike } from '@proton/atoms/Button/ButtonLike';
import { CircleLoader } from '@proton/atoms/CircleLoader/CircleLoader';
import { Badge } from '@proton/components/components/badge/Badge';
import { useConfirmActionModal } from '@proton/components/components/confirmActionModal/ConfirmActionModal';
import SettingsLink from '@proton/components/components/link/SettingsLink';
import Meter from '@proton/components/components/progress/Meter';
import SettingsParagraph from '@proton/components/containers/account/SettingsParagraph';
import SettingsSectionWide from '@proton/components/containers/account/SettingsSectionWide';
import useAuthentication from '@proton/components/hooks/useAuthentication';
import { IcCheckmark } from '@proton/icons/icons/IcCheckmark';
import { IcCheckmarkCircleFilled } from '@proton/icons/icons/IcCheckmarkCircleFilled';
import { IcCircle } from '@proton/icons/icons/IcCircle';
import { IcExclamationCircleFilled } from '@proton/icons/icons/IcExclamationCircleFilled';
import { IcInfoCircle } from '@proton/icons/icons/IcInfoCircle';
import useLoading from '@proton/hooks/useLoading';
import { getAppHref } from '@proton/shared/lib/apps/helper';
import { APPS, type APP_NAMES } from '@proton/shared/lib/constants';

import {
    type Overview,
    STAGE_PATHS,
    STEP_PATHS,
    type Stage,
    type Step,
    type StepState,
    bytes,
    coverage,
    guide,
    guideProgress,
    percent,
    subscriptionState,
} from './overview';
import './org-overview.scss';

// The page's language, with Western digits in Arabic too (Ledger, decision 20).
const locale = () => {
    const lang = (typeof document !== 'undefined' && document.documentElement.lang) || undefined;
    return lang && lang.startsWith('ar') ? `${lang}-u-nu-latn` : lang;
};
const num = (n: number) => new Intl.NumberFormat(locale()).format(n);

// One figure in a card: a big number, what it is, and a line under it.
const Card = ({
    title,
    value,
    note,
    children,
    testId,
}: {
    title: string;
    value: ReactNode;
    note?: ReactNode;
    children?: ReactNode;
    testId: string;
}) => (
    <section
        className="border border-weak rounded-lg p-4 bg-norm flex flex-column gap-2"
        aria-label={title}
        data-testid={testId}
    >
        <h3 className="text-rg text-semibold color-weak m-0">{title}</h3>
        <div className="text-2xl text-bold text-tabular-nums">{value}</div>
        {children}
        {note && <div className="text-sm color-weak">{note}</div>}
    </section>
);

const StateIcon = ({ state }: { state: StepState }) => {
    switch (state) {
        case 'done':
            return <IcCheckmarkCircleFilled className="color-success shrink-0" size={5} alt={c('vd:OrgOverview').t`Done`} />;
        case 'attention':
            return (
                <IcExclamationCircleFilled
                    className="color-danger shrink-0"
                    size={5}
                    alt={c('vd:OrgOverview').t`Needs attention`}
                />
            );
        case 'operator':
            return <IcInfoCircle className="color-weak shrink-0" size={5} alt={c('vd:OrgOverview').t`Set up by the server operator`} />;
        default:
            return <IcCircle className="color-weak shrink-0" size={5} alt={c('vd:OrgOverview').t`To do`} />;
    }
};

const dateText = (unix: number) =>
    new Intl.DateTimeFormat(locale(), { year: 'numeric', month: 'long', day: 'numeric' }).format(new Date(unix * 1000));

const SubBadge = ({ o }: { o: Overview }) => {
    const st = subscriptionState(o.Subscription?.License);
    const [type, text] =
        st === 'read_only'
            ? (['error', c('vd:OrgOverview').t`Expired: read-only`] as const)
            : st === 'grace'
              ? (['warning', c('vd:OrgOverview').t`Expired: renew soon`] as const)
              : st === 'ending'
                ? (['warning', c('vd:OrgOverview').t`Ending soon`] as const)
                : (['success', c('vd:OrgOverview').t`Active`] as const);
    return (
        <Badge type={type} className="" data-testid="org-overview-subscription-state" data-state={st}>
            {text}
        </Badge>
    );
};

// One line of a list: what it is, where it stands, and where to change it.
const Row = ({
    label,
    value,
    path,
    action,
    testId,
    first,
}: {
    label: string;
    value: ReactNode;
    path?: string;
    action?: string;
    testId: string;
    first?: boolean;
}) => (
    <li className={`flex flex-nowrap items-center gap-3 p-4 ${first ? '' : 'border-top border-weak'}`} data-testid={testId}>
        <div className="flex-1 min-w-0">
            <div className="text-semibold">{label}</div>
            <div className="color-weak text-sm text-break">{value}</div>
        </div>
        {path && action && (
            <ButtonLike as={SettingsLink} path={path} size="small" shape="outline" className="shrink-0">
                {action}
            </ButtonLike>
        )}
    </li>
);

const twoFactorName = (r: number) =>
    r === 2
        ? c('vd:OrgOverview').t`Required of everyone`
        : r === 1
          ? c('vd:OrgOverview').t`Required of administrators`
          : c('vd:OrgOverview').t`Not required`;

const policyName = (p: number) =>
    p === 2
        ? c('vd:OrgOverview').t`Nobody outside the organization`
        : p === 1
          ? c('vd:OrgOverview').t`Linked organizations only`
          : c('vd:OrgOverview').t`Guests and linked organizations`;

// The words of each step: its title, and a line that says where it stands.
const stepText = (s: Step, o: Overview): { title: string; detail: string; action?: string } => {
    const n = s.count || 0;
    const domain = o.Domain?.Domain || '';
    const checkError = o.Domain?.CheckError || '';
    switch (s.id) {
        case 'key':
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`Organization key`,
                      detail: c('vd:OrgOverview').t`Set up. You can add users and help them recover their accounts.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`Organization key`,
                      detail: c('vd:OrgOverview')
                          .t`Not set up yet. Without it you cannot add users or recover their accounts.`,
                      action: c('vd:OrgOverview').t`Set up`,
                  };
        case 'domain':
            if (s.state === 'operator') {
                return {
                    title: c('vd:OrgOverview').t`Your own domain`,
                    detail: c('vd:OrgOverview')
                        .t`Ask your server operator to give the organization its own domain, so your people sign in at your address.`,
                };
            }
            if (s.state === 'done') {
                return {
                    title: c('vd:OrgOverview').t`Your own domain`,
                    detail: c('vd:OrgOverview').t`${domain} is verified and in use.`,
                };
            }
            return {
                title: c('vd:OrgOverview').t`Your own domain`,
                detail: checkError
                    ? c('vd:OrgOverview').t`The DNS records of ${domain} are not right yet: ${checkError}`
                    : c('vd:OrgOverview').t`${domain} waits for its DNS records to be checked by your server operator.`,
            };
        case 'sso':
            if (s.state === 'operator') {
                return {
                    title: c('vd:OrgOverview').t`Single sign-on`,
                    detail: c('vd:OrgOverview')
                        .t`Ask your server operator to turn on single sign-on for your email domain. Then connect your identity provider here.`,
                };
            }
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`Single sign-on`,
                      detail: o.SSO.Required
                          ? c('vd:OrgOverview').t`On and required: everyone signs in through your identity provider.`
                          : c('vd:OrgOverview').t`On. People can sign in through your identity provider.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`Single sign-on`,
                      detail: c('vd:OrgOverview')
                          .t`Connect your identity provider, such as Keycloak, Entra ID or Okta, so people sign in with their work account.`,
                      action: c('vd:OrgOverview').t`Connect`,
                  };
        case 'scim':
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`User provisioning (SCIM)`,
                      detail: c('vd:OrgOverview').t`On. Your identity provider adds and removes users.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`User provisioning (SCIM)`,
                      detail: c('vd:OrgOverview')
                          .t`Let your identity provider add people and end their access when they leave.`,
                      action: c('vd:OrgOverview').t`Turn on`,
                  };
        case 'require2fa':
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`Two-factor sign-in required`,
                      detail: o.SSO.Required
                          ? c('vd:OrgOverview').t`Sign-in goes through your identity provider, which asks for the second factor.`
                          : c('vd:OrgOverview').t`Everyone must sign in with a second factor.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`Two-factor sign-in required`,
                      detail:
                          o.Security.TwoFactorRequired === 1
                              ? c('vd:OrgOverview').t`Required of administrators only. Require it of everyone.`
                              : c('vd:OrgOverview').t`Not required yet. Require it so a stolen password is not enough.`,
                      action: c('vd:OrgOverview').t`Require`,
                  };
        case 'twoFactor':
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`Accounts with two-factor sign-in`,
                      detail: c('vd:OrgOverview').t`Every account is covered.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`Accounts with two-factor sign-in`,
                      detail: c('vd:OrgOverview').ngettext(
                          msgid`${n} account signs in with a password alone.`,
                          `${n} accounts sign in with a password alone.`,
                          n
                      ),
                      action: c('vd:OrgOverview').t`Send a reminder`,
                  };
        case 'recovery':
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`Accounts that can be recovered`,
                      detail: c('vd:OrgOverview').t`Every account has a recovery phrase or file.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`Accounts that can be recovered`,
                      detail: c('vd:OrgOverview').ngettext(
                          msgid`${n} account has no way to recover its data after a lost password.`,
                          `${n} accounts have no way to recover their data after a lost password.`,
                          n
                      ),
                      action: c('vd:OrgOverview').t`Send a reminder`,
                  };
        case 'sharing': {
            const policy = policyName(o.Sharing.Policy);
            return s.state === 'done'
                ? {
                      title: c('vd:OrgOverview').t`Sharing outside the organization`,
                      detail: c('vd:OrgOverview').t`Members may share with: ${policy}.`,
                  }
                : {
                      title: c('vd:OrgOverview').t`Sharing outside the organization`,
                      detail: c('vd:OrgOverview')
                          .t`Members may share with guests and linked organizations, the default. Choose what fits your organization.`,
                      action: c('vd:OrgOverview').t`Review`,
                  };
        }
    }
};

// The words of each stage of the guided setup: its title, where it stands, and its action.
const stageText = (st: Stage, o: Overview): { title: string; detail: string; action?: string } => {
    const done = st.state === 'done';
    switch (st.id) {
        case 'key':
            return {
                title: c('vd:OrgOverview').t`Create the organization key`,
                detail: done
                    ? c('vd:OrgOverview').t`Done. People can join, and you can help them recover their accounts.`
                    : c('vd:OrgOverview')
                          .t`Made in your browser with your password; the server keeps it only in locked form. Until it exists, nobody can join and accounts cannot be recovered.`,
                action: done ? undefined : c('vd:OrgOverview').t`Set up`,
            };
        case 'security':
            return {
                title: c('vd:OrgOverview').t`Set sign-in security`,
                detail: done
                    ? o.SSO.Required
                        ? c('vd:OrgOverview').t`Done. Everyone signs in through your identity provider.`
                        : c('vd:OrgOverview').t`Done. Two-factor sign-in is required of everyone.`
                    : c('vd:OrgOverview')
                          .t`Require two-factor sign-in, so a stolen password is not enough, and connect your company sign-in if you have one.`,
                action: done ? c('vd:OrgOverview').t`Review` : c('vd:OrgOverview').t`Open`,
            };
        case 'sharing': {
            const policy = policyName(o.Sharing.Policy);
            return {
                title: c('vd:OrgOverview').t`Choose who people can share with`,
                detail: done
                    ? c('vd:OrgOverview').t`Done. Members may share with: ${policy}.`
                    : c('vd:OrgOverview')
                          .t`Members may share with guests and linked organizations, the default. Keep it, or limit it to what fits your organization.`,
                action: done ? c('vd:OrgOverview').t`Change` : c('vd:OrgOverview').t`Choose`,
            };
        }
        case 'watermark':
            return {
                title: c('vd:OrgOverview').t`Watermark`,
                detail: done
                    ? o.Policies?.Watermark.Locked
                        ? c('vd:OrgOverview').t`On for every file, shares cannot turn it off.`
                        : c('vd:OrgOverview').t`On for every file.`
                    : c('vd:OrgOverview')
                          .t`Stamp the viewer's name on previews, prints and image and PDF downloads in the apps. It deters and traces leaks; it cannot stop screenshots.`,
                action: done ? c('vd:OrgOverview').t`Change` : c('vd:OrgOverview').t`Choose`,
            };
        case 'invite': {
            const n = Math.max(0, o.Members.Active - 1) + o.Members.Invited;
            return {
                title: c('vd:OrgOverview').t`Invite people`,
                detail: done
                    ? c('vd:OrgOverview').ngettext(
                          msgid`Done. ${n} person besides you has an account or an invitation.`,
                          `Done. ${n} people besides you have an account or an invitation.`,
                          n
                      )
                    : c('vd:OrgOverview').t`Add your team, by email invitation or with a first password.`,
                action: done ? c('vd:OrgOverview').t`Manage users` : c('vd:OrgOverview').t`Add people`,
            };
        }
        case 'migrate':
            return {
                title: c('vd:OrgOverview').t`Move from old cloud`,
                detail: c('vd:OrgOverview').t`Bring files and folders over from your old cloud service, in Drive.`,
                action: c('vd:OrgOverview').t`Open in Drive`,
            };
    }
};

// The two steps whose action is a reminder email to the accounts concerned.
const REMINDERS: Partial<Record<Step['id'], string>> = {
    twoFactor: 'core/v4/organizations/2fa/remind',
    recovery: 'core/v4/organizations/members/without-recovery/remind',
};

const OrgOverviewPage = (_: { app: APP_NAMES }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const [overview, setOverview] = useState<Overview>();
    const [failed, setFailed] = useState(false);
    const [reminding, withReminding] = useLoading();
    const [confirmModal, showConfirm] = useConfirmActionModal();
    const authentication = useAuthentication();

    const load = async (signal?: AbortSignal) => {
        try {
            const res = await api<{ Overview: Overview }>({
                url: 'core/v4/organizations/overview',
                method: 'get',
                signal,
            });
            setOverview(res.Overview);
            setFailed(false);
        } catch {
            if (!signal?.aborted) {
                setFailed(true);
            }
        }
    };

    useEffect(() => {
        const ac = new AbortController();
        void load(ac.signal);
        return () => ac.abort();
    }, []);

    if (failed && !overview) {
        return (
            <SettingsSectionWide>
                <SettingsParagraph>{c('vd:OrgOverview').t`The overview could not be loaded.`}</SettingsParagraph>
                <Button onClick={() => void load()} data-testid="org-overview-retry">
                    {c('vd:OrgOverview').t`Try again`}
                </Button>
            </SettingsSectionWide>
        );
    }
    if (!overview) {
        return (
            <SettingsSectionWide>
                <CircleLoader size="medium" />
            </SettingsSectionWide>
        );
    }

    const o = overview;
    const stages = guide(o);
    const progress = guideProgress(stages);
    const complete = progress.done === progress.total;
    const guideDoneText = num(progress.done);
    const guideTotalText = num(progress.total);
    const orgName = o.Name || c('vd:OrgOverview').t`your organization`;
    const twoFA = coverage(o.Members.Active, o.Security.WithoutTwoFactor);
    const recovery = coverage(o.Members.Active, o.Security.WithoutRecovery);
    const lang = locale();
    const usedSpace = bytes(o.Storage.Used, lang);
    const maxSpace = bytes(o.Storage.Max, lang);
    const assigned = bytes(o.Storage.Assigned, lang);
    const seatsUsed = num(o.Seats.Used);
    const seatsMax = num(o.Seats.Max);
    const seatsLeft = num(Math.max(0, o.Seats.Max - o.Seats.Used));
    const invited = o.Members.Invited;

    const remind = (s: Step) => {
        const url = REMINDERS[s.id];
        if (!url) {
            return;
        }
        const n = s.count || 0;
        showConfirm({
            title: c('vd:OrgOverview').t`Send a reminder`,
            message: c('vd:OrgOverview').ngettext(
                msgid`An email goes to the ${n} account concerned, asking them to set this up in their account settings.`,
                `An email goes to the ${n} accounts concerned, asking them to set this up in their account settings.`,
                n
            ),
            submitText: c('vd:OrgOverview').t`Send`,
            actionType: 'norm',
            canUndo: true,
            onSubmit: () =>
                withReminding(
                    api<{ Reminded?: number }>({ url, method: 'post' }).then(() => {
                        createNotification({ text: c('vd:OrgOverview').t`Reminder sent` });
                    })
                ),
        });
    };

    // One sub-step of a stage (the sign-in and security checks): what it is, where it stands, and
    // its action, a reminder email or a link to its page.
    const subRow = (s: Step) => {
        const t = stepText(s, o);
        const path = STEP_PATHS[s.id];
        const reminder = s.state !== 'done' && !!REMINDERS[s.id];
        return (
            <li key={s.id} className="vd-ov-sub" data-testid={`org-overview-step-${s.id}`} data-state={s.state}>
                <StateIcon state={s.state} />
                <div className="flex-1 min-w-0">
                    <div className="vd-ov-sub-title">{t.title}</div>
                    <div className="vd-ov-sub-detail">{t.detail}</div>
                </div>
                {reminder && (
                    <Button size="small" shape="outline" className="shrink-0" loading={reminding} onClick={() => remind(s)}>
                        {t.action}
                    </Button>
                )}
                {!reminder && t.action && path && (
                    <ButtonLike as={SettingsLink} path={path} size="small" shape="outline" className="shrink-0">
                        {t.action}
                    </ButtonLike>
                )}
            </li>
        );
    };

    const guideBlock = (
        <div className="vd-ov-guide" data-testid="org-overview-guide" data-complete={complete ? '' : undefined}>
            <div className="vd-ov-guide-head">
                <div className="min-w-0">
                    <h2 className="vd-ov-h2 m-0">
                        {complete
                            ? c('vd:OrgOverview').t`Setup is complete`
                            : c('vd:OrgOverview').t`Set up ${orgName}`}
                    </h2>
                    <p className="vd-ov-guide-lead">
                        {complete
                            ? c('vd:OrgOverview').t`Every required step is done. You can come back to any of them here.`
                            : c('vd:OrgOverview')
                                  .t`Work through these steps in order. Each one opens the page where it is done, and this list keeps your place.`}
                    </p>
                </div>
                <span className="vd-ov-guide-count" data-testid="org-overview-readiness">
                    {c('vd:OrgOverview').t`${guideDoneText} of ${guideTotalText} done`}
                </span>
            </div>
            <Meter
                className="mb-4"
                value={percent(progress.done, progress.total)}
                label={c('vd:OrgOverview').t`Setup progress`}
                thin
                optimum={100}
                low={50}
                high={99}
            />
            <ol className="vd-ov-stages" data-testid="org-overview-steps">
                {stages.map((st, i) => {
                    const t = stageText(st, o);
                    const current = progress.current === st.id;
                    const href =
                        st.id === 'migrate' ? getAppHref(STAGE_PATHS.migrate, APPS.PROTONDRIVE, authentication.localID) : '';
                    const showSubs = st.steps.length > 1 && (current || st.state === 'attention');
                    return (
                        <li
                            key={st.id}
                            className="vd-ov-stage"
                            data-testid={`org-overview-stage-${st.id}`}
                            data-state={st.state}
                            aria-current={current ? 'step' : undefined}
                        >
                            <span className="vd-ov-stage-n" aria-hidden="true">
                                {st.state === 'done' ? <IcCheckmark size={3} /> : i + 1}
                            </span>
                            <div className="vd-ov-stage-body">
                                <div className="vd-ov-stage-row">
                                    <div className="flex-1 min-w-0">
                                        <h3 className="vd-ov-stage-title">
                                            {t.title}
                                            {st.optional && (
                                                <span className="vd-ov-tag">{c('vd:OrgOverview').t`Optional`}</span>
                                            )}
                                        </h3>
                                        <div className="vd-ov-stage-detail">{t.detail}</div>
                                    </div>
                                    {t.action && st.id === 'migrate' && (
                                        <ButtonLike as="a" href={href} size="small" shape="outline" className="shrink-0">
                                            {t.action}
                                        </ButtonLike>
                                    )}
                                    {t.action && st.id !== 'migrate' && (
                                        <ButtonLike
                                            as={SettingsLink}
                                            path={STAGE_PATHS[st.id]}
                                            size="small"
                                            color={current ? 'norm' : undefined}
                                            shape={current ? undefined : 'outline'}
                                            className="shrink-0"
                                            data-testid={`org-overview-stage-${st.id}-go`}
                                        >
                                            {t.action}
                                        </ButtonLike>
                                    )}
                                </div>
                                {showSubs && <ul className="vd-ov-subs">{st.steps.map(subRow)}</ul>}
                            </div>
                        </li>
                    );
                })}
            </ol>
        </div>
    );

    return (
        <>
            {confirmModal}
            <SettingsSectionWide>
                <div className="flex flex-nowrap items-baseline gap-2 mb-2">
                    <h2 className="vd-ov-h2 m-0" data-testid="org-overview-name">
                        {o.Name || c('vd:OrgOverview').t`Your organization`}
                    </h2>
                </div>
                <SettingsParagraph>
                    {c('vd:OrgOverview')
                        .t`How full your organization is, how well its accounts are protected, and what is left to set up. Files stay end-to-end encrypted: none of this reads them.`}
                </SettingsParagraph>

                {!complete && guideBlock}

                <div
                    className="grid-auto-fill gap-4 mb-8"
                    style={{ '--min-grid-template-column-size': '14rem' } as CSSProperties}
                    data-testid="org-overview-cards"
                >
                    <Card
                        testId="org-overview-seats"
                        title={c('vd:OrgOverview').t`Users`}
                        value={c('vd:OrgOverview').t`${seatsUsed} of ${seatsMax}`}
                        note={
                            invited > 0
                                ? c('vd:OrgOverview').ngettext(
                                      msgid`${invited} invitation not accepted yet`,
                                      `${invited} invitations not accepted yet`,
                                      invited
                                  )
                                : c('vd:OrgOverview').t`${seatsLeft} seats left`
                        }
                    >
                        <Meter
                            value={percent(o.Seats.Used, o.Seats.Max)}
                            label={c('vd:OrgOverview').t`Seats used`}
                            thin
                        />
                    </Card>
                    <Card
                        testId="org-overview-storage"
                        title={c('vd:OrgOverview').t`Storage`}
                        value={c('vd:OrgOverview').t`${usedSpace} of ${maxSpace}`}
                        note={c('vd:OrgOverview').t`${assigned} assigned to users`}
                    >
                        <Meter
                            value={percent(o.Storage.Used, o.Storage.Max)}
                            label={c('vd:OrgOverview').t`Storage used`}
                            thin
                        />
                    </Card>
                    <Card
                        testId="org-overview-2fa"
                        title={c('vd:OrgOverview').t`Two-factor sign-in`}
                        value={`${num(twoFA)}%`}
                        note={c('vd:OrgOverview').t`of active accounts`}
                    >
                        <Meter value={twoFA} label={c('vd:OrgOverview').t`Accounts with two-factor sign-in`} thin optimum={100} low={50} high={99} />
                    </Card>
                    <Card
                        testId="org-overview-recovery"
                        title={c('vd:OrgOverview').t`Account recovery`}
                        value={`${num(recovery)}%`}
                        note={c('vd:OrgOverview').t`of active accounts can be recovered`}
                    >
                        <Meter value={recovery} label={c('vd:OrgOverview').t`Accounts that can be recovered`} thin optimum={100} low={50} high={99} />
                    </Card>
                </div>
            </SettingsSectionWide>

            {o.Subscription && (
                <SettingsSectionWide>
                    <div className="flex flex-nowrap items-baseline justify-space-between gap-2 mb-2">
                        <h2 className="vd-ov-h2 m-0">{c('vd:OrgOverview').t`Subscription`}</h2>
                        <SubBadge o={o} />
                    </div>
                    <ul className="unstyled m-0 border border-weak rounded-lg" data-testid="org-overview-subscription">
                        <Row
                            first
                            testId="org-overview-subscription-plan"
                            label={c('vd:OrgOverview').t`Plan`}
                            value={o.Subscription.Title || o.Subscription.Plan}
                        />
                        <Row
                            testId="org-overview-subscription-seats"
                            label={c('vd:OrgOverview').t`Seats`}
                            value={c('vd:OrgOverview').t`${seatsUsed} of ${seatsMax} in use`}
                            path="/users-addresses"
                            action={c('vd:OrgOverview').t`Manage users`}
                        />
                        <Row
                            testId="org-overview-subscription-storage"
                            label={c('vd:OrgOverview').t`Storage`}
                            value={c('vd:OrgOverview').t`${maxSpace} for the organization, ${usedSpace} used`}
                        />
                        {o.Subscription.License && (
                            <Row
                                testId="org-overview-subscription-license"
                                label={c('vd:OrgOverview').t`License`}
                                value={
                                    o.Subscription.License.Expires > 0
                                        ? (() => {
                                              const end = dateText(o.Subscription.License.Expires);
                                              return subscriptionState(o.Subscription.License) === 'read_only' ||
                                                  subscriptionState(o.Subscription.License) === 'grace'
                                                  ? c('vd:OrgOverview').t`Ended on ${end}`
                                                  : c('vd:OrgOverview').t`Renews or ends on ${end}`;
                                          })()
                                        : c('vd:OrgOverview').t`No end date`
                                }
                            />
                        )}
                    </ul>
                    <p className="color-weak text-sm mt-2 mb-8">
                        {c('vd:OrgOverview')
                            .t`To add seats or storage, or to renew, contact your provider: they manage your subscription.`}
                    </p>
                </SettingsSectionWide>
            )}

            {complete && <SettingsSectionWide>{guideBlock}</SettingsSectionWide>}

            <SettingsSectionWide>
                <h2 className="vd-ov-h2 mb-2">{c('vd:OrgOverview').t`Policies`}</h2>
                <SettingsParagraph>
                    {c('vd:OrgOverview')
                        .t`What your organization enforces on everyone in it. Only its administrators can change these.`}
                </SettingsParagraph>
                <ul className="unstyled m-0 border border-weak rounded-lg" data-testid="org-overview-policies">
                    <Row
                        first
                        testId="org-overview-policy-2fa"
                        label={c('vd:OrgOverview').t`Two-factor sign-in`}
                        value={twoFactorName(o.Security.TwoFactorRequired)}
                        path="/authentication-security"
                        action={c('vd:OrgOverview').t`Change`}
                    />
                    {o.SSO.Available && (
                        <Row
                            testId="org-overview-policy-sso"
                            label={c('vd:OrgOverview').t`Single sign-on`}
                            value={
                                o.SSO.Required
                                    ? c('vd:OrgOverview').t`Required: everyone signs in with your identity provider`
                                    : o.SSO.Enabled
                                      ? c('vd:OrgOverview').t`On, not required`
                                      : c('vd:OrgOverview').t`Off`
                            }
                            path="/single-sign-on"
                            action={c('vd:OrgOverview').t`Change`}
                        />
                    )}
                    <Row
                        testId="org-overview-policy-sharing"
                        label={c('vd:OrgOverview').t`Sharing outside the organization`}
                        value={policyName(o.Sharing.Policy)}
                        path="/outside-sharing"
                        action={c('vd:OrgOverview').t`Change`}
                    />
                    {o.Policies && (
                        <Row
                            testId="org-overview-policy-watermark"
                            label={c('vd:OrgOverview').t`Watermark`}
                            value={
                                !o.Policies.Watermark.Enabled
                                    ? c('vd:OrgOverview').t`Off`
                                    : o.Policies.Watermark.Locked
                                      ? c('vd:OrgOverview').t`On for every file, shares cannot turn it off`
                                      : c('vd:OrgOverview').t`On for every file`
                            }
                            path="/watermark"
                            action={c('vd:OrgOverview').t`Change`}
                        />
                    )}
                </ul>
            </SettingsSectionWide>

            <SettingsSectionWide>
                <h2 className="vd-ov-h2 mb-4">{c('vd:OrgOverview').t`At a glance`}</h2>
                <dl
                    className="grid-auto-fill gap-4 m-0"
                    style={{ '--min-grid-template-column-size': '11rem' } as CSSProperties}
                    data-testid="org-overview-glance"
                >
                    {[
                        [c('vd:OrgOverview').t`Active accounts`, o.Members.Active, '/users-addresses'],
                        [c('vd:OrgOverview').t`Administrators`, o.Members.Admins, '/users-addresses'],
                        [c('vd:OrgOverview').t`Suspended`, o.Members.Suspended, '/users-addresses'],
                        [c('vd:OrgOverview').t`Signed in with single sign-on`, o.SSO.Users, '/single-sign-on'],
                        [c('vd:OrgOverview').t`Guests`, o.Sharing.Guests, '/outside-sharing'],
                        [c('vd:OrgOverview').t`Linked organizations`, o.Sharing.LinkedOrganizations, '/outside-sharing'],
                        [c('vd:OrgOverview').t`Shared drives`, o.SharedDrives, ''],
                    ].map(([label, value, path]) => (
                        <div key={label as string} className="border border-weak rounded-lg p-3">
                            <dt className="text-sm color-weak">
                                {path ? <SettingsLink path={path as string}>{label}</SettingsLink> : label}
                            </dt>
                            <dd className="m-0 text-lg text-bold text-tabular-nums">{num(value as number)}</dd>
                        </div>
                    ))}
                </dl>
            </SettingsSectionWide>
        </>
    );
};

export default OrgOverviewPage;
