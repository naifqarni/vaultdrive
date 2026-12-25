// vaultdrive: the app frame ("one template for every app") for the app pages that live outside
// Drive's own window: Docs (/docs) and Contacts (/people), in the calm "Teal" look
// (/mnt/project-files/calm-design/TEAL-SPEC.md). The same 64px top bar as Drive (lockup, search,
// app switcher, account), a sidebar of pill places, and the sheet with a 22px page title followed
// by its buttons. Top bar, sidebar and sheet are one white surface with no lines between them.
// Copied by web/scripts/app-switcher.mjs to packages/components/containers/app/vaultdrive, next to
// the switcher; the look is VdAppFrame.scss. Colours, type and sizes are Ledger tokens
// (web/ledger/README.md), so the four themes, Arabic and phone sizes follow.
import type { ReactNode } from 'react';

import { LedgerLockup, LedgerMark } from '../../../components/ledger/LedgerLockup';
import UserDropdown from '../../heading/UserDropdown';
import { APPS } from '@proton/shared/lib/constants';
import clsx from '@proton/utils/clsx';

import { VdAppSwitcher } from './VdAppSwitcher';

import './VdAppFrame.scss';

interface FrameProps {
    /** The lockup's app: APPS.PROTONDOCS, or 'contacts'. */
    app: string;
    /** Where the lockup links to (the app's own home). */
    home: string;
    /** The search field in the top bar. */
    search?: ReactNode;
    sidebar?: ReactNode;
    children: ReactNode;
    className?: string;
    'data-testid'?: string;
}

export const VdAppFrame = ({ app, home, search, sidebar, children, className, ...rest }: FrameProps) => (
    <div className={clsx('vd-frame', className)} data-testid={rest['data-testid']}>
        <header className="vd-frame-top">
            <a className="vd-frame-brand" href={home}>
                <LedgerLockup app={app} />
            </a>
            <div className="vd-frame-search">{search}</div>
            <div className="vd-frame-tools">
                <VdAppSwitcher />
                <UserDropdown app={APPS.PROTONDRIVE} />
            </div>
        </header>
        <div className="vd-frame-body">
            {sidebar && <nav className="vd-frame-side">{sidebar}</nav>}
            <main className="vd-frame-sheet">{children}</main>
        </div>
    </div>
);

/** The page title, its buttons right after it (New, Upload), the page's own controls at the end. */
export const VdPageHead = ({
    title,
    buttons,
    actions,
    sub,
}: {
    title: ReactNode;
    buttons?: ReactNode;
    actions?: ReactNode;
    sub?: ReactNode;
}) => (
    <div className="vd-page-head">
        <div className="vd-page-head-row">
            <h1 className="ledger-page-title m-0">{title}</h1>
            {buttons && <div className="vd-page-head-buttons">{buttons}</div>}
            {actions && <div className="vd-page-head-actions">{actions}</div>}
        </div>
        {sub && <div className="vd-page-head-sub">{sub}</div>}
    </div>
);

/** A sidebar place: the current one is a soft accent pill. */
export const VdSideItem = ({
    icon,
    label,
    current,
    onClick,
    href,
    end,
    ...rest
}: {
    icon: ReactNode;
    label: ReactNode;
    current?: boolean;
    onClick?: () => void;
    href?: string;
    end?: ReactNode;
    'data-testid'?: string;
}) => {
    const body = (
        <>
            <span className="vd-side-icon" aria-hidden="true">
                {icon}
            </span>
            <span className="vd-side-label">{label}</span>
            {end && <span className="vd-side-end">{end}</span>}
        </>
    );
    return href ? (
        <a className="vd-side-item" href={href} data-testid={rest['data-testid']}>
            {body}
        </a>
    ) : (
        <button
            type="button"
            className={clsx('vd-side-item', current && 'is-current')}
            aria-current={current ? 'page' : undefined}
            onClick={onClick}
            data-testid={rest['data-testid']}
        >
            {body}
        </button>
    );
};

/**
 * The editor's top bar (decision 25): the mark only (the file name takes the wordmark's place),
 * the file name with its extension dimmer, the save state under it, then the host chip and the
 * actions. One neutral bar on the paper, no coloured ribbon; the editor's own toolbar is below it.
 */
export const VdEditorBar = ({
    back,
    icon,
    name,
    status,
    tools,
}: {
    back: ReactNode;
    icon?: ReactNode;
    name: string;
    status?: ReactNode;
    tools?: ReactNode;
}) => {
    const dot = name.lastIndexOf('.');
    const base = dot > 0 ? name.slice(0, dot) : name;
    const ext = dot > 0 ? name.slice(dot) : '';
    return (
        <header className="vd-editor-bar">
            {back}
            <span className="vd-editor-mark" aria-hidden="true">
                <LedgerMark size={28} />
            </span>
            {icon && <span className="vd-editor-icon">{icon}</span>}
            <span className="vd-editor-file">
                <span className="vd-editor-name fn" title={name}>
                    <bdi dir="auto" className="base">
                        {base}
                    </bdi>
                    {ext && (
                        <bdi dir="ltr" className="ext">
                            {ext}
                        </bdi>
                    )}
                </span>
                {status && <span className="vd-editor-status">{status}</span>}
            </span>
            <span className="vd-editor-tools">
                {tools}
            </span>
        </header>
    );
};

export default VdAppFrame;
