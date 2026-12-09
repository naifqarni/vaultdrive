import { type Locator, type Page, type Response, type TestInfo, expect } from '@playwright/test';

export interface ApiCall {
    method: string;
    path: string;
    status: number;
}

// Proton ids are long base64url strings; collapse them so calls group by endpoint.
const normalizePath = (pathname: string) =>
    pathname
        .replace(/^\/(internal-)?api/, '')
        .split('/')
        .map((segment) => (/^[A-Za-z0-9_\-=]{16,}$/.test(segment) || /^\d+$/.test(segment) ? '{id}' : segment))
        .join('/');

/** Records every API call a page makes, so the report can list what each flow exercised. */
export class ApiRecorder {
    private calls: ApiCall[] = [];

    watch(page: Page) {
        page.on('response', (response: Response) => {
            const url = new URL(response.url());
            if (!/^\/(internal-)?api(\/|$)/.test(url.pathname)) {
                return;
            }
            this.calls.push({
                method: response.request().method(),
                path: normalizePath(url.pathname),
                status: response.status(),
            });
        });
    }

    reset() {
        this.calls = [];
    }

    async attach(testInfo: TestInfo) {
        const unique = new Map<string, ApiCall & { count: number }>();
        for (const call of this.calls) {
            const key = `${call.method} ${call.path} ${call.status}`;
            const entry = unique.get(key);
            if (entry) {
                entry.count++;
            } else {
                unique.set(key, { ...call, count: 1 });
            }
        }
        await testInfo.attach('api-calls', {
            body: JSON.stringify([...unique.values()]),
            contentType: 'application/json',
        });
    }
}

export const row = (page: Page, name: string): Locator =>
    page.getByTestId('drive-explorer-row').filter({ hasText: name });

export const selectItem = async (page: Page, name: string) => {
    const item = row(page, name);
    await expect(item).toBeVisible();
    await item.click();
};

export const openFolder = async (page: Page, name: string) => {
    const item = row(page, name);
    await expect(item).toBeVisible();
    await item.dblclick();
    await expect(item).toBeHidden();
};

/** The client shows a welcome dialog to new accounts; it would cover the toolbar. */
export const dismissOnboarding = async (page: Page) => {
    const dismiss = page.getByTestId('drive-onboarding-dismiss');
    if (await dismiss.isVisible().catch(() => false)) {
        await dismiss.click();
    }
};

export const readDownload = async (page: Page, trigger: () => Promise<void>) => {
    const [download] = await Promise.all([page.waitForEvent('download'), trigger()]);
    const path = await download.path();
    return { name: download.suggestedFilename(), path };
};
