/**
 * The "Session limit reached" page's list (web/scripts/session-limit.mjs): the person's other
 * browsers or devices that take a place, each with a Sign out button, so that they can sign out
 * just one, as in the Nextcloud app "devices_sessions". It uses the token from the server's
 * message (GET and DELETE /auth/v4/sessions/external/{token}[/{id}], docs/org-sessions.md),
 * called with the page's own signed-in session. If the list can't be loaded (the organization
 * only lets signed-in sessions sign others out, or the link expired), the page shows the server's
 * message instead.
 */
import { type ReactNode, useEffect, useState } from 'react';

import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';
import { getNonEmptyErrorMessage } from '@proton/shared/lib/helpers/error';

type SignIn = { ID: string; ClientName: string; DeviceName: string; CreateTime: number; LastUsedTime: number };
type Choice = { Kind: 'Browser' | 'Device'; Limit: number; SignIns: SignIn[] };

export type VdCallApi = (args: { url: string; method: string }) => Promise<any>;

const when = (t: number) =>
    new Date(t * 1000).toLocaleString(document.documentElement.lang || undefined, {
        dateStyle: 'medium',
        timeStyle: 'short',
    });

interface Props {
    token: string;
    callApi: VdCallApi;
    /** The server's message, shown until the list is in, or if it can't be loaded. */
    fallback: ReactNode;
    disabled: boolean;
    onSignedOut: () => void;
}

const VdSessionChoice = ({ token, callApi, fallback, disabled, onSignedOut }: Props) => {
    const [choice, setChoice] = useState<Choice | null>();
    const [busy, setBusy] = useState('');
    const [error, setError] = useState('');

    useEffect(() => {
        callApi({ url: `auth/v4/sessions/external/${encodeURIComponent(token)}`, method: 'get' })
            .then((r: Choice) => setChoice(r && Array.isArray(r.SignIns) ? r : null))
            .catch(() => setChoice(null));
    }, [token]);

    if (!choice || choice.SignIns.length === 0) {
        return <>{fallback}</>;
    }
    const limit = choice.Limit;
    const text =
        choice.Kind === 'Device'
            ? c('vd:SessionLimit')
                  .t`You are signed in on the most devices your organization allows (${limit}). Sign out of one of them to continue here, or sign out of all of them.`
            : c('vd:SessionLimit')
                  .t`You are signed in on the most browsers your organization allows (${limit}). Sign out of one of them to continue here, or sign out of all of them.`;

    const signOut = async (s: SignIn) => {
        setError('');
        setBusy(s.ID);
        try {
            await callApi({
                url: `auth/v4/sessions/external/${encodeURIComponent(token)}/${encodeURIComponent(s.ID)}`,
                method: 'delete',
            });
            onSignedOut();
        } catch (e) {
            setError(getNonEmptyErrorMessage(e));
        } finally {
            setBusy('');
        }
    };

    return (
        <>
            <p className="mt-4 mb-4 color-weak">{text}</p>
            <ul className="unstyled m-0 mb-6 text-left border rounded-lg" data-testid="vd-session-choice">
                {choice.SignIns.map((s, i) => {
                    const last = when(s.LastUsedTime);
                    return (
                    <li
                        key={s.ID}
                        className={`flex flex-nowrap items-center gap-3 p-3 ${i > 0 ? 'border-top' : ''}`}
                    >
                        <div className="flex-1 min-w-0">
                            <div className="text-semibold text-ellipsis">
                                {s.DeviceName ||
                                    (choice.Kind === 'Device'
                                        ? c('vd:SessionLimit').t`A device`
                                        : c('vd:SessionLimit').t`A browser`)}
                            </div>
                            <div className="color-weak text-sm">
                                {s.ClientName ? `${s.ClientName} · ` : ''}
                                {c('vd:SessionLimit').t`Last used ${last}`}
                            </div>
                        </div>
                        <Button
                            className="shrink-0"
                            shape="outline"
                            size="small"
                            loading={busy === s.ID}
                            disabled={disabled || (busy !== '' && busy !== s.ID)}
                            onClick={() => void signOut(s)}
                        >
                            {c('vd:SessionLimit').t`Sign out`}
                        </Button>
                    </li>
                    );
                })}
            </ul>
            {error && (
                <div className="color-danger text-sm mb-4" role="alert">
                    {error}
                </div>
            )}
        </>
    );
};

export default VdSessionChoice;
