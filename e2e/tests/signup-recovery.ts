/**
 * Sign-up's recovery step (web/scripts/ledger-auth.mjs) in English and Arabic: it offers a phone
 * number only where text-message reset is on (signup-recovery-sms.spec.ts runs the server with
 * it on, signup-recovery.spec.ts with the defaults), and the email text names its real uses.
 * Shared by the two specs; each signs up two new accounts.
 */
import { type Browser, expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const port = Number(process.env.PORT || 4173);
const accountURL = process.env.E2E_ACCOUNT_URL || `http://account.vaultdrive.localhost:${port}`;
const ours: Record<string, string[]> = JSON.parse(readFileSync(join(here, '..', '..', 'web', 'locales', 'ar_SA.json'), 'utf8')).contexts['vd:Ledger'];

const say = (lang: 'en' | 'ar', msgid: string) => {
    if (lang === 'en') {
        return msgid;
    }
    const t = ours[msgid]?.[0];
    if (!t) {
        throw new Error(`no Arabic for ${msgid}`);
    }
    return t;
};

const signUpToRecovery = async (browser: Browser, lang: 'en' | 'ar', name: string) => {
    const context = await browser.newContext({ locale: lang === 'ar' ? 'ar-SA' : 'en-US' });
    const page = await context.newPage();
    const settings = page.waitForResponse((r) => r.url().includes('/core/v4/settings') && r.request().method() === 'GET', { timeout: 120_000 });
    const domains = page.waitForResponse((r) => r.url().includes('/domains/available'));
    await page.goto(`${accountURL}/drive/signup`);
    await domains;
    // The first choice on the form: a username on this server rather than an outside address
    // (web/scripts/minimal.mjs, section 7a, renames Proton's "Get a new encrypted email address").
    await page.getByRole('button', { name: /^(Sign up with a username instead|التسجيل باسم مستخدم بدلًا من ذلك)$/ }).click();
    await page.frameLocator('iframe[src*="Name=email"]').locator('#username').fill(name);
    const password = `e2e sign-up ${name}`;
    await page.locator('#password').fill(password);
    const confirm = page.locator('#password-confirm');
    if (await confirm.waitFor({ timeout: 3_000 }).then(() => true, () => false)) {
        await confirm.fill(password);
    }
    await page.getByRole('button', { name: /^(Start using FSS Drive now|Create account|إنشاء الحساب)$/ }).click();
    // Display name: keep the suggested one.
    await expect(page.locator('#displayName, input[name="displayName"]').first()).toBeVisible({ timeout: 60_000 });
    await page.locator('form:has(#displayName) button[type="submit"], form:has(input[name="displayName"]) button[type="submit"]').first().click();
    await settings;
    return { context, page };
};

export const defineSignupRecovery = (smsOn: boolean) => {
    test.describe.configure({ mode: 'serial' });
    const run = Date.now().toString(36);
    for (const lang of ['en', 'ar'] as const) {
        test(`recovery step, ${lang}, text-message reset ${smsOn ? 'on' : 'off'}`, async ({ browser }) => {
            test.setTimeout(240_000);
            const { context, page } = await signUpToRecovery(browser, lang, `e2erc${lang}${smsOn ? 's' : ''}${run}`);
            try {
                const title = smsOn ? 'Set up a recovery method' : 'Add a recovery email';
                await expect(page.getByRole('heading', { name: say(lang, title) })).toBeVisible({ timeout: 60_000 });
                await expect(page.locator('#recovery-email')).toBeVisible();
                await expect(page.locator('#recovery-phone')).toHaveCount(smsOn ? 1 : 0);
                const body = page.locator('main, body').first();
                await expect(body).toContainText(say(lang, "Add an email address outside this server. It's where your username goes if you forget it, and messages about your account's recovery."));
                await expect(body).toContainText(say(lang, 'Your recovery phrase, which you make after sign-up, is the way back that also keeps your files.'));
                const phoneLine = say(lang, "You can also add a phone number. Once it's verified, it can be allowed to reset a forgotten password the same way.");
                if (smsOn) {
                    await expect(body).toContainText(phoneLine);
                } else {
                    await expect(body).not.toContainText(phoneLine);
                }
                // Email reset is off in both runs.
                await expect(body).not.toContainText(say(lang, "Once it's verified, you can also let it reset a forgotten password, in Settings under Recovery."));
                if (lang === 'ar') {
                    await expect(page.locator('html')).toHaveAttribute('dir', 'rtl');
                }
                await page.screenshot({ path: test.info().outputPath(`recovery-${lang}-${smsOn ? 'sms' : 'default'}.png`), fullPage: true });

                // Skipping shows our warning.
                // "Maybe later": the form's last plain button, whatever the language.
                await page.locator('form:has(#recovery-email) button[type="button"]').last().click();
                const warning = page.getByRole('dialog');
                await expect(warning).toContainText(say(lang, "Without a recovery email, a forgotten username or a change to your account's recovery reaches no one outside this server. Continue without one?"));
            } finally {
                await context.close();
            }
        });
    }
};
