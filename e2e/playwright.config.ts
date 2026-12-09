import { defineConfig } from '@playwright/test';

const port = Number(process.env.PORT || 4173);
const baseURL = process.env.E2E_BASE_URL || `http://127.0.0.1:${port}`;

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
        screenshot: 'only-on-failure',
        trace: 'off',
        permissions: ['clipboard-read', 'clipboard-write'],
        // Use an already installed Chromium instead of the one `npx playwright install` fetches.
        launchOptions: process.env.E2E_CHROMIUM_PATH ? { executablePath: process.env.E2E_CHROMIUM_PATH } : {},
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
