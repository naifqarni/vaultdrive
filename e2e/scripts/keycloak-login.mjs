// Signs in on Keycloak's login page in a headless browser and prints the address the browser
// ends up at. Used by TestKeycloakSignIn (VAULTDRIVE_TEST_KEYCLOAK_BROWSER).
//   node keycloak-login.mjs <start URL> <user> <password> [screenshot.png]
import { chromium } from 'playwright';

const [start, user, password, shot] = process.argv.slice(2);
// E2E_CHROMIUM_PATH names another Chromium binary than the one this Playwright installed.
const browser = await chromium.launch({ executablePath: process.env.E2E_CHROMIUM_PATH || undefined });
try {
    const page = await browser.newPage();
    await page.goto(start);
    await page.fill('#username', user);
    await page.fill('#password', password);
    if (shot) {
        await page.screenshot({ path: shot });
    }
    await Promise.all([page.waitForURL(/\/sso\/login#/, { timeout: 20000 }), page.click('#kc-login')]);
    console.log(page.url());
} finally {
    await browser.close();
}
