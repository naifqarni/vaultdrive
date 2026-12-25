#!/usr/bin/env node
/**
 * What the real web clients asked the server for and didn't get, from the server logs of a
 * ci-run.sh run (one access-log line per request, VAULTDRIVE_ACCESS_LOG=1).
 *
 *   node e2e/reporter/api-report.mjs e2e/ci-out
 *
 * Writes <dir>/api-report.md with three lists: routes the server lacks (it answered 404 with
 * "unimplemented endpoint"), server errors (5xx) and refusals (other 4xx), each by route,
 * status and Proton code, with the specs that saw them. Many refusals are expected (a 422
 * "does not exist" before a volume is made, a wrong password in a spec that tests one), so
 * they are listed, not judged. In GitHub Actions the first two lists also become warning
 * annotations, which the checks API serves without the artifact.
 */
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const dir = process.argv[2] || 'e2e/ci-out';

/** key=value pairs of a slog text line, or the fields of a JSON line. */
const parse = (line) => {
    if (line.startsWith('{')) {
        try {
            return JSON.parse(line);
        } catch {
            return null;
        }
    }
    const out = {};
    for (const m of line.matchAll(/(\w+)=("(?:[^"\\]|\\.)*"|\S*)/g)) {
        out[m[1]] = m[2].startsWith('"') ? JSON.parse(m[2]) : m[2];
    }
    return out;
};

const groups = { missing: new Map(), errors: new Map(), refused: new Map() };
const add = (group, key, spec) => {
    const e = groups[group].get(key) ?? { count: 0, specs: new Set() };
    e.count++;
    e.specs.add(spec);
    groups[group].set(key, e);
};

const specs = existsSync(dir) ? readdirSync(dir, { withFileTypes: true }).filter((d) => d.isDirectory()) : [];
for (const spec of specs) {
    const file = join(dir, spec.name, 'server.log');
    if (!existsSync(file)) {
        continue;
    }
    for (const line of readFileSync(file, 'utf8').split('\n')) {
        const f = parse(line);
        if (!f) {
            continue;
        }
        if (f.msg === 'unimplemented endpoint') {
            add('missing', `${f.method} ${f.path}`, spec.name);
            continue;
        }
        if (f.msg !== 'request' || f.route === 'unmatched') {
            continue;
        }
        const status = Number(f.status);
        if (status >= 500) {
            add('errors', `${f.route} → ${status} (code ${f.code})`, spec.name);
        } else if (status >= 400 && status !== 401) {
            add('refused', `${f.route} → ${status} (code ${f.code})`, spec.name);
        }
    }
}

const list = (m) =>
    [...m.entries()]
        .sort((a, b) => b[1].count - a[1].count || a[0].localeCompare(b[0]))
        .map(([k, e]) => `- \`${k}\` ×${e.count} (${[...e.specs].sort().join(', ')})`);
const titles = {
    missing: 'Routes the server lacks',
    errors: 'Server errors',
    refused: 'Refused requests (4xx other than 401; many are expected)',
};
let md = `# API calls the server did not answer with success\n\nFrom the server logs in ${dir}, ${specs.length} spec runs.\n`;
for (const g of Object.keys(groups)) {
    md += `\n## ${titles[g]} (${groups[g].size})\n\n${list(groups[g]).join('\n') || 'None.'}\n`;
}
writeFileSync(join(dir, 'api-report.md'), md);
console.log(md);

if (process.env.GITHUB_ACTIONS) {
    // Workflow commands: newlines in a message are %0A.
    const esc = (s) => s.replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A');
    for (const g of ['missing', 'errors', 'refused']) {
        if (groups[g].size) {
            const kind = g === 'refused' ? 'notice' : 'warning';
            const body = list(groups[g]).join('\n').slice(0, 60000);
            console.log(`::${kind} title=e2e api: ${titles[g]} (${groups[g].size})::${esc(body)}`);
        }
    }
}
