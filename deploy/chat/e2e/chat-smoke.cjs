// vaultdrive Chat smoke test: two people sign in through Keycloak, find the
// workspace and #general, talk in #general and in a direct message, and every
// message is end-to-end encrypted on the server.
//
//   CHAT_URL=https://chat.ranlab.dev \
//   CHAT_USER_A=alice:password CHAT_USER_B=bob:password \
//   CHAT_ADMIN_TOKEN=... CHAT_ADMIN_URL=http://synapse:8008  # optional: checks the stored events
//   node deploy/chat/e2e/chat-smoke.cjs [screenshot dir]
//
// Exits non-zero on the first failure. Screenshots go to the given directory.
const { chromium } = require('playwright');
const path = require('path');
const fs = require('fs');

const base = (process.env.CHAT_URL || 'http://localhost:8080').replace(/\/$/, '');
const [userA, passA] = (process.env.CHAT_USER_A || 'alice:pw-alice').split(/:(.*)/);
const [userB, passB] = (process.env.CHAT_USER_B || 'bob:pw-bob').split(/:(.*)/);
// The admin API is not behind the public host; point CHAT_ADMIN_URL at Synapse itself.
const adminBase = (process.env.CHAT_ADMIN_URL || base).replace(/\/$/, '');
const shots = process.argv[2] || 'chat-shots';
fs.mkdirSync(shots, { recursive: true });
const stamp = Date.now().toString(36);

function step(msg) { console.log(`- ${msg}`); }

async function signIn(browser, user, pass) {
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const page = await ctx.newPage();
    await page.goto(base + '/');
    // Element sends people straight to Keycloak (sso_redirect_options.immediate).
    await page.waitForSelector('#username', { timeout: 60000 });
    await page.fill('#username', user);
    await page.fill('#password', pass);
    await page.click('#kc-login');
    await page.waitForURL((u) => u.toString().startsWith(base), { timeout: 60000 });
    // A person who already used chat on another browser is asked to verify this
    // one. Until Drive hands over the recovery key (phase 3) the test skips it.
    const panel = page.locator('.mx_SpacePanel');
    const verify = page.getByText('Confirm your digital identity');
    await panel.or(verify).first().waitFor({ timeout: 60000 });
    if (await verify.isVisible().catch(() => false)) {
        await page.getByRole('button', { name: 'Skip verification for now' }).click();
        const sure = page.getByRole('button', { name: /I'll verify later|Skip|Confirm/ }).first();
        if (await sure.isVisible({ timeout: 3000 }).catch(() => false)) await sure.click();
        step(`${user}: skipped verifying this browser`);
    }
    await panel.waitFor({ timeout: 60000 });
    await dismiss(page);
    return page;
}

// Element's first-run prompts (recovery key, notifications, analytics).
async function dismiss(page) {
    for (let i = 0; i < 4; i++) {
        await page.waitForTimeout(1500);
        let clicked = false;
        for (const name of ['Not now', 'Dismiss', 'Later', 'Ok', 'OK', 'Got it', 'Skip', 'No']) {
            const b = page.getByRole('button', { name, exact: true });
            if (await b.first().isVisible().catch(() => false)) {
                await b.first().click();
                clicked = true;
            }
        }
        if (!clicked) break;
    }
}

async function openRoom(page, name) {
    const item = page.locator('[role=option], .mx_RoomListItemView, .mx_RoomTile').filter({ hasText: name }).first();
    await item.waitFor({ timeout: 60000 });
    await item.click();
    await page.waitForSelector('.mx_BasicMessageComposer_input, [contenteditable=true]', { timeout: 30000 });
}

async function send(page, text) {
    const box = page.locator('.mx_BasicMessageComposer_input').first();
    await box.click();
    await box.fill(text);
    await page.keyboard.press('Enter');
}

async function expectText(page, text, what) {
    await page.locator('.mx_EventTile_body', { hasText: text }).first().waitFor({ timeout: 60000 });
    step(`${what}: "${text}" shown`);
}

async function adminCheckEncrypted(roomAliasOrId, text) {
    const token = process.env.CHAT_ADMIN_TOKEN;
    if (!token) return;
    let id = roomAliasOrId;
    if (id.startsWith('#')) {
        const r = await fetch(`${adminBase}/_matrix/client/v3/directory/room/${encodeURIComponent(id)}`, { headers: { Authorization: `Bearer ${token}` } });
        id = (await r.json()).room_id;
    }
    const r = await fetch(`${adminBase}/_synapse/admin/v1/rooms/${encodeURIComponent(id)}/messages?dir=b&limit=50`, { headers: { Authorization: `Bearer ${token}` } });
    const body = await r.json();
    const events = body.chunk || [];
    const plain = events.filter((e) => e.type === 'm.room.message');
    const enc = events.filter((e) => e.type === 'm.room.encrypted');
    if (plain.length) throw new Error(`room ${id}: ${plain.length} unencrypted messages on the server`);
    if (!enc.length) throw new Error(`room ${id}: no encrypted messages found`);
    if (JSON.stringify(events).includes(text)) throw new Error(`room ${id}: message text visible on the server`);
    step(`server holds only ciphertext in ${roomAliasOrId} (${enc.length} encrypted events)`);
}

(async () => {
    const browser = await chromium.launch();
    try {
        const a = await signIn(browser, userA, passA);
        step(`${userA} signed in through Keycloak`);
        const b = await signIn(browser, userB, passB);
        step(`${userB} signed in through Keycloak`);

        // The workspace space is in the space bar and #general is in the list.
        await a.locator('.mx_SpacePanel [aria-label="vaultdrive"], .mx_SpacePanel [title="vaultdrive"]').first().waitFor({ timeout: 30000 });
        step('workspace space "vaultdrive" is in the space bar');
        await a.screenshot({ path: path.join(shots, '1-home.png') });

        await openRoom(a, 'general');
        const msgA = `hello general ${stamp}`;
        await send(a, msgA);
        await expectText(a, msgA, `${userA} in #general`);
        await openRoom(b, 'general');
        await expectText(b, msgA, `${userB} in #general`);
        await b.screenshot({ path: path.join(shots, '2-general.png') });
        await adminCheckEncrypted(`#general:${new URL(base).hostname === 'localhost' ? 'localhost' : new URL(base).hostname}`, msgA);

        // Direct message from A to B.
        await a.getByRole('button', { name: 'New', exact: true }).first().click();
        await a.getByRole('menuitem', { name: 'Start chat' }).click();
        const input = a.locator('.mx_InviteDialog_editor input, input[type=text]').first();
        await input.waitFor({ timeout: 20000 });
        await input.fill(userB);
        await a.locator('[role=dialog]').getByText(new RegExp(`^@${userB}:`)).first().click({ timeout: 30000 });
        await a.getByRole('button', { name: 'Go' }).click();
        await a.waitForSelector('.mx_BasicMessageComposer_input', { timeout: 30000 });
        const msgDM = `hi ${userB}, direct ${stamp}`;
        await send(a, msgDM);
        await expectText(a, msgDM, `${userA} in the DM`);
        await a.screenshot({ path: path.join(shots, '3-dm-sender.png') });

        // B opens the invite (the room A is in) and accepts it.
        const dmId = decodeURIComponent((a.url().match(/#\/room\/([^/?]+)/) || [])[1] || '');
        if (!dmId) throw new Error(`no room in ${a.url()}`);
        await b.goto(`${base}/#/room/${encodeURIComponent(dmId)}`);
        const accept = b.getByRole('button', { name: /Accept|Start chatting/ }).first();
        await accept.waitFor({ timeout: 30000 });
        await accept.click();
        await expectText(b, msgDM, `${userB} in the DM`);
        await b.screenshot({ path: path.join(shots, '4-dm-recipient.png') });
        await adminCheckEncrypted(dmId, msgDM);

        console.log('chat smoke test passed');
    } catch (e) {
        for (const [i, ctx] of browser.contexts().entries()) {
            for (const p of ctx.pages()) await p.screenshot({ path: path.join(shots, `fail-${i}.png`) }).catch(() => {});
        }
        console.error('FAILED:', e.message);
        process.exitCode = 1;
    } finally {
        await browser.close();
    }
})();
