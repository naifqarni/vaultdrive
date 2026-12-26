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

// Which browser runs the specs: chromium (the default), firefox, webkit (Safari's engine), or
// msedge (Chromium as Microsoft Edge ships it, an installed Edge). Customers use all four.
const browserChoice = process.env.E2E_BROWSER || 'chromium';
const browsers: Record<string, { browserName: 'chromium' | 'firefox' | 'webkit'; channel?: string }> = {
    chromium: { browserName: 'chromium' },
    firefox: { browserName: 'firefox' },
    webkit: { browserName: 'webkit' },
    msedge: { browserName: 'chromium', channel: 'msedge' },
};
if (!browsers[browserChoice]) {
    throw new Error(`E2E_BROWSER=${browserChoice}: use one of ${Object.keys(browsers).join(', ')}`);
}
const { browserName, channel } = browsers[browserChoice];

// The app copies share links to the clipboard. Each engine names what it lets a page grant
// differently: Chromium has both clipboard permissions, WebKit only clipboard-read (writing
// needs only the click), Firefox neither (its preferences below allow reading without the
// paste prompt instead). Granting a name an engine does not know fails every test.
const permissions = { chromium: ['clipboard-read', 'clipboard-write'], webkit: ['clipboard-read'], firefox: [] }[browserName];
const launchOptions =
    browserName === 'firefox'
        ? {
              firefoxUserPrefs: {
                  'dom.events.asyncClipboard.readText': true,
                  'dom.events.testing.asyncClipboard': true,
              },
          }
        : browserName === 'chromium' && !channel && process.env.E2E_CHROMIUM_PATH
          ? // Use an already installed Chromium instead of the one `npx playwright install` fetches.
            { executablePath: process.env.E2E_CHROMIUM_PATH }
          : {};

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
    // Any violation of the apps' Content-Security-Policy while the specs ran fails the run
    // (scripts/csp-check.ts; serve-client.mjs collects the browser's reports).
    globalTeardown: './scripts/csp-check.ts',
    use: {
        baseURL,
        acceptDownloads: true,
        // A local TLS proxy in front of the server (docs/performance.md, "Uploads") has a self-signed certificate.
        ignoreHTTPSErrors: process.env.E2E_IGNORE_HTTPS_ERRORS === '1',
        screenshot: 'only-on-failure',
        trace: 'off',
        browserName,
        ...(channel ? { channel } : {}),
        permissions,
        launchOptions,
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
