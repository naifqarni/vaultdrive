/**
 * vaultdrive (web/scripts/ledger-drive.mjs): Drive's one template for empty views, in the Ledger
 * look (FINAL.md, empty.html). It replaces Proton's DriveEmptyView with the same props: instead
 * of Proton's purple illustrations, one ink-line sheet with the blue fold (empty states are one of
 * the three places the fold may appear), or a quiet line icon for the views that are not about
 * files (trash, links, photos, search). The picture is chosen from the illustration Proton
 * passes, so no caller changes.
 */
import type { PropsWithChildren, ReactNode } from 'react';
import { forwardRef } from 'react';

import { IcImage } from '@proton/icons/icons/IcImage';
import { IcLink } from '@proton/icons/icons/IcLink';
import { IcMagnifier } from '@proton/icons/icons/IcMagnifier';
import { IcTrash } from '@proton/icons/icons/IcTrash';
import clsx from '@proton/utils/clsx';
import isTruthy from '@proton/utils/isTruthy';

type MaybeString = string | false | null | undefined;
type Props = PropsWithChildren<{
    image: string;
    title: string;
    subtitle?: MaybeString | MaybeString[];

    dataTestId?: string;
    onClick?: () => void;
}>;

const filterSubtitles = (subtitle: MaybeString | MaybeString[]): string[] => {
    if (Array.isArray(subtitle)) {
        return subtitle.filter(isTruthy);
    }

    if (subtitle) {
        return [subtitle];
    }

    return [];
};

/** The sheet: ink outline, the blue fold, three quiet lines. */
export const LedgerEmptySheet = () => (
    <svg className="ledger-empty-sheet" width="64" height="80" viewBox="0 0 64 80" aria-hidden="true" focusable="false">
        <path className="sheet" d="M8 3h34l15 15v59H8z" />
        <path className="fold" d="M42 3v15h15z" />
        <path className="lines" d="M18 42h28M18 50h28M18 58h18" />
    </svg>
);

const glyphFor = (image: string): ReactNode => {
    // The illustration's file name survives in its built address (empty-trash.<hash>.svg).
    if (/empty-trash/.test(image)) {
        return <IcTrash size={8} />;
    }
    if (/empty-shared\.|empty-shared-links|no-links/.test(image)) {
        return <IcLink size={8} />;
    }
    if (/empty-photos|empty-albums/.test(image)) {
        return <IcImage size={8} />;
    }
    if (/empty-search/.test(image)) {
        return <IcMagnifier size={8} />;
    }
    return null;
};

/**
 * Common template for empty views across Drive.
 */
export const DriveEmptyView = forwardRef<HTMLDivElement, Props>(
    ({ image, title, subtitle, dataTestId, onClick, children }, ref) => {
        const glyph = glyphFor(image || '');
        return (
            // onClick is used for context menu, so we don't need to care about keyboard events
            // eslint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-static-element-interactions
            <div ref={ref} onClick={onClick} className="flex w-full flex flex-1 overflow-auto">
                <div className="ledger-empty m-auto" data-testid={dataTestId}>
                    {glyph ? (
                        <span className="ledger-empty-glyph" aria-hidden="true">
                            {glyph}
                        </span>
                    ) : (
                        <LedgerEmptySheet />
                    )}
                    <div className={clsx('ledger-empty-text', !!children && 'mb-6')}>
                        <h2 className="ledger-empty-title">{title}</h2>
                        {filterSubtitles(subtitle).map((text) => (
                            <p key={text} className="ledger-empty-sub">
                                {text}
                            </p>
                        ))}
                    </div>
                    {children}
                </div>
            </div>
        );
    }
);
DriveEmptyView.displayName = 'DriveEmptyView';
