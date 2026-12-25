// vaultdrive: the six steps of an organization's setup, as a short numbered list in the setup
// prompt (VdOrgSetupGate in Account, VdOrgSetupNotice in Drive), so the administrator sees the
// whole walk before the first step. The same steps, in the same order, are the guided setup on
// the organization's Overview page (web/org-overview). Copied next to both by
// web/scripts/org-setup.mjs.
import { c } from 'ttag';

import './vd-org-setup.scss';

export const VdOrgSetupSteps = () => {
    const steps: [string, boolean][] = [
        [c('vd:OrgSetup').t`Organization key`, false],
        [c('vd:OrgSetup').t`Sign-in security`, false],
        [c('vd:OrgSetup').t`Who people can share with`, false],
        [c('vd:OrgSetup').t`Watermark`, true],
        [c('vd:OrgSetup').t`Invite people`, false],
        [c('vd:OrgSetup').t`Move from old cloud`, true],
    ];
    return (
        <ol className="vd-setup-steps" aria-label={c('vd:OrgSetup').t`Setup steps`} data-testid="vd-org-setup-steps">
            {steps.map(([name, optional], i) => (
                <li key={name} aria-current={i === 0 ? 'step' : undefined}>
                    <span className="vd-setup-steps-n" aria-hidden="true">
                        {i + 1}
                    </span>
                    <span className="vd-setup-steps-name">{name}</span>
                    {i === 0 && <span className="vd-setup-steps-tag">{c('vd:OrgSetup').t`Now`}</span>}
                    {optional && <span className="vd-setup-steps-tag">{c('vd:OrgSetup').t`Optional`}</span>}
                </li>
            ))}
        </ol>
    );
};

export default VdOrgSetupSteps;
