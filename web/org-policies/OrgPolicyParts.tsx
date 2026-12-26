// Small pieces the organization policy pages share (web/org-policies, docs/org-policies.md).
import type { ReactNode } from 'react';

import { c } from 'ttag';

import { Badge } from '@proton/components/components/badge/Badge';
import SettingsLayout from '@proton/components/containers/account/SettingsLayout';
import SettingsLayoutLeft from '@proton/components/containers/account/SettingsLayoutLeft';
import SettingsLayoutRight from '@proton/components/containers/account/SettingsLayoutRight';
import type { Api } from '@proton/shared/lib/interfaces/Api';

export const Row = ({ label, htmlFor, children }: { label: ReactNode; htmlFor?: string; children: ReactNode }) => (
    <SettingsLayout>
        <SettingsLayoutLeft>
            <label className="text-semibold" htmlFor={htmlFor}>
                {label}
            </label>
        </SettingsLayoutLeft>
        <SettingsLayoutRight>{children}</SettingsLayoutRight>
    </SettingsLayout>
);

export const OnOff = ({ on, testId }: { on: boolean; testId?: string }) =>
    on ? (
        <Badge type="success" data-testid={testId}>
            {c('vd:OrgPolicies').t`On`}
        </Badge>
    ) : (
        <Badge type="light" data-testid={testId}>
            {c('vd:OrgPolicies').t`Off`}
        </Badge>
    );

export const Hint = ({ children, testId }: { children: ReactNode; testId?: string }) => (
    <div className="color-weak text-sm mt-1" data-testid={testId}>
        {children}
    </div>
);

export const date = (t: number) => new Date(t * 1000).toLocaleDateString();
export const dateTime = (t: number) => new Date(t * 1000).toLocaleString();

export const GiB = 1024 ** 3;

// downloadFrom fetches one of the server's downloads (CSV reports, the audit log export) with
// the app's session and saves it: a plain link would go without the session's headers.
export const downloadFrom = async (api: Api, url: string, filename: string) => {
    const res = await api<Response>({ url, method: 'get', output: 'raw' });
    const blob = await res.blob();
    const a = document.createElement('a');
    const href = URL.createObjectURL(blob);
    a.href = href;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(href), 10_000);
};

export const today = () => new Date().toISOString().slice(0, 10);
