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

    /** The calls with this method whose path contains part. */
    find(method: string, part: string): ApiCall[] {
        return this.calls.filter((c) => c.method === method && c.path.includes(part));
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

/**
 * New accounts get a welcome dialog (several steps) over the file list. Playwright calls this
 * handler whenever the dialog shows up in front of an action, and it steps through to the end
 * without installing anything.
 */
export const handleOnboarding = async (page: Page, { keepNextcloudPrompt = false } = {}) => {
    // With a Nextcloud server configured, a new account is asked whether to move its files
    // (web/nextcloud): flows other than that one answer "Not now".
    if (!keepNextcloudPrompt) {
        const nextcloud = page.getByTestId('nextcloud-prompt');
        await page.addLocatorHandler(nextcloud, async () => {
            await nextcloud.getByRole('button', { name: 'Not now' }).click();
        });
    }
    const modal = page.getByTestId('drive-onboarding-v2');
    await page.addLocatorHandler(modal, async () => {
        for (let i = 0; i < 10 && (await modal.isVisible().catch(() => false)); i++) {
            const button = modal
                .getByRole('button', { name: /^(Get started|Next|Select theme|Skip|Install later|Continue|Done|Close|Maybe later|Not now)$/i })
                .last();
            if (await button.isVisible().catch(() => false)) {
                await button.click();
            } else {
                await page.keyboard.press('Escape');
            }
            await page.waitForTimeout(300);
        }
    });
};

/**
 * Permanently deletes the named items from the root of My files: moves each to the trash,
 * then deletes only those items from the trash (never "Empty trash", which would take the
 * account owner's own trashed files too). Names must match exactly.
 */
export const deleteForever = async (page: Page, names: string[]) => {
    const exact = (name: string) =>
        page.getByTestId('drive-explorer-row').filter({ has: page.getByText(name, { exact: true }) });
    // The list loads after navigation; wait until one of the items shows up (or give up:
    // none of them is there).
    const waitForAny = () =>
        names
            .map(exact)
            .reduce((a, b) => a.or(b))
            .first()
            .waitFor({ timeout: 15_000 })
            .catch(() => {});

    // Close whatever a failed flow left open (a modal blocks the navigation).
    for (let i = 0; i < 5 && (await page.getByRole('dialog').count()); i++) {
        await page.keyboard.press('Escape');
        await page.waitForTimeout(300);
    }
    await page.goto('/');
    await waitForAny();
    for (const name of names) {
        const item = exact(name);
        if (!(await item.count())) {
            continue;
        }
        await item.first().click();
        await page.getByTestId('toolbar-trash').click();
        await expect(item).toHaveCount(0);
    }

    await page.goto('/trash');
    await waitForAny();
    for (const name of names) {
        const item = exact(name);
        if (!(await item.count())) {
            continue;
        }
        await item.first().click();
        await page.getByTestId('toolbar-delete').click();
        await page.getByRole('dialog').getByRole('button', { name: 'Delete permanently', exact: true }).click();
        await expect(item).toHaveCount(0);
    }
};

export const readDownload = async (page: Page, trigger: () => Promise<void>) => {
    const [download] = await Promise.all([page.waitForEvent('download'), trigger()]);
    const path = await download.path();
    return { name: download.suggestedFilename(), path };
};
