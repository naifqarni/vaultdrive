// vaultdrive: a file name in two isolates (Ledger, decision 16). Copied to
// applications/drive/src/app/vaultdrive/ by web/scripts/drive-look.mjs, which uses it for the name
// in Drive's lists (NameCell) in place of Proton's MiddleEllipsis.
//
//   <span class="vd-fn"><bdi dir="auto" class="vd-fn-base">ميزانية 2027</bdi><bdi dir="ltr" class="vd-fn-ext">.xlsx</bdi></span>
//
// The base truncates; the extension is dimmer, never truncates and sits at the reading end. Its own
// LTR isolate keeps ".xlsx" from turning into "xlsx." next to Arabic or digits. The stylesheet puts a
// 5px gap only where the base runs against the page (an Arabic base on an English page; every name on
// an Arabic page), set here as data-base-dir from the base's first strong character.
import type { HTMLAttributes } from 'react';
import { useLayoutEffect, useRef, useState } from 'react';

import clsx from '@proton/utils/clsx';

const RTL_FIRST = /^[^A-Za-z\u00C0-\u024F\u0370-\u03FF\u0400-\u04FF]*[\u0590-\u08FF\uFB1D-\uFDFF\uFE70-\uFEFF]/;

export const vdBaseDir = (text: string): 'rtl' | 'ltr' => (RTL_FIRST.test(text) ? 'rtl' : 'ltr');

interface Props extends HTMLAttributes<HTMLSpanElement> {
    name: string;
    /** The extension with its dot (".xlsx"), or '' for folders and names without one. */
    extension?: string;
    'data-testid'?: string;
}

export const VdFileName = ({ name, extension = '', className, ...rest }: Props) => {
    const base = extension && name.endsWith(extension) ? name.slice(0, -extension.length) : name;
    const ext = base === name ? '' : extension;
    const ref = useRef<HTMLElement>(null);
    const [truncated, setTruncated] = useState(false);

    useLayoutEffect(() => {
        const el = ref.current;
        if (el) {
            setTruncated(el.scrollWidth > el.clientWidth + 1);
        }
    }, [name]);

    return (
        <span
            className={clsx('vd-fn', className)}
            data-base-dir={vdBaseDir(base)}
            title={truncated ? name : undefined}
            {...rest}
        >
            <bdi dir="auto" className="vd-fn-base" ref={ref}>
                {base}
            </bdi>
            {ext ? (
                <bdi dir="ltr" className="vd-fn-ext">
                    {ext}
                </bdi>
            ) : null}
        </span>
    );
};
