// vaultdrive: making new Proton Docs and Sheets is hidden in Drive's menus; the office suite
// (web/office) makes documents and spreadsheets instead. Existing Proton documents still open.
// The browser tests that exercise Proton Docs turn creation back on with a localStorage flag.
export const vdProtonDocsCreation = () => {
    try {
        return window.localStorage.getItem('vd-proton-docs-create') === '1';
    } catch {
        return false;
    }
};
