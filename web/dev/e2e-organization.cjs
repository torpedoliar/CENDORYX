#!/usr/bin/env node
// End-to-end proof of organization and admin management (pilot plan Task 6). The owner adds
// a second site, a group under it and a helpdesk admin on the Organization page; without
// SMTP the invitation link is shown once; the new admin opens it, chooses a password and
// signs in with the helpdesk role (and cannot manage admins); the server refuses deleting a
// site devices still use and demoting the last owner; deactivating the helpdesk admin ends
// their session; the empty group and site are deleted again.
//
//   node dev/e2e-organization.cjs
//
// Prerequisites: an authenticated API on 18781 (CENDORYX_API) with
// CENDORYX_ALLOWED_ORIGINS=http://localhost:5173, the dev seed (owner@sinarlogam.example is
// the only owner, no SMTP configured), `pnpm dev` on 5173.
const { chromium } = require('playwright-core');
const dashboard = process.env.CENDORYX_DASHBOARD || 'http://localhost:5173';
const api = process.env.CENDORYX_API || 'http://localhost:18781';
const ownerEmail = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const ownerPassword = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const tag = Date.now().toString(36);
const siteName = `Site E2E ${tag}`;
const groupName = `Grup E2E ${tag}`;
const helpEmail = `helpdesk-${tag}@sinarlogam.example`;
const helpPassword = `helpdesk-pass-${tag}`;
let failures = 0;
const check = (label, actual, expected) => {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
};

async function signIn(page, email, password) {
  await page.goto(`${dashboard}/?api=${api}#/organization`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('heading', { name: 'Organization' }).waitFor({ timeout: 20000 });
}

const call = (page, method, path, body) => page.evaluate(async ({ base, method, path, body }) => {
  const headers = { Accept: 'application/json' };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await fetch(base + path, { method, credentials: 'include', headers, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await res.text();
  let json = null;
  try { json = text ? JSON.parse(text) : null } catch { /* not json */ }
  return { status: res.status, json };
}, { base: api, method, path, body });

(async () => {
  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const owner = await browser.newContext({ viewport: { width: 1440, height: 1200 } });
  await owner.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const page = await owner.newPage();
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('dialog', (d) => d.accept());
  let helpPage = null;
  try {
    await signIn(page, ownerEmail, ownerPassword);

    // --- site and group -----------------------------------------------------------------------
    await page.getByLabel('New site name').fill(siteName);
    await page.getByLabel('Time zone').fill('Asia/Makassar');
    await page.getByRole('button', { name: 'Add site' }).click();
    await page.getByText(siteName, { exact: true }).first().waitFor({ timeout: 15000 });
    const sites = await call(page, 'GET', '/v1/sites?page_size=100');
    const site = (sites.json.sites || []).find((s) => s.name === siteName);
    check('the site exists on the server with its zone', site && site.time_zone, 'Asia/Makassar');

    await page.getByLabel('New group name').fill(groupName);
    await page.getByLabel('Site of the new group').selectOption(site.id);
    await page.getByLabel('Device mode of the new group').selectOption('shared_login');
    await page.getByRole('button', { name: 'Add group' }).click();
    await page.getByText(groupName, { exact: true }).first().waitFor({ timeout: 15000 });
    const groups = await call(page, 'GET', `/v1/groups?page_size=100&site_id=${site.id}`);
    const group = (groups.json.groups || []).find((g) => g.name === groupName);
    check('the group exists under the new site', group && group.device_mode, 'shared_login');
    const policies = await call(page, 'GET', '/v1/policies?page_size=100');
    check('the group came with its policy', (policies.json.policies || []).some((p) => p.group_id === group.id), true);

    // --- refusals -----------------------------------------------------------------------------
    const cikarang = (sites.json.sites || []).find((s) => s.name === 'Cikarang Plant');
    const delInUse = await call(page, 'DELETE', `/v1/sites/${cikarang.id}`);
    check('a site with devices cannot be deleted', delInUse.status, 409);
    const me = await call(page, 'GET', '/v1/auth/me');
    await page.getByLabel(`Role of ${ownerEmail}`).selectOption('admin');
    await page.getByRole('alert').filter({ hasText: 'last active owner' }).waitFor({ timeout: 15000 });
    check('the last owner cannot be demoted (UI message)', true, true);
    const still = await call(page, 'GET', '/v1/auth/me');
    check('the owner is still owner', still.json.admin.role, me.json.admin.role);

    // --- invite a helpdesk admin; the link is shown once ---------------------------------------
    await page.getByLabel('Name', { exact: true }).fill('Helpdesk E2E');
    await page.getByLabel('Email', { exact: true }).fill(helpEmail);
    await page.getByLabel('Role', { exact: true }).selectOption('helpdesk');
    await page.getByRole('button', { name: 'Invite administrator' }).click();
    const link = (await page.getByTestId('reset-link').innerText({ timeout: 15000 })).trim();
    check('the one-time link is shown (no SMTP)', link.includes('/#/reset-password?token='), true);
    const token = link.split('token=')[1];

    // --- the new admin sets a password and signs in ------------------------------------------------
    const helpCtx = await browser.newContext({ viewport: { width: 1280, height: 900 } });
    await helpCtx.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    helpPage = await helpCtx.newPage();
    helpPage.on('pageerror', (e) => pageErrors.push(String(e)));
    await helpPage.goto(`${dashboard}/?api=${api}#/reset-password?token=${token}`, { waitUntil: 'domcontentloaded' });
    await helpPage.getByLabel('New password', { exact: true }).fill(helpPassword);
    await helpPage.getByLabel('Repeat the new password').fill(helpPassword);
    await helpPage.getByRole('button', { name: 'Set password' }).click();
    await helpPage.getByText(`The password for ${helpEmail} is set`, { exact: false }).waitFor({ timeout: 15000 });
    check('the password was set from the link', true, true);
    const reuse = await helpPage.evaluate(async ({ base, token }) => (await fetch(base + '/v1/auth/password-reset', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token, password: 'another-password-123' }),
    })).status, { base: api, token });
    check('the link works only once', reuse, 403);
    await helpPage.getByRole('button', { name: 'Go to sign-in' }).click();
    await helpPage.locator('input[autocomplete="current-password"]').fill(helpPassword);
    await helpPage.getByRole('button', { name: 'Continue' }).click();
    await helpPage.waitForTimeout(1500);
    const helpMe = await call(helpPage, 'GET', '/v1/auth/me');
    check('the new admin signs in as helpdesk', helpMe.json && helpMe.json.admin.role, 'helpdesk');
    check('helpdesk cannot list admins', (await call(helpPage, 'GET', '/v1/admins')).status, 403);
    check('helpdesk cannot create a site', (await call(helpPage, 'POST', '/v1/sites', { name: 'x', time_zone: 'Asia/Jakarta' })).status, 403);

    // --- deactivating ends the session -------------------------------------------------------------
    const row = page.getByTestId('admin-' + helpEmail);
    await row.getByRole('button', { name: 'Deactivate' }).click();
    await row.getByText('Inactive').waitFor({ timeout: 15000 });
    check('a deactivated admin is signed out', (await call(helpPage, 'GET', '/v1/auth/me')).status, 401);

    // --- the empty group and site are deleted ------------------------------------------------------
    await page.getByRole('button', { name: `Delete group ${groupName}` }).click();
    await page.getByTestId('confirm-dialog-proceed').click();
    await page.getByText(`${groupName} deleted`, { exact: false }).first().waitFor({ timeout: 15000 });
    await page.getByRole('button', { name: `Delete site ${siteName}` }).click();
    await page.getByTestId('confirm-dialog-proceed').click();
    await page.getByText(`${siteName} deleted`, { exact: false }).first().waitFor({ timeout: 15000 });
    const after = await call(page, 'GET', '/v1/sites?page_size=100');
    check('the e2e site is gone', (after.json.sites || []).some((s) => s.name === siteName), false);
    const audit = await call(page, 'GET', '/v1/audit-events?page_size=50');
    const actions = new Set((audit.json.events || []).map((e) => e.action));
    check('the changes are audited', ['site.create', 'group.create', 'admin.create', 'admin.password_reset_link', 'admin.update', 'group.delete', 'site.delete'].every((a) => actions.has(a)), true);
  } catch (e) {
    console.error('aborted: ' + (e && e.message ? e.message : e));
    if (process.env.CENDORYX_E2E_SHOT) await page.screenshot({ path: process.env.CENDORYX_E2E_SHOT, fullPage: true }).catch(() => {});
    failures++;
  } finally {
    check('no page errors', pageErrors.length, 0);
    await browser.close();
    console.log(`failures: ${failures}`);
    process.exit(failures ? 1 : 0);
  }
})();
