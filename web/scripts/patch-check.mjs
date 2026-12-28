// Stops the web build when a patch of Proton's WebClients no longer applies.
//
// Every web/scripts/*.mjs patch is a text replacement that, when Proton's code has moved, prints
// a line on stderr ("... not found, skipped", "... not patched, the code changed") and carries on.
// On its own that only warns, so a bump of e2e/webclients.lock could quietly ship a client
// without, say, the post-quantum default or the session limit page. patch_step (web/build-deps.sh)
// runs each patch with its stderr kept aside and hands it to this check, which fails the build on
// any line that web/expected-skips.txt does not list. This is how patch(1), quilt and
// patch-package treat a hunk that no longer applies: as an error, unless it is known.
//
//   node web/scripts/patch-check.mjs <web/expected-skips.txt> <scope> <stderr file>
//
// The list is split by the build it holds for, [drive], [drive+brand] (BRAND_DOMAIN set), [docs] and
// [docs+brand], since a skip that is harmless in one checkout can matter in another: the older Docs
// checkout misses a crypto-profile patch that Drive's must never miss.
//
// A missing list counts as empty: everything fails, never the other way round.
// WEB_PATCH_SKIPS=warn reports the same lines and lets the build go on, for a developer bumping
// the WebClients pin who wants every miss in one run. Never set it for a build that ships.
import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

// The expected lines of one scope: one stderr line each, `*` for any text, under a `[scope]`
// header; `#` comments and blank lines ignored.
export function readExpected(text, scope) {
    const entries = [];
    let current = null;
    for (const [i, raw] of text.split('\n').entries()) {
        const line = raw.trimEnd();
        if (line === '' || line.startsWith('#')) continue;
        const header = line.match(/^\[([\w+-]+)\]$/);
        if (header) {
            current = header[1];
        } else if (current === null) {
            throw new Error(`line ${i + 1}: an entry before the first [scope] header`);
        } else if (current === scope) {
            entries.push(line);
        }
    }
    return entries;
}

const toRegExp = (entry) => new RegExp(`^${entry.split('*').map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('.*')}$`);

// Node's own runtime notices ("(node:123) ExperimentalWarning: ..." and the "(Use `node
// --trace-warnings ...`" line after it) come from the runtime, not from a patch.
const runtimeNotice = (line) => /^\(node:\d+\) /.test(line) || /^\(Use `node --trace-/.test(line);

// The stderr lines that no entry of expected matches.
export function unexpected(stderr, expected) {
    const patterns = expected.map(toRegExp);
    return stderr
        .split('\n')
        .map((line) => line.trimEnd())
        .filter((line) => line !== '' && !runtimeNotice(line))
        .filter((line) => !patterns.some((re) => re.test(line)));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
    const [list, scope, errFile] = process.argv.slice(2);
    if (!list || !scope || !errFile) {
        console.error('usage: node web/scripts/patch-check.mjs <web/expected-skips.txt> <scope> <stderr file>');
        process.exit(2);
    }
    const expected = existsSync(list) ? readExpected(readFileSync(list, 'utf8'), scope) : [];
    const bad = unexpected(readFileSync(errFile, 'utf8'), expected);
    if (bad.length > 0) {
        const warnOnly = process.env.WEB_PATCH_SKIPS === 'warn';
        console.error(
            `\nweb build: ${bad.length} patch line${bad.length === 1 ? '' : 's'} not in web/expected-skips.txt [${scope}]` +
                (warnOnly ? ' (WEB_PATCH_SKIPS=warn, going on):' : ':')
        );
        for (const line of bad) console.error(`  ${line}`);
        if (!warnOnly) {
            console.error(
                "\nA patch no longer matches Proton's code. Update the patch for the new code. Only if the\n" +
                    `skip is harmless, add the line under [${scope}] in web/expected-skips.txt with a comment saying why.\n` +
                    'WEB_PATCH_SKIPS=warn lists every miss in one run (never for a build that ships).'
            );
            process.exit(1);
        }
    }
}
