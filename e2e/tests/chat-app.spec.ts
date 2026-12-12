/**
 * Conversations as its own app (docs/chat.md): Drive keeps no chat page, only a link out and the
 * connector chat loads in a hidden frame (web/chat/ChatConnect.tsx), driven here by chat's own
 * connector script (deploy/chat/element/vaultdrive/vaultdrive-bridge.js) on a stand-in chat page.
 *
 *   - Drive's app bar links to the chat app (a new tab), and Drive's old /chat page sends people
 *     there; Drive frames no chat.
 *   - From the configured chat origin, the connector signs the person in (a chat token) and keeps
 *     and returns their chat recovery key, encrypted to their account's key and checked when read.
 *   - From any other origin it says nothing.
 *
 * The server runs with VAULTDRIVE_CHAT_URL=$E2E_CHAT_ORIGIN and a chat secret (ci-run.sh,
 * scenario chat-app). The stand-in chat pages are served here on two other ports of the same
 * host as Drive: one the configured chat origin, one not. Same host, so same site, as
 * chat.<domain> and drive.<domain> are. (A real server, not a Playwright route: Chromium's local
 * network checks keep a routed page from framing a loopback address.)
 */
import { readFileSync } from 'node:fs';
import { type Server, createServer } from 'node:http';

import { type BrowserContext, type Page, expect, test } from '@playwright/test';

import { handleOnboarding } from './helpers';

const username = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const chatOrigin = process.env.E2E_CHAT_ORIGIN || '';
const otherOrigin = process.env.E2E_OTHER_ORIGIN || '';

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
let drive = '';

const bridge = () =>
    readFileSync(new URL('../../deploy/chat/element/vaultdrive/vaultdrive-bridge.js', import.meta.url), 'utf8').replaceAll(
        '@DRIVE_URL@',
        drive
    );

const signin = () =>
    readFileSync(new URL('../../deploy/chat/element/vaultdrive/vaultdrive-signin.js', import.meta.url), 'utf8').replaceAll(
        '@CHAT_SSO@',
        'off'
    );

/** The stand-in chat page; at /signin also chat's sign-in script (which takes the page over). */
const chatPage = (withSignin: boolean) => `<!doctype html><html><head><script>${bridge()}</script>${
    withSignin ? `<script>${signin()}</script>` : ''
}<script>
    window.ask = (msg, type) => new Promise((resolve) => {
        let done = false;
        window.vdDrive.listen((m) => { if (!done && m.type === type) { done = true; resolve(m); } });
        window.vdDrive.send(msg);
        setTimeout(() => !done && resolve({ timeout: true }), 30000);
    });
</script></head><body>chat</body></html>`;

const servers: Server[] = [];
const serveChatPage = async (origin: string) => {
    const { hostname, port } = new URL(origin);
    const server = createServer((req, res) => {
        res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
        res.end(chatPage((req.url || '').startsWith('/signin')));
    });
    await new Promise<void>((resolve) => server.listen(Number(port), hostname, resolve));
    servers.push(server);
};

test.beforeAll(async ({ browser, baseURL }) => {
    drive = new URL(baseURL || 'http://127.0.0.1:4173').origin;
    context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    page = await context.newPage();
    await handleOnboarding(page, { dashboard: true });
    for (const origin of [chatOrigin, otherOrigin]) {
        if (origin) {
            await serveChatPage(origin);
        }
    }
});

test.afterAll(async () => {
    await context?.close();
    servers.forEach((s) => s.close());
});

test('chat app: Drive links to it and frames no chat', async () => {
    test.skip(!username || !password || !chatOrigin, 'Set E2E_USERNAME, E2E_PASSWORD and E2E_CHAT_ORIGIN.');
    await page.goto('/login');
    await page.locator('#username').fill(username);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page).toHaveURL(/\/dashboard$/, { timeout: 60_000 });
    const link = page.getByRole('navigation', { name: 'Apps' }).getByTestId('vd-chat-app-link');
    await expect(link).toHaveAttribute('href', `${chatOrigin}/`);
    await expect(link).toHaveAttribute('target', '_blank');
    await expect(link).toHaveAttribute('rel', /noopener/);
    expect(await page.locator(`iframe[src^="${chatOrigin}"]`).count()).toBe(0);

    // The old Chat page inside Drive sends people on to the chat app, room and all.
    await page.goto('/chat#/room/!abc:chat.test');
    await expect(page).toHaveURL(`${chatOrigin}/#/room/!abc:chat.test`, { timeout: 60_000 });
});

test('chat app: the connector signs in and keeps the recovery key for the chat origin', async () => {
    test.skip(!username || !password || !chatOrigin, 'Set E2E_USERNAME, E2E_PASSWORD and E2E_CHAT_ORIGIN.');
    const chat = await context.newPage();
    await chat.goto(`${chatOrigin}/`);
    expect(await chat.evaluate(() => (window as any).vdDrive.ready)).toBe(true);

    const session = await chat.evaluate(() => (window as any).ask({ type: 'vd-chat-session-request' }, 'vd-chat-session'));
    expect(session.error).toBeUndefined();
    expect(session.localpart).toBe(username.toLowerCase());
    expect(String(session.token).split('.')).toHaveLength(3);

    // A fresh account keeps no key; the first one offered is kept and comes back as it was.
    const first = await chat.evaluate(() => (window as any).ask({ type: 'vd-chat-ready' }, 'vd-chat-key'));
    const key = 'AQIDBAUGBwgJCgsMDQ4PEA==';
    if (first.none) {
        const stored = await chat.evaluate(
            (k) => (window as any).ask({ type: 'vd-chat-store', keyId: 'e2e-key', key: k }, 'vd-chat-stored'),
            key
        );
        expect(stored).toMatchObject({ keyId: 'e2e-key', ok: true });
    }
    const again = await chat.evaluate(() => (window as any).ask({ type: 'vd-chat-ready' }, 'vd-chat-key'));
    expect(again).toMatchObject({ keyId: 'e2e-key', key });
    // While a key is kept, another one is not taken.
    const second = await chat.evaluate(() =>
        (window as any).ask({ type: 'vd-chat-store', keyId: 'other', key: 'AA==' }, 'vd-chat-stored')
    );
    expect(second).toMatchObject({ keyId: 'other', ok: false });
    await chat.close();
});

test('chat app: the connector says nothing to another origin', async () => {
    test.skip(!username || !password || !otherOrigin, 'Set E2E_USERNAME, E2E_PASSWORD and E2E_OTHER_ORIGIN.');
    const other = await context.newPage();
    await other.goto(`${otherOrigin}/`);
    // The connector is up and signed in, but answers only the configured chat origin.
    expect(await other.evaluate(() => (window as any).vdDrive.ready)).toBe(false);
    const session = await other.evaluate(() => (window as any).ask({ type: 'vd-chat-session-request' }, 'vd-chat-session'));
    expect(session).toEqual({ timeout: true });
    await other.close();
});

test('chat app: signed out, chat offers Sign in, and goes on by itself once signed in', async ({ browser }) => {
    test.skip(!username || !password || !chatOrigin, 'Set E2E_USERNAME, E2E_PASSWORD and E2E_CHAT_ORIGIN.');
    const fresh = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    try {
        const chat = await fresh.newPage();
        await chat.goto(`${chatOrigin}/signin`, { waitUntil: 'commit' });
        const signIn = chat.getByRole('link', { name: 'Sign in' });
        await expect(signIn).toBeVisible({ timeout: 15_000 }); // well before the connector's 25 s wait
        await expect(signIn).toHaveAttribute('href', `${drive}/chat-connect`);
        await expect(signIn).toHaveAttribute('target', '_blank');
        // The account's sign-in, in its own tab (followed as a plain link: Chromium does not
        // paint a page whose load was stopped, so Playwright never finds the link stable).
        const account = await fresh.newPage();
        await account.goto((await signIn.getAttribute('href')) || '');
        await account.locator('#username').fill(username);
        await account.locator('#password').fill(password);
        await account.getByRole('button', { name: 'Sign in' }).click();
        await expect(account).not.toHaveURL(/\/login/, { timeout: 60_000 });
        // The chat tab finds the person signed in and starts signing in to chat (here there is no
        // chat server to trade the token with, so it stops at that step's message).
        await expect(chat.getByRole('heading', { name: 'Opening Conversations' })).toBeVisible({ timeout: 60_000 });
        await expect(chat.getByText(/could not sign you in with your account/)).toBeVisible({ timeout: 60_000 });
        await expect(chat.getByText(/did not answer/)).toBeHidden();
    } finally {
        await fresh.close();
    }
});
