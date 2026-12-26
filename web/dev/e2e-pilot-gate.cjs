const assert = require('node:assert/strict');
const fs = require('node:fs');
const { chromium } = require('playwright-core');
const dashboard = process.env.CENDORYX_PILOT_TEST_URL || 'http://127.0.0.1:18931';

const PHONE = '00000000-0000-4000-8000-000000000001';
const RELEASED = '00000000-0000-4000-8000-0000000000ee';

(async () => {
  const browser = await chromium.launch({ channel: 'chrome' });
  try {
    const page = await browser.newPage();
    await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
    await page.route('**/v1/**', async (route) => {
      const url = new URL(route.request().url());
      if (url.pathname === '/v1/auth/me') {
        return route.fulfill({ json: { admin: { id: 'fixture-admin', tenant_id: 'fixture-tenant', role: 'owner', email: 'fixture@example.invalid', display_name: 'Fixture' } } });
      }
      if (url.pathname === '/v1/reports/pilot/resets/review') {
        resetStatus = 'pass';
        return route.fulfill({ status: 204 });
      }
      if (url.pathname === '/v1/reports/pilot/resets') return route.fulfill({ json: incidents });
      if (url.pathname.startsWith('/v1/reports/pilot/resets/') && route.request().method() === 'PUT') {
        const item = { id: url.pathname.split('/').at(-1), ...route.request().postDataJSON() };
        incidents = [item];
        resetStatus = 'pending';
        return route.fulfill({ json: item });
      }
      if (url.pathname === '/v1/devices') {
        if (url.searchParams.get('page_size') === '50') deviceRequests++; // the picker's page size
        return route.fulfill({ json: { next_page_token: '', devices: [
          { id: PHONE, name: 'HP Gudang 3', serial_number: 'TC52-003', platform: 'android' },
          { id: '00000000-0000-4000-8000-000000000002', name: 'PC Kantor', platform: 'windows' },
        ] } });
      }
      if (url.pathname === '/v1/reports/usage') return route.fulfill({ json: { time_zone: 'UTC', days: [{ date: usageDay, sessions: -5, total_seconds: 120, avg_seconds: 60 }] } });
      if (url.pathname !== '/v1/reports/pilot') return route.fulfill({ status: 404 });
      const from = url.searchParams.get('from');
      const to = url.searchParams.get('to');
      if (from === holdFrom) {
        markHeld();
        await released;
      }
      if (remote === -1) return route.fulfill({ status: 500 });
      return route.fulfill({ json: {
        from, to, time_zone: zone, active_devices: 10, online_devices: 10, online_pct: 100,
        command_samples: 10, command_p95_seconds: 1, checkin_samples: 10,
        checkin_avg_seconds: 1, checkin_p95_seconds: 1, manual_resets: 0,
        manual_reset_status: resetStatus, remote_total: remote == null ? 0 : 1000,
        remote_connected: remote == null ? 0 : Math.round(remote * 10), remote_success_pct: remote,
      } });
    });
    let holdFrom;
    let zone;
    let deviceRequests = 0;
    let usageDay = '2026-11-25';
    let release;
    let markHeld;
    const held = new Promise((resolve) => { markHeld = resolve; });
    const released = new Promise((resolve) => { release = resolve; });
    let remote;
    let resetStatus = 'pass';
    let incidents = [];
    for (const rate of [null, 89.9, 90]) {
      remote = rate;
      await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}&case=${rate}#/reports`);
      const checklist = page.getByTestId('pilot-gate-checklist');
      await checklist.locator('input[type=checkbox]').check();
      assert.equal((await checklist.locator('h3').first().locator('..').innerText()).split('\n').at(-1), rate === 90 ? 'Pass' : 'Pending data', `remote rate: ${rate}`);
    }
    resetStatus = 'pending';
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}&case=review#/reports`);
    const checklist = page.getByTestId('pilot-gate-checklist');
    await checklist.locator('input[type=checkbox]').check();
    assert.equal(await page.getByTestId('pilot-gate-status').innerText(), 'Pending data');
    const incidentPanel = page.getByTestId('pilot-reset-incidents');
    await incidentPanel.locator('[name=occurred_at]').fill('2026-11-25T12:00');
    await incidentPanel.locator('[name=classification]').selectOption('not_agent_bug');
    // The phone is picked from a list that loads only when opened, not typed as a UUID.
    assert.equal(deviceRequests, 0, 'phones fetched before the picker was used');
    await incidentPanel.getByRole('button', { name: 'Save record' }).click();
    await incidentPanel.getByRole('alert').filter({ hasText: 'Pick the phone' }).waitFor();
    assert.equal(incidents.length, 0, 'saved without a phone');
    await incidentPanel.getByRole('searchbox').focus();
    const phone = incidentPanel.getByRole('listbox', { name: 'Phone' });
    await phone.locator('option', { hasText: 'HP Gudang 3' }).waitFor({ state: 'attached' });
    assert.equal(await phone.locator('option', { hasText: 'PC Kantor' }).count(), 0);
    await phone.selectOption(PHONE);
    await incidentPanel.getByRole('button', { name: 'Save record' }).click();
    await incidentPanel.getByText('Not a Cendoryx fault', { exact: false }).first().waitFor();
    assert.equal(incidents.length, 1);
    assert.equal(incidents[0].device_id, PHONE);
    // Editing a record of a phone that is no longer listed keeps that phone.
    incidents = [{ ...incidents[0], device_id: RELEASED }];
    await page.reload();
    await page.getByTestId('pilot-gate-checklist').locator('input[type=checkbox]').check();
    await incidentPanel.getByRole('button', { name: 'Edit' }).click();
    await phone.locator('option', { hasText: 'HP Gudang 3' }).waitFor({ state: 'attached' });
    assert.equal(await phone.inputValue(), RELEASED);
    await page.getByRole('button', { name: 'Confirm this period was reviewed' }).click();
    await page.getByTestId('pilot-gate-status').getByText('Pass', { exact: true }).waitFor();
    const panel = page.getByTestId('pilot-report-panel');
    const currentFrom = await panel.locator('input[type=date]').first().inputValue();
    const downloadNext = page.waitForEvent('download');
    await panel.getByRole('button', { name: /export/i }).click();
    assert.match((await downloadNext).suggestedFilename(), new RegExp(`^pilot-report-${currentFrom}_`));
    holdFrom = '2026-11-23';
    await panel.locator('input[type=date]').first().fill(holdFrom);
    await held;
    await panel.locator('input[type=date]').first().fill('2026-11-24');
    await panel.getByTestId('pilot-online').waitFor();
    release();
    const currentDownload = page.waitForEvent('download');
    await panel.getByRole('button', { name: /export/i }).click();
    assert.match((await currentDownload).suggestedFilename(), /^pilot-report-2026-11-24_/);
    remote = -1;
    await panel.locator('input[type=date]').first().fill('2026-01-01');
    await panel.getByRole('alert').waitFor();
    assert.equal(await panel.getByRole('button', { name: /export/i }).isDisabled(), true);

    // 3-18: the customer's page and its CSV files speak the chosen language, without project jargon.
    remote = 90;
    holdFrom = undefined;
    zone = '=HYPERLINK("x")';
    usageDay = '@SUM(A1)';
    await page.evaluate(() => localStorage.setItem('cendoryx.lang', 'id'));
    await page.goto(`${dashboard}/?api=${encodeURIComponent(dashboard)}&case=id#/reports`);
    await panel.getByTestId('pilot-online').waitFor();
    assert.doesNotMatch(await page.locator('body').innerText(), /gerbang|\bfase\b|bug agen|bug agent|pilot|4-stage|4\.000|p95/i);
    const csvHead = async (button) => {
      const download = page.waitForEvent('download');
      await button.click();
      return fs.readFileSync(await (await download).path(), 'utf8').split('\n');
    };
    const pilot = await csvHead(panel.getByRole('button', { name: /Ekspor CSV/ }));
    const usage = await csvHead(page.getByRole('button', { name: 'Ekspor CSV', exact: true }));
    for (const [[head], first] of [[pilot, '"Dari",'], [usage, '"Tanggal",']]) {
      assert.ok(head.startsWith(first), head);
      assert.doesNotMatch(head, /_|date|sessions/);
    }
    // A cell a spreadsheet would run as a formula is kept as text; plain numbers stay numbers.
    assert.ok(pilot[1].includes('"\'=HYPERLINK(""x"")"'), pilot[1]);
    assert.ok(usage[1].startsWith('"\'@SUM(A1)","-5",'), usage[1]);
  } finally {
    await browser.close();
  }
})().catch((error) => { console.error(error); process.exitCode = 1; });
