import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

// @ts-ignore: plain ESM script
import { keptMailPages, patchSource } from '../../scripts/account-settings.mjs';

// The redirect as Proton's Account app has it at the pinned WebClients commit.
const upstream = `    // Redirect away from an app the user can't access, to the first one they can
    if (
        // The list is empty while it's loading, before the API first answers
        availableApps.length &&
        !availableApps.includes(app) &&
        appFromPathname /* wait for app in pathname to ensure replacement works */
    ) {`;

// Evaluates the patched condition for one page, the way MainContainer does.
const redirects = (pathname: string, app: string, availableApps = ['proton-drive', 'proton-calendar', 'proton-docs']) => {
    const patched = patchSource(upstream);
    assert.ok(patched);
    const cond = patched.slice(patched.indexOf('if (') + 4, patched.indexOf(') {'));
    const APPS = { PROTONMAIL: 'proton-mail' };
    const location = { pathname };
    // eslint-disable-next-line no-new-func
    return Boolean(new Function('availableApps', 'app', 'APPS', 'location', 'appFromPathname', `return (${cond});`)(availableApps, app, APPS, location, app));
};

test('account-wide Mail pages stay reachable', () => {
    for (const page of keptMailPages) {
        assert.equal(redirects(`/u/0/mail/${page}`, 'proton-mail'), false, page);
        assert.equal(redirects(`/u/1/mail/${page}/`, 'proton-mail'), false, page);
    }
});

test('other Mail pages and other apps still redirect', () => {
    assert.equal(redirects('/u/0/mail/filters', 'proton-mail'), true, 'filters');
    assert.equal(redirects('/u/0/mail/encryption-keys-extra', 'proton-mail'), true, 'extra');
    assert.equal(redirects('/u/0/pass/encryption-keys', 'proton-pass'), true, 'pass');
    assert.equal(redirects('/u/0/drive/general', 'proton-drive'), false);
});

test('patching twice changes nothing, and a moved upstream is reported', () => {
    const once = patchSource(upstream);
    assert.equal(patchSource(once), once);
    assert.equal(patchSource('something else'), null);
});

test('the pinned client still has the redirect this patch targets', { skip: !process.env.WEBCLIENTS_SRC }, () => {
    const text = readFileSync(`${process.env.WEBCLIENTS_SRC}/applications/account/src/app/private-app/MainContainer.tsx`, 'utf8');
    assert.ok(patchSource(text));
});
