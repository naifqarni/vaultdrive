// vaultdrive: email codes on public links (internal/server/public_email.go).
//
// Copied into applications/drive/src/app/sections/publicPage/ by
// web/scripts/link-email-codes.mjs, which wraps the public page in it.
//
// When the link's owner restricted it to some email addresses, the visitor proves one of them
// with a code sent by email before the page loads anything. The server then sets a cookie that
// the page's own requests carry, so nothing else in the page changes. The link's key, after the
// #, never leaves the browser.
import type { FormEvent, ReactNode } from 'react';
import { useEffect, useState } from 'react';

import { c } from 'ttag';

import { Button } from '@proton/atoms/Button/Button';
import { InputField as InputFieldTwo } from '@proton/components/components/v2/field/InputField';
import TotpInput from '@proton/components/components/v2/input/TotpInput';
import { IcEnvelope } from '@proton/icons/icons/IcEnvelope';
import { IcLock } from '@proton/icons/icons/IcLock';

import config from '../../config';
import { PublicPageLoader } from './PublicPageLoader';
import { getPublicTokenAndPassword } from './utils/getPublicTokenAndPassword';

type Step = 'checking' | 'email' | 'code' | 'open';

const call = async (path: string, method: 'GET' | 'POST', body?: object) => {
    const res = await fetch(`/api/drive/urls/${path}`, {
        method,
        credentials: 'include',
        headers: {
            'Content-Type': 'application/json',
            'x-pm-appversion': `${config.APP_NAME}@${config.APP_VERSION}`,
        },
        body: body ? JSON.stringify(body) : undefined,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok || (data.Code !== 1000 && data.Code !== 1001)) {
        throw Object.assign(new Error(data.Error || c('vd:LinkEmailCodes').t`Something went wrong. Please try again.`), {
            code: data.Code,
        });
    }
    return data;
};

const Card = ({ title, text, children }: { title: string; text: ReactNode; children: ReactNode }) => (
    <div className="flex flex-1 items-center py-7 mb-14 h-full">
        <div
            className="ui-standard w-full relative shadow-lifted max-w-custom mx-auto px-8 py-11 rounded"
            style={{ '--max-w-custom': '30rem' }}
            data-testid="link-email-code"
        >
            <div className="flex justify-center pb-7">
                <span className="password-page--icon-container rounded p-4">
                    <IcEnvelope className="color-primary" size={7} />
                </span>
            </div>
            <h3 className="text-center text-bold mb-2">{title}</h3>
            <p className="text-center mt-0 color-weak">{text}</p>
            {children}
            <p className="flex flex-nowrap items-center justify-center gap-2 text-sm color-weak mt-8 mb-0">
                <IcLock className="shrink-0" />
                <span>{c('vd:LinkEmailCodes').t`Files stay end-to-end encrypted. The code only proves who you are.`}</span>
            </p>
        </div>
    </div>
);

export const EmailCodeGate = ({ children }: { children: ReactNode }) => {
    const [step, setStep] = useState<Step>('checking');
    const [email, setEmail] = useState('');
    const [code, setCode] = useState('');
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(false);
    const { token } = getPublicTokenAndPassword(window.location.pathname);

    useEffect(() => {
        if (!token) {
            setStep('open');
            return;
        }
        call(`${token}/email-code`, 'GET')
            .then((s) => setStep(s.EmailCodeRequired && !s.Verified ? 'email' : 'open'))
            // An unknown or expired link: let the page show its own error.
            .catch(() => setStep('open'));
    }, [token]);

    const run = async (fn: () => Promise<void>) => {
        setLoading(true);
        setError('');
        try {
            await fn();
        } catch (e: any) {
            setError(e.message);
        } finally {
            setLoading(false);
        }
    };

    const sendCode = (e?: FormEvent) => {
        e?.preventDefault();
        void run(async () => {
            await call(`${token}/email-code`, 'POST', { Email: email.trim() });
            setCode('');
            setStep('code');
        });
    };

    const verify = (e?: FormEvent) => {
        e?.preventDefault();
        void run(async () => {
            await call(`${token}/email-code/verify`, 'POST', { Email: email.trim(), Code: code });
            setStep('open');
        });
    };

    if (step === 'checking') {
        return <PublicPageLoader />;
    }
    if (step === 'open') {
        return <>{children}</>;
    }
    if (step === 'email') {
        return (
            <Card
                title={c('vd:LinkEmailCodes').t`Verify your email`}
                text={c('vd:LinkEmailCodes').t`The owner shared this link with specific people. Enter your email address to get a code.`}
            >
                <form className="w-full mt-8" onSubmit={sendCode}>
                    <div className="mt-4 mb-8">
                        <InputFieldTwo
                            bigger
                            id="link-email"
                            type="email"
                            autoComplete="email"
                            autoFocus
                            label={c('vd:LinkEmailCodes').t`Email address`}
                            placeholder="name@example.com"
                            value={email}
                            onValue={setEmail}
                            disabled={loading}
                            error={error}
                        />
                    </div>
                    <Button size="large" fullWidth color="norm" type="submit" loading={loading} disabled={!email.includes('@')}>
                        {c('vd:LinkEmailCodes').t`Send code`}
                    </Button>
                </form>
            </Card>
        );
    }
    const shownEmail = <strong key="email">{email.trim()}</strong>;
    return (
        <Card
            title={c('vd:LinkEmailCodes').t`Check your inbox`}
            text={c('vd:LinkEmailCodes').jt`If ${shownEmail} may open this link, a 6-digit code is on its way. It expires in 10 minutes.`}
        >
            <form className="w-full mt-8" onSubmit={verify}>
                <div className="mt-4 mb-8">
                    <InputFieldTwo
                        id="link-code"
                        as={TotpInput}
                        length={6}
                        autoFocus
                        autoComplete="one-time-code"
                        label={c('vd:LinkEmailCodes').t`Code`}
                        value={code}
                        onValue={setCode}
                        disableChange={loading}
                        error={error}
                    />
                </div>
                <Button size="large" fullWidth color="norm" type="submit" loading={loading} disabled={code.length !== 6}>
                    {c('vd:LinkEmailCodes').t`Verify and open`}
                </Button>
                <div className="flex justify-space-between mt-4">
                    <Button shape="underline" color="norm" size="small" disabled={loading} onClick={() => sendCode()}>
                        {c('vd:LinkEmailCodes').t`Send a new code`}
                    </Button>
                    <Button
                        shape="underline"
                        color="norm"
                        size="small"
                        disabled={loading}
                        onClick={() => {
                            setError('');
                            setStep('email');
                        }}
                    >
                        {c('vd:LinkEmailCodes').t`Use another email`}
                    </Button>
                </div>
            </form>
        </Card>
    );
};
