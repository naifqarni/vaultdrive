#!/usr/bin/env node
// Drive's phone layout (v7 design, files-look/v7-mockup): below Proton's small breakpoint (680px)
//
//   - the header is one bar: menu, the section's title ("My files", "Recent", ...), the FSS app
//     switcher and the account, with the search field as a full-width row under it;
//   - bottom tabs Files, Recent, Shared and Photos, as in the Google Drive and Proton Drive
//     mobile apps;
//   - a round + button above the tabs that opens Proton's own New menu (upload, new folder, ...).
//
// The pieces are web/files-look/components/VdPhoneNav.tsx (copied into the app by files-look.mjs)
// and web/files-look/files-look-phone.scss. Run after files-look.mjs and app-switcher.mjs. Only
// layout changes: no data, encryption or permission logic (the + button is disabled exactly when
// the sidebar's New is).
//
// Usage: node web/scripts/phone-layout.mjs <path-to-WebClients>
import { copyFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = process.argv[2];
if (!root) {
    console.error('usage: phone-layout.mjs <path-to-WebClients>');
    process.exit(2);
}
const drive = 'applications/drive/src/app';
const app = join(root, drive);
if (!existsSync(app)) {
    console.log('phone-layout: no Drive app in this checkout');
    process.exit(0);
}
const here = dirname(fileURLToPath(import.meta.url));
const look = join(here, '../files-look');

let applied = 0;
let skipped = 0;
const patch = (file, from, to, what) => {
    const path = join(root, file);
    const text = readFileSync(path, 'utf8');
    if (text.includes(to)) {
        return; // already applied
    }
    if (!text.includes(from)) {
        console.warn(`phone-layout: ${file}: ${what} not patched, the code changed`);
        skipped++;
        return;
    }
    writeFileSync(path, text.replace(from, to));
    applied++;
};

// The stylesheet, after the Files look so its phone rules win.
copyFileSync(join(look, 'files-look-phone.scss'), join(app, '_vaultdrive-files-look-phone.scss'));
copyFileSync(join(look, 'components/VdPhoneNav.tsx'), join(app, 'vaultdrive/VdPhoneNav.tsx'));
patch(
    `${drive}/app.scss`,
    "@use './vaultdrive-files-look';",
    "@use './vaultdrive-files-look';\n@use './vaultdrive-files-look-phone';",
    'phone stylesheet'
);

// Header: on phones the action area is the phone bar. The desktop side of the ternary is left as
// it is (the Files look's top bar). The app switcher is web/apps (app-switcher.mjs) when present.
const header = `${drive}/legacy/components/layout/header/DriveHeaderPrivate.tsx`;
const hasSwitcher = existsSync(join(app, 'vaultdrive/VdAppSwitcher.tsx'));
patch(
    header,
    "import { SearchField } from '../../../../sections/search/searchField';",
    `import { SearchField } from '../../../../sections/search/searchField';
import { VdPhoneHeader } from '../../../../vaultdrive/VdPhoneNav';${
        hasSwitcher ? "\nimport { VdAppSwitcher as VdPhoneAppSwitcher } from '../../../../vaultdrive/VdAppSwitcher';" : ''
    }`,
    'phone header import'
);
const phoneBar = `<VdPhoneHeader search={<OptionalSearchField />}${hasSwitcher ? ' switcher={<VdPhoneAppSwitcher />}' : ''} />`;
{
    // The attribute is one line: actionArea={<wide />} or actionArea={viewportWidth['<=small'] ? <phone /> : <wide />}.
    const path = join(root, header);
    const text = readFileSync(path, 'utf8');
    const line = /^(\s*)actionArea=\{(.*)\}$/m;
    const m = text.match(line);
    if (text.includes('<VdPhoneHeader')) {
        // already applied
    } else if (!m) {
        console.warn(`phone-layout: ${header}: phone header not patched, the code changed`);
        skipped++;
    } else {
        const ternary = m[2].match(/^viewportWidth\['<=small'\] \? .*? : (<.*)$/);
        const wide = ternary ? ternary[1] : m[2];
        writeFileSync(path, text.replace(line, `$1actionArea={viewportWidth['<=small'] ? ${phoneBar} : ${wide}}`));
        applied++;
    }
}

// Bottom tabs and the + button, at the bottom of the main area, under the page.
const win = `${drive}/legacy/components/layout/DriveWindow.tsx`;
patch(
    win,
    "import AppErrorBoundary from '../AppErrorBoundary';",
    "import AppErrorBoundary from '../AppErrorBoundary';\nimport { VdPhoneNav } from '../../../vaultdrive/VdPhoneNav';",
    'phone nav import'
);
patch(
    win,
    `                <div className="flex flex-column flex-nowrap w-full">
                    <AppErrorBoundary>{children}</AppErrorBoundary>
                </div>`,
    `                <div className="vd-phone-main flex flex-column flex-nowrap w-full">
                    <AppErrorBoundary>{children}</AppErrorBoundary>
                    <VdPhoneNav newDisabled={isNewUploadDisabled || false} />
                </div>`,
    'phone nav'
);

// File list: phones show each row's modified time too, on the second line under the name
// ("2 hours ago · 39 KB", files-look-phone.scss). Proton leaves that column out below large.
patch(
    `${drive}/sections/folders/FolderDriveExplorerCells.tsx`,
    `        ...defaultModifiedTimeCellConfig,
        disabled: !viewportWidth['>=large'],`,
    `        ...defaultModifiedTimeCellConfig,
        disabled: !viewportWidth['>=large'] && !viewportWidth['<=small'],`,
    'modified time on phones'
);

// The list's first guess at a row's height, before it measures it: the phone rows are 4rem.
patch(
    'packages/drive/components/DriveExplorer/DriveExplorerBody.tsx',
    'const itemHeightRem = config?.itemHeightRem ?? defaultConfig.itemHeightRem;',
    "const itemHeightRem = config?.itemHeightRem ?? (window.matchMedia?.('(max-width: 680px)').matches ? 4 : defaultConfig.itemHeightRem);",
    'phone row height'
);

// Phones: a tap opens an item and a long press selects it, as in the Google Drive, Proton Drive
// and Files mobile apps (Proton's web list selects on a tap and opens on a double tap). While any
// item is selected a tap adds or removes items instead, and the ··· button keeps the item menu.
// Screens wider than the phone layout keep Proton's behaviour.
const interaction = 'packages/drive/components/DriveExplorer/useItemInteraction.ts';
patch(
    interaction,
    'const TOUCH_MOVE_TOLERANCE_PX = 10;',
    `const TOUCH_MOVE_TOLERANCE_PX = 10;

// vaultdrive phone layout (web/scripts/phone-layout.mjs): tap opens, long press selects.
const VD_LONG_PRESS_MS = 500;
// Mouse events a browser makes up after a touch arrive within this time; they are ignored.
const VD_TOUCH_MOUSE_MS = 800;
const vdPhone = () => typeof window !== 'undefined' && !!window.matchMedia?.('(max-width: 680px)').matches;`,
    'phone tap constants'
);
patch(
    interaction,
    `    const performSelection = useCallback(`,
    `    const vdTouchAtRef = useRef(0);
    const vdLongPressTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    useEffect(() => () => clearTimeout(vdLongPressTimerRef.current), []);
    const vdFromTouch = () => vdPhone() && Date.now() - vdTouchAtRef.current < VD_TOUCH_MOUSE_MS;

    const performSelection = useCallback(`,
    'phone tap refs'
);
patch(
    interaction,
    `            // Right click
            if (event.button === 2) {
                return;
            }

            // Preserve multi-selection`,
    `            // Right click
            if (event.button === 2) {
                return;
            }
            // vaultdrive: on a phone the touch handlers below decide.
            if (vdFromTouch()) {
                return;
            }

            // Preserve multi-selection`,
    'phone mousedown'
);
patch(
    interaction,
    `            event.stopPropagation();

            // Shift and plain clicks are idempotent, a toggle is not.`,
    `            event.stopPropagation();
            // vaultdrive: on a phone the touch handlers below decide.
            if (vdFromTouch()) {
                return;
            }

            // Shift and plain clicks are idempotent, a toggle is not.`,
    'phone click'
);
patch(
    interaction,
    `            if (openedByTouchRef.current) {
                return;
            }
            if (isDoubleClickable) {`,
    `            if (openedByTouchRef.current) {
                return;
            }
            // vaultdrive: on a phone a double click made up from two taps is not an open; the
            // touch handlers below decide.
            if (vdFromTouch()) {
                return;
            }
            if (isDoubleClickable) {`,
    'phone double click from taps'
);
patch(
    interaction,
    `    const handleTouchStart = useCallback((event: React.TouchEvent) => {
        const touch = event.changedTouches[0];
        tapStartRef.current = touch ? { x: touch.clientX, y: touch.clientY } : null;
    }, []);`,
    `    const handleTouchStart = useCallback(
        (event: React.TouchEvent) => {
            const touch = event.changedTouches[0];
            tapStartRef.current = touch ? { x: touch.clientX, y: touch.clientY } : null;
            vdTouchAtRef.current = Date.now();
            clearTimeout(vdLongPressTimerRef.current);
            if (vdPhone() && isSelectable && touch) {
                // A finger held still: select (or unselect) the item, and the tap is used up.
                vdLongPressTimerRef.current = setTimeout(() => {
                    if (tapStartRef.current) {
                        tapStartRef.current = null;
                        vdTouchAtRef.current = Date.now();
                        selection?.selectionMethods.toggleSelectItem(itemId);
                        navigator.vibrate?.(10);
                    }
                }, VD_LONG_PRESS_MS);
            }
        },
        [isSelectable, itemId, selection?.selectionMethods]
    );`,
    'phone long press'
);
patch(
    interaction,
    `        if (hasLeftTapArea) {
            tapStartRef.current = null;
        }`,
    `        if (hasLeftTapArea) {
            tapStartRef.current = null;
            clearTimeout(vdLongPressTimerRef.current);
        }`,
    'phone long press cancelled by a move'
);
patch(
    interaction,
    `    const handleTouchCancel = useCallback(() => {
        tapStartRef.current = null;`,
    `    const handleTouchCancel = useCallback(() => {
        tapStartRef.current = null;
        clearTimeout(vdLongPressTimerRef.current);`,
    'phone long press cancelled'
);
patch(
    interaction,
    `        (event: React.TouchEvent) => {
            const wasTap = tapStartRef.current !== null;
            tapStartRef.current = null;
`,
    `        (event: React.TouchEvent) => {
            const wasTap = tapStartRef.current !== null;
            tapStartRef.current = null;
            clearTimeout(vdLongPressTimerRef.current);
            vdTouchAtRef.current = Date.now();

            // vaultdrive phone layout: one tap opens, or, while items are selected, adds or
            // removes this one.
            if (vdPhone()) {
                if (!wasTap) {
                    return;
                }
                if (selection && selection.selectedItems.size > 0) {
                    if (isSelectable) {
                        selection.selectionMethods.toggleSelectItem(itemId);
                    }
                    return;
                }
                if (isDoubleClickable) {
                    openedByTouchRef.current = true;
                    clearTimeout(openedByTouchTimerRef.current);
                    openedByTouchTimerRef.current = setTimeout(() => {
                        openedByTouchRef.current = false;
                    }, TOUCH_DOUBLE_TAP_MS);
                    events?.onItemDoubleClick?.(itemId, event);
                }
                return;
            }
`,
    'phone tap opens'
);
patch(
    interaction,
    `        [isDoubleClickable, events, itemId]
    );

    const handleContextMenu`,
    `        [isDoubleClickable, events, itemId, isSelectable, selection]
    );

    const handleContextMenu`,
    'phone tap dependencies'
);
patch(
    interaction,
    `            if (!currentTarget.contains(target)) {
                return;
            }
            event.preventDefault();`,
    `            if (!currentTarget.contains(target)) {
                return;
            }
            event.preventDefault();
            // vaultdrive: on a phone a long press selects (above); the ··· button has the menu.
            if (vdPhone() && Date.now() - vdTouchAtRef.current < 2000) {
                return;
            }`,
    'phone long press is not a context menu'
);

// Transfers: on phones the card starts minimised, a bar with the state and the progress above
// the tabs, so the file list under it stays usable; its chevron opens the list (Proton's own
// minimise). Wider screens keep Proton's open card.
patch(
    `${drive}/sections/transferManager/TransferManager.tsx`,
    'const [isMinimized, setMinimized] = useState(false);',
    "const [isMinimized, setMinimized] = useState(() => typeof window !== 'undefined' && !!window.matchMedia?.('(max-width: 680px)').matches);",
    'transfers minimised on phones'
);

console.log(`phone-layout: ${applied} patches applied${skipped ? `, ${skipped} skipped` : ''}`);
