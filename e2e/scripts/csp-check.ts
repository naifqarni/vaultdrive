// Playwright's global teardown: fails the run when the browser reported any violation of the web
// apps' Content-Security-Policy (app_headers in web/Caddyfile) while the specs ran. serve-client
// sends the policy with a report-uri to itself and keeps each report in
// results/csp-violations.jsonl (E2E_CSP_REPORTS); a report a spec announced with /__csp-expect
// (a request it makes the browser block on purpose) is marked expected and left out.
//
// With E2E_CSP=report the policy is only reported, never enforced, and this lists the violations
// as a warning without failing. On GitHub Actions the list is also an annotation on the run.
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));

interface Report {
    host?: string;
    expected?: boolean;
    'document-uri'?: string;
    documentURL?: string;
    'violated-directive'?: string;
    'effective-directive'?: string;
    effectiveDirective?: string;
    'blocked-uri'?: string;
    blockedURL?: string;
    'source-file'?: string;
    sourceFile?: string;
    'line-number'?: number;
    lineNumber?: number;
    'script-sample'?: string;
    sample?: string;
    disposition?: string;
    unparsed?: string;
}

// A URL without its query and fragment, and signed-in pages' ids (/u/0/...) left in: enough to
// tell violations apart without one line per file name or timestamp.
const path = (url: string | undefined) => {
    if (!url) {
        return '';
    }
    try {
        const u = new URL(url);
        return `${u.protocol === 'http:' || u.protocol === 'https:' ? '' : u.protocol}${u.host}${u.pathname}`;
    } catch {
        return url.split(/[?#]/)[0];
    }
};

// One line per distinct violation: directive, what was blocked, on which page and from where.
export const describe = (r: Report) => {
    if (r.unparsed !== undefined) {
        return `an unreadable report: ${r.unparsed}`;
    }
    const directive = r['effective-directive'] || r.effectiveDirective || r['violated-directive'] || '?';
    const blocked = path(r['blocked-uri'] ?? r.blockedURL ?? '');
    const source = path(r['source-file'] || r.sourceFile);
    const line = r['line-number'] ?? r.lineNumber;
    const sample = r['script-sample'] || r.sample;
    return (
        `${directive} blocked ${blocked || '(inline)'} on ${path(r['document-uri'] || r.documentURL) || r.host}` +
        (source ? ` (from ${source}${line ? `:${line}` : ''})` : '') +
        (sample ? ` "${sample}"` : '')
    );
};

export default async function cspCheck() {
    const file = resolve(process.env.E2E_CSP_REPORTS || join(here, '..', 'results', 'csp-violations.jsonl'));
    // Browsers send reports shortly after the violation: give the last page's a moment.
    await new Promise((r) => setTimeout(r, 2000));
    if (!existsSync(file)) {
        return;
    }
    const reports: Report[] = readFileSync(file, 'utf8')
        .split('\n')
        .filter(Boolean)
        .map((line) => {
            try {
                return JSON.parse(line);
            } catch {
                return { unparsed: line.slice(0, 200) };
            }
        });
    const counts = new Map<string, number>();
    for (const r of reports) {
        if (r.expected) {
            continue;
        }
        const d = describe(r);
        counts.set(d, (counts.get(d) || 0) + 1);
    }
    if (counts.size === 0) {
        console.log(`csp-check: no violations of the apps' Content-Security-Policy (${reports.length} expected)`);
        return;
    }
    const lines = [...counts].sort((a, b) => b[1] - a[1]).map(([d, n]) => `${n}x ${d}`);
    const report = process.env.E2E_CSP === 'report';
    const title = `${counts.size} distinct violations of the apps' Content-Security-Policy${report ? ' (report only)' : ''}`;
    console.log(`csp-check: ${title}:\n  ${lines.join('\n  ')}`);
    if (process.env.GITHUB_ACTIONS) {
        const esc = (s: string) => s.replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A');
        console.log(`::${report ? 'warning' : 'error'} title=${esc(title)}::${esc(lines.slice(0, 60).join('\n'))}`);
    }
    if (!report) {
        throw new Error(`csp-check: ${title} (results/csp-violations.jsonl)`);
    }
}
