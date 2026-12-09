import type { FullResult, Reporter, TestCase, TestResult } from '@playwright/test/reporter';
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

interface ApiCall {
    method: string;
    path: string;
    status: number;
    count: number;
}

interface FlowResult {
    flow: string;
    result: 'pass' | 'fail' | 'skipped' | 'not run';
    durationMs: number;
    reason?: string;
    api: ApiCall[];
}

const outputDir = join(dirname(fileURLToPath(import.meta.url)), '..', 'results');

/**
 * Writes results/flows.json and results/flows.md: one line per flow with pass or fail, and the
 * API calls the real client made during it, so an endpoint can be marked as verified.
 */
export default class FlowReporter implements Reporter {
    private flows: FlowResult[] = [];

    onTestEnd(test: TestCase, result: TestResult) {
        const api: ApiCall[] = result.attachments
            .filter((attachment) => attachment.name === 'api-calls' && attachment.body)
            .flatMap((attachment) => JSON.parse(attachment.body!.toString()));

        const skipReason = test.annotations.find((annotation) => annotation.type === 'skip')?.description;
        let outcome: FlowResult['result'];
        let reason: string | undefined;
        if (result.status === 'passed') {
            outcome = 'pass';
        } else if (result.status === 'skipped') {
            // Playwright also reports "skipped" for tests after a failure in a serial group.
            outcome = skipReason ? 'skipped' : 'not run';
            reason = skipReason || 'an earlier flow failed';
        } else {
            outcome = 'fail';
            reason = (result.error?.message || result.status).split('\n')[0].replace(/\u001b\[[0-9;]*m/g, '');
        }
        this.flows.push({ flow: test.title, result: outcome, durationMs: result.duration, reason, api });
    }

    onEnd(result: FullResult) {
        mkdirSync(outputDir, { recursive: true });
        const summary = {
            finishedAt: new Date().toISOString(),
            status: result.status,
            passed: this.flows.filter((flow) => flow.result === 'pass').length,
            total: this.flows.length,
            flows: this.flows,
        };
        writeFileSync(join(outputDir, 'flows.json'), JSON.stringify(summary, null, 2));

        const lines = [
            '# Real client flows',
            '',
            `${summary.passed} of ${summary.total} flows passed (${summary.finishedAt}).`,
            '',
            '| Flow | Result | Note |',
            '| --- | --- | --- |',
            ...this.flows.map((flow) => `| ${flow.flow} | ${flow.result} | ${(flow.reason || '').replace(/\|/g, '\\|')} |`),
            '',
            '## API calls per flow',
            '',
            'Only calls from a flow that passed count as verified with a real client.',
        ];
        for (const flow of this.flows) {
            if (!flow.api.length) {
                continue;
            }
            lines.push('', `### ${flow.flow} (${flow.result})`, '');
            for (const call of flow.api) {
                lines.push(`- \`${call.method} ${call.path}\` returned ${call.status}${call.count > 1 ? ` (${call.count} times)` : ''}`);
            }
        }
        writeFileSync(join(outputDir, 'flows.md'), lines.join('\n') + '\n');
        console.log(`\nFlow report: ${join(outputDir, 'flows.md')}`);
    }
}
