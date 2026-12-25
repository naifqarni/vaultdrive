// vaultdrive: email codes on public links (internal/server/public_email.go).
//
// Copied into packages/drive/modals/sharingModal/internal/PublicSharing/ by
// web/scripts/link-email-codes.mjs, which shows it under the public link in the sharing dialog.
//
// The owner lists the email addresses that may open the link. Visitors then have to enter one
// of them and the code the server mails to it before the link opens. The list goes to the
// server by the link's token; the link's key (after the #) is never sent.
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { useApi } from '@proton/app-context/useApi';
import { useNotifications } from '@proton/app-context/useNotifications';
import { Button } from '@proton/atoms/Button/Button';
import Toggle from '@proton/components/components/toggle/Toggle';
import TextAreaTwo from '@proton/components/components/v2/input/TextArea';
import { IcEnvelope } from '@proton/icons/icons/IcEnvelope';

const tokenOf = (url: string) => {
    try {
        return new URL(url).pathname.split('/urls/')[1]?.split('/')[0] ?? '';
    } catch {
        return '';
    }
};

const parse = (text: string) =>
    Array.from(
        new Set(
            text
                .split(/[\s,;]+/)
                .map((e) => e.trim().toLowerCase())
                .filter(Boolean)
        )
    );

export const EmailRestriction = ({ url, disabled }: { url: string; disabled?: boolean }) => {
    const api = useApi();
    const { createNotification } = useNotifications();
    const token = tokenOf(url);
    const [saved, setSaved] = useState<string[] | undefined>();
    const [available, setAvailable] = useState(true);
    const [enabled, setEnabled] = useState(false);
    const [text, setText] = useState('');
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(false);

    useEffect(() => {
        if (!token) {
            return;
        }
        api<{ Emails: string[]; Available: boolean }>({ url: `drive/urls/${token}/emails`, method: 'get', silence: true })
            .then((res) => {
                setSaved(res.Emails);
                setAvailable(res.Available);
                setEnabled(res.Emails.length > 0);
                setText(res.Emails.join('\n'));
            })
            .catch(() => setSaved(undefined));
    }, [token]);

    if (!token || saved === undefined) {
        return null;
    }

    const save = async (emails: string[]) => {
        setLoading(true);
        setError('');
        try {
            const res = await api<{ Emails: string[] }>({
                url: `drive/urls/${token}/emails`,
                method: 'put',
                data: { Emails: emails },
                silence: true,
            });
            setSaved(res.Emails);
            setText(res.Emails.join('\n'));
            setEnabled(res.Emails.length > 0);
            createNotification({
                text: res.Emails.length
                    ? c('vd:LinkEmailCodes').t`Only the listed email addresses can open the link`
                    : c('vd:LinkEmailCodes').t`Anyone with the link can open it`,
            });
        } catch (e: any) {
            setError(e?.data?.Error || c('vd:LinkEmailCodes').t`Could not save the email addresses`);
        } finally {
            setLoading(false);
        }
    };

    const handleToggle = () => {
        if (enabled) {
            setEnabled(false);
            if (saved.length) {
                void save([]);
            }
        } else {
            setEnabled(true);
        }
    };

    const emails = parse(text);
    const changed = emails.join('\n') !== saved.join('\n');

    return (
        <div className="w-full px-5 mt-2" data-testid="link-email-restriction">
            <div className="flex flex-nowrap items-center justify-space-between gap-2 px-3 py-1">
                <div className="flex flex-nowrap items-center gap-3">
                    <div
                        className="flex items-center ratio-square p-2 rounded"
                        style={{ background: enabled ? 'var(--sunken, var(--interaction-weak-minor-2))' : 'var(--interaction-weak-minor-2)' }}
                    >
                        <IcEnvelope className={enabled ? 'color-norm' : 'color-weak'} />
                    </div>
                    <div className="flex flex-column">
                        <label htmlFor="link-email-restriction-toggle">{c('vd:LinkEmailCodes').t`Require an email code`}</label>
                        <span className="text-sm color-weak">
                            {available
                                ? c('vd:LinkEmailCodes').t`Only people you list can open the link`
                                : c('vd:LinkEmailCodes').t`Needs a mail server on this drive`}
                        </span>
                    </div>
                </div>
                <Toggle
                    id="link-email-restriction-toggle"
                    checked={enabled}
                    loading={loading}
                    disabled={disabled || (!available && !enabled)}
                    onChange={handleToggle}
                />
            </div>
            {enabled && (
                <div className="px-3 pt-2">
                    <TextAreaTwo
                        id="link-email-restriction-emails"
                        value={text}
                        onValue={setText}
                        minRows={2}
                        rows={6}
                        autoGrow
                        placeholder={c('vd:LinkEmailCodes').t`name@example.com, one per line`}
                        disabled={loading || disabled}
                        error={!!error}
                    />
                    {error && <div className="text-sm color-danger mt-1">{error}</div>}
                    <div className="flex items-center justify-space-between gap-2 mt-2">
                        <span className="text-sm color-weak">
                            {c('vd:LinkEmailCodes').t`Visitors enter their email and a code we send them. Files stay end-to-end encrypted.`}
                        </span>
                        <Button
                            size="small"
                            color="norm"
                            className="shrink-0"
                            loading={loading}
                            disabled={!changed || emails.length === 0}
                            onClick={() => save(emails)}
                        >
                            {c('vd:LinkEmailCodes').t`Save`}
                        </Button>
                    </div>
                </div>
            )}
        </div>
    );
};
