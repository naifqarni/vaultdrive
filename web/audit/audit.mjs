// Gate on known vulnerabilities in the npm packages the web image ships.
//
// `pnpm audit --prod --json` on a WebClients checkout reports every workspace
// of Proton's monorepo: Pass, Wallet, Meet and the rest, which vaultdrive never
// builds. This script keeps only the advisories that reach the apps web/build.sh
// builds (the importers named on the command line and the workspace packages
// they depend on, less the build tools listed under buildOnly in
// web/audit/allowlist.json, whose code runs on the build machine and is not
// in the bundles), drops those under the severity cutoff, and fails when any
// is left that the allowlist's "accepted" list does not accept (or accepts only
// until a date that has passed).
//
//   pnpm audit --prod --json > audit.json   # in the checkout, after web/build.sh's dependency edits
//   node web/audit/audit.mjs <checkout> audit.json proton-drive proton-account proton-calendar
//
// Environment: AUDIT_LEVEL (high, the default, or critical, moderate, low);
// AUDIT_ALLOWLIST (default web/audit/allowlist.json); GITHUB_STEP_SUMMARY, when
// set, gets a Markdown table. See docs/releasing.md ("Vulnerability scanning").
import { appendFileSync, existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const levels = ['info', 'low', 'moderate', 'high', 'critical'];

export function workspaces(root) {
    // name -> { key, deps }: key is the directory with "/" as "__", which is
    // how pnpm audit names an importer at the head of a finding's path.
    const out = new Map();
    const walk = (dir, depth) => {
        if (depth > 4) return;
        for (const e of readdirSync(dir, { withFileTypes: true })) {
            if (!e.isDirectory() || e.name === 'node_modules' || e.name.startsWith('.')) continue;
            const d = join(dir, e.name);
            const pj = join(d, 'package.json');
            if (existsSync(pj) && statSync(pj).isFile()) {
                try {
                    const p = JSON.parse(readFileSync(pj, 'utf8'));
                    if (p.name) {
                        const deps = { ...p.dependencies, ...p.optionalDependencies, ...p.peerDependencies };
                        out.set(p.name, { key: relative(root, d).split('/').join('__'), deps: Object.keys(deps) });
                    }
                } catch {
                    // A template or fixture that is not JSON: not a workspace.
                }
            }
            walk(d, depth + 1);
        }
    };
    for (const top of ['applications', 'packages', 'utilities']) {
        if (existsSync(join(root, top))) walk(join(root, top), 1);
    }
    return out;
}

// shippedKeys is the set of importer keys reachable from the named importers
// through workspace dependencies, not following the build-only ones.
export function shippedKeys(ws, names, buildOnly = []) {
    const keys = new Set();
    const seen = new Set();
    const queue = [...names];
    while (queue.length) {
        const n = queue.pop();
        if (seen.has(n) || buildOnly.includes(n)) continue;
        seen.add(n);
        const w = ws.get(n);
        if (!w) {
            if (names.includes(n)) throw new Error(`no workspace named ${n}`);
            continue;
        }
        keys.add(w.key);
        queue.push(...w.deps.filter((d) => ws.has(d)));
    }
    return keys;
}

// findings returns the advisories at or above level whose paths start at a
// shipped importer, with those paths.
export function findings(report, keys, level) {
    const min = levels.indexOf(level);
    if (min < 0) throw new Error(`unknown level ${level}`);
    const out = [];
    for (const a of Object.values(report.advisories ?? {})) {
        if (levels.indexOf(a.severity) < min) continue;
        const paths = (a.findings ?? []).flatMap((f) => f.paths ?? []).filter((p) => keys.has(p.split('>')[0]));
        if (paths.length) {
            out.push({ id: a.github_advisory_id ?? String(a.id), severity: a.severity, module: a.module_name, title: a.title, url: a.url, paths });
        }
    }
    return out.sort((x, y) => levels.indexOf(y.severity) - levels.indexOf(x.severity) || x.id.localeCompare(y.id));
}

// judge splits findings into those the allowlist accepts today and those it
// does not.
export function judge(found, allowlist, today) {
    const allowed = [];
    const failing = [];
    for (const f of found) {
        const entry = allowlist.find((e) => e.id === f.id);
        if (entry && !(entry.reason && entry.expires)) throw new Error(`allowlist entry ${f.id} needs a reason and an expiry date`);
        if (entry && entry.expires >= today) {
            allowed.push({ ...f, reason: entry.reason, expires: entry.expires });
        } else {
            failing.push({ ...f, expired: entry?.expires });
        }
    }
    return { allowed, failing };
}

function main(argv) {
    const [checkout, reportPath, ...importers] = argv;
    if (!checkout || !reportPath || importers.length === 0) {
        console.error('usage: node web/audit/audit.mjs <checkout> <audit.json> <importer>...');
        return 2;
    }
    const here = dirname(fileURLToPath(import.meta.url));
    const level = process.env.AUDIT_LEVEL || 'high';
    const allowlist = JSON.parse(readFileSync(process.env.AUDIT_ALLOWLIST || join(here, 'allowlist.json'), 'utf8'));
    const report = JSON.parse(readFileSync(reportPath, 'utf8'));
    if (report.error) {
        console.error(`pnpm audit failed: ${JSON.stringify(report.error)}`);
        return 1;
    }
    const keys = shippedKeys(workspaces(checkout), importers, allowlist.buildOnly ?? []);
    const found = findings(report, keys, level);
    const { allowed, failing } = judge(found, allowlist.accepted ?? [], new Date().toISOString().slice(0, 10));

    const lines = [`### npm advisories (${level} and above) in ${importers.join(', ')}`, ''];
    lines.push(`${keys.size} workspaces shipped (build tools left out: ${(allowlist.buildOnly ?? []).join(', ') || 'none'}); ${found.length} advisories reach them; ${allowed.length} accepted in web/audit/allowlist.json; ${failing.length} failing.`, '');
    if (found.length) {
        lines.push('| Advisory | Severity | Package | Status | Title |', '|---|---|---|---|---|');
        for (const f of failing) lines.push(`| [${f.id}](${f.url}) | ${f.severity} | ${f.module} | **failing**${f.expired ? ` (allowed until ${f.expired})` : ''} | ${f.title} |`);
        for (const f of allowed) lines.push(`| [${f.id}](${f.url}) | ${f.severity} | ${f.module} | accepted until ${f.expires}: ${f.reason} | ${f.title} |`);
    }
    const md = lines.join('\n') + '\n';
    console.log(md);
    for (const f of failing) console.log(`${f.id} ${f.module}: ${f.paths.slice(0, 3).join(', ')}`);
    if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, md);
    return failing.length ? 1 : 0;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
    process.exitCode = main(process.argv.slice(2));
}
