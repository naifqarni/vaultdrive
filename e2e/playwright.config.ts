import { defineConfig } from '@playwright/test';

const port = Number(process.env.PORT || 4173);
const baseURL = process.env.E2E_BASE_URL || `http://127.0.0.1:${port}`;

// The flows create, share and delete files with the test account. Refuse to run them
// against anything but this machine unless E2E_ALLOW_REMOTE=1 says that is intended.
const loopback = new Set(['127.0.0.1', 'localhost', '[::1]', '::1']);
if (process.env.E2E_ALLOW_REMOTE !== '1') {
    for (const [name, value] of [
        ['API_TARGET', process.env.API_TARGET || 'http://127.0.0.1:8080'],
        ['E2E_BASE_URL', baseURL],
    ]) {
        const host = new URL(value).hostname;
        if (!loopback.has(host) && !host.endsWith('.localhost')) {
            throw new Error(`${name}=${value} is not a loopback address; set E2E_ALLOW_REMOTE=1 to test a remote server`);
        }
    }
}

export default defineConfig({
    testDir: './tests',
    // The flows build on each other (the folder made by one is used by the next), so one worker.
    workers: 1,
    fullyParallel: false,
    retries: 0,
    timeout: 120_000,
    expect: { timeout: 30_000 },
    outputDir: './test-results',
    reporter: [['list'], ['./reporter/flow-reporter.ts']],
    use: {
        baseURL,
        acceptDownloads: true,
        // A local TLS proxy in front of the server (docs/performance.md, "Uploads") has a self-signed certificate.
        ignoreHTTPSErrors: process.env.E2E_IGNORE_HTTPS_ERRORS === '1',
        screenshot: 'only-on-failure',
        trace: 'off',
        permissions: ['clipboard-read', 'clipboard-write'],
        // Use an already installed Chromium instead of the one `npx playwright install` fetches.
        launchOptions: process.env.E2E_CHROMIUM_PATH ? { executablePath: process.env.E2E_CHROMIUM_PATH } : {},
        // Otherwise full Chromium in its headless mode, not Playwright's smaller headless shell:
        // the shell has no PDF viewer, so Drive offers no PDF preview there (files-deep.spec.ts).
        ...(process.env.E2E_CHROMIUM_PATH ? {} : { channel: 'chromium' }),
    },
    // Set E2E_BASE_URL to test a client that is already being served somewhere else.
    webServer: process.env.E2E_BASE_URL
        ? undefined
        : {
              command: 'node scripts/serve-client.mjs',
              url: `${baseURL}/login`,
              reuseExistingServer: true,
              timeout: 30_000,
          },
});
