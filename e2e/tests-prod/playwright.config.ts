import { defineConfig } from '@playwright/test';

export default defineConfig({
    testDir: '.',
    workers: 1,
    retries: 0,
    timeout: 240_000,
    expect: { timeout: 30_000 },
    reporter: [['list']],
    use: { launchOptions: process.env.E2E_CHROMIUM_PATH ? { executablePath: process.env.E2E_CHROMIUM_PATH } : {}, ignoreHTTPSErrors: true, screenshot: 'only-on-failure', acceptDownloads: true, permissions: ['clipboard-read', 'clipboard-write'] },
});
