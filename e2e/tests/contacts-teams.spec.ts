/**
 * Contacts and teams (internal/server/org_contacts.go, contact_groups.go), through the real
 * Drive client: the members of the user's organization are listed in the Contacts panel and
 * found by the share dialog's people search; a contact group saved with "Share with members as
 * a team" shows up in a member's own Contacts panel and share dialog.
 *
 * Needs three accounts in one organization: E2E_USERNAME (the owner of the team),
 * E2E_TEAM_MEMBER (default bob) and E2E_TEAM_OTHER (default carol), all with E2E_PASSWORD.
 * Skipped unless E2E_TEAM_MEMBER is set. The member's test folder is deleted at the end; the
 * team ("Team <run>") is left in the owner's Contacts. Screenshots go to
 * test-results/contacts-teams/.
 */
import { type Page, expect, test } from '@playwright/test';

import { deleteForever, handleOnboarding, row, selectItem } from './helpers';

const owner = process.env.E2E_USERNAME || '';
const password = process.env.E2E_PASSWORD || '';
const member = process.env.E2E_TEAM_MEMBER || '';
const other = process.env.E2E_TEAM_OTHER || 'carol';
const team = `Team ${Date.now().toString(36)}`;
const shots = 'test-results/contacts-teams';

test.skip(!owner || !password || !member, 'set E2E_USERNAME, E2E_PASSWORD and E2E_TEAM_MEMBER');

const signIn = async (page: Page, name: string) => {
    handleOnboarding(page);
    await page.goto('/login');
    await page.locator('#username').fill(name);
    await page.locator('#password').fill(password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('button', { name: /^New/ }).first()).toBeVisible({ timeout: 60_000 });
};

const openContacts = async (page: Page) => {
    // The app bar's Contacts button (web/files-look), or Proton's drawer button without it.
    await page
        .getByRole('navigation', { name: 'Apps' })
        .getByRole('button', { name: 'Contacts', exact: true })
        .or(page.getByRole('button', { name: /Toggle Contacts app/ }))
        .filter({ visible: true })
        .first()
        .click();
    await expect(page.getByTestId('drawer-app-header').or(page.getByRole('tab', { name: /Contacts/ })).first()).toBeVisible();
};

const closeContacts = async (page: Page) => {
    // Escape only clears the drawer's search box; the drawer stays open over the toolbar.
    const drawer = page.locator('aside.drawer-app');
    const close = page.getByTestId('drawer-app-header:close').filter({ visible: true }).first();
    if (await close.isVisible()) {
        await close.click();
    } else {
        await page.getByRole('navigation', { name: 'Apps' }).getByRole('button', { name: 'Contacts', exact: true }).click();
    }
    await expect(drawer).toBeHidden();
};

test.describe.configure({ mode: 'serial' });

test('colleagues are contacts, and a team is made in the Contacts panel', async ({ page }) => {
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(e.message));
    await signIn(page, owner);
    await openContacts(page);
    await expect(page.getByText(`${member}@example.test`).or(page.getByText(/Bob Builder/)).first()).toBeVisible();
    await page.screenshot({ path: `${shots}/1-contacts.png` });

    await page.getByRole('tab', { name: /Groups/ }).click();
    await page.screenshot({ path: `${shots}/2-groups.png` });
    await page.getByTestId('groups:add-group').click();
    await page.locator('#contactGroupName').fill(team);
    await page.getByTestId('create-group:team').check({ force: true });
    await page.locator('#contactGroupEmail').fill(member);
    await page.getByText(`${member}@example.test>`).first().click();
    await page.screenshot({ path: `${shots}/3-new-team.png` });
    await page.getByTestId('create-group:save').click();
    await expect(page.getByText(team).first()).toBeVisible();
    await page.screenshot({ path: `${shots}/4-team-saved.png` });
    await expect(page.getByText('Unknown endpoint')).toHaveCount(0);
    expect(errors).toEqual([]);
});

test('the member sees the team and finds people when sharing', async ({ page }) => {
    await signIn(page, member);
    await openContacts(page);
    await page.getByRole('tab', { name: /Groups/ }).click();
    await expect(page.getByText(team).first()).toBeVisible();
    await page.screenshot({ path: `${shots}/5-member-groups.png` });
    await closeContacts(page);

    // The share dialog's people search: colleagues by name, and the team.
    const folder = `share-${Date.now().toString(36)}`;
    await page.getByTestId('toolbar-new-folder').click();
    await page.getByTestId('input-new-folder-name').fill(folder);
    await page.getByRole('button', { name: 'Create', exact: true }).click();
    await expect(row(page, folder)).toBeVisible();
    await selectItem(page, folder);
    await page.getByTestId('toolbar-share-link').click();
    const input = page.getByPlaceholder(/Add people/).first();
    await input.fill(other.slice(0, 3));
    await expect(page.getByText(`${other}@example.test`).first()).toBeVisible();
    await page.screenshot({ path: `${shots}/6-share-colleague.png` });
    await input.fill(team);
    const option = page.getByRole('button', { name: `${team} (1)` });
    await expect(option).toBeVisible();
    await page.screenshot({ path: `${shots}/7-share-team.png` });
    await option.click();
    // Choosing the team invites its members: each gets the share's key encrypted to their own.
    await page.getByRole('dialog').getByRole('button', { name: 'Share', exact: true }).click();
    await expect(page.getByText(`${owner}@example.test`).first()).toBeVisible({ timeout: 60_000 });
    await page.screenshot({ path: `${shots}/8-shared-with-team.png` });
    await expect(page.getByText('Unknown endpoint')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await deleteForever(page, [folder]);
});
