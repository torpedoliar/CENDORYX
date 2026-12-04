#!/usr/bin/env node
// End-to-end verification of Task 23 Remote Control in Chrome against live server + physical Zebra TC22.
const { chromium } = require('playwright-core');
const { execFileSync } = require('node:child_process');
const path = require('node:path');

const dashboard = process.env.CENDORYX_DASHBOARD || 'http://127.0.0.1:5173';
const api = process.env.CENDORYX_API || 'http://127.0.0.1:18781';
const email = process.env.CENDORYX_ADMIN_EMAIL || 'owner@sinarlogam.example';
const password = process.env.CENDORYX_ADMIN_PASSWORD || 'dev-password-change-me';
const deviceId = process.env.CENDORYX_DEVICE_ID || 'fb4e3c36-e5dc-4c1f-b485-468146ec63da';
const serial = process.env.TC22_SERIAL || '25315524700876';
const adbExe = path.join(process.env.LOCALAPPDATA || '', 'Android', 'Sdk', 'platform-tools', 'adb.exe');

function adb(args) {
  return execFileSync(adbExe, ['-s', serial, ...args], { encoding: 'utf8', timeout: 15000 });
}

function getDisplaySize() {
  const out = adb(['shell', 'wm', 'size']);
  const m = out.match(/Physical size:\s*(\d+)x(\d+)/);
  if (!m) throw new Error('unable to parse wm size: ' + out);
  return { width: Number(m[1]), height: Number(m[2]) };
}

function dumpUiXml() {
  adb(['shell', 'uiautomator', 'dump', '/sdcard/cdx-ui.xml']);
  return adb(['shell', 'cat', '/sdcard/cdx-ui.xml']);
}

function findNodeBounds(xml, matcher) {
  const nodes = xml.match(/<node\s+[^>]+>/g) || [];
  for (const tag of nodes) {
    if (!matcher(tag)) continue;
    const m = tag.match(/bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"/);
    if (m) {
      return {
        x1: Number(m[1]),
        y1: Number(m[2]),
        x2: Number(m[3]),
        y2: Number(m[4]),
      };
    }
  }
  return null;
}

function topResumed() {
  return adb(['shell', 'dumpsys', 'activity', 'activities'])
    .split('\n')
    .filter((l) => l.includes('ResumedActivity') || l.includes('mResumedActivity'))
    .join(' ');
}

let failures = 0;
function check(label, actual, expected) {
  const ok = String(actual) === String(expected);
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${label} = ${actual}${ok ? '' : ` (want ${expected})`}`);
  if (!ok) failures++;
}

async function tapCanvasNorm(page, nx, ny) {
  const box = await page.locator('div[role="dialog"] canvas').boundingBox();
  if (!box) throw new Error('canvas boundingBox missing');
  const cx = box.x + nx * box.width;
  const cy = box.y + ny * box.height;
  await page.mouse.move(cx, cy);
  await page.mouse.down();
  await page.waitForTimeout(40);
  await page.mouse.up();
}

async function swipeCanvasNorm(page, x1, y1, x2, y2) {
  const box = await page.locator('div[role="dialog"] canvas').boundingBox();
  if (!box) throw new Error('canvas boundingBox missing');
  await page.mouse.move(box.x + x1 * box.width, box.y + y1 * box.height);
  await page.mouse.down();
  await page.mouse.move(box.x + x2 * box.width, box.y + y2 * box.height, { steps: 10 });
  await page.mouse.up();
}

(async () => {
  const { width: dispW, height: dispH } = getDisplaySize();
  console.log(`TC22 display: ${dispW}x${dispH}`);

  const browser = await chromium.launch({ channel: 'chrome', headless: true });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  await page.addInitScript(() => { if (!localStorage.getItem('cendoryx.lang')) localStorage.setItem('cendoryx.lang', 'en'); });
  const pageErrors = [];
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() !== 'debug') console.log('[browser]', m.type(), m.text()); });

  await page.goto(`${dashboard}/?api=${api}#/devices/${deviceId}`, { waitUntil: 'domcontentloaded' });
  await page.getByText('Sign in to Cendoryx', { exact: false }).first().waitFor({ timeout: 20000 });
  await page.locator('input[autocomplete="username"]').fill(email);
  await page.locator('input[autocomplete="current-password"]').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();

  const remoteBtn = page.getByRole('button', { name: 'Remote view' });
  await remoteBtn.waitFor({ timeout: 20000 });
  const badgeCount = await page.getByText('Control available', { exact: true }).count();
  check('Control available badge visible on DeviceDetail', badgeCount >= 1, true);

  await remoteBtn.click();
  const dialog = page.getByRole('dialog');
  await dialog.getByText('Remote session active', { exact: true }).waitFor({ timeout: 10000 });

  // Ensure device is awake, unlocked, and StatusActivity is focused before session starts.
  adb(['shell', 'svc', 'power', 'stayon', 'usb']);
  adb(['shell', 'input', 'keyevent', 'KEYCODE_WAKEUP']);
  adb(['shell', 'wm', 'dismiss-keyguard']);
  adb(['shell', 'am', 'start', '-n', 'id.cendoryx.agent/.ui.StatusActivity']);
  await page.waitForTimeout(800);
  // Wait briefly for StatusActivity if needed, then kick agent sync for remote_session.
  setTimeout(() => {
    try { adb(['shell', 'am', 'broadcast', '-n', 'id.cendoryx.agent/.debug.DebugProvisionReceiver', '-a', 'id.cendoryx.agent.DEBUG_SYNC']); } catch {}
    setTimeout(() => { try { adb(['shell', 'input', 'keyevent', 'KEYCODE_WAKEUP']); } catch {} }, 2000);
  }, 1500);

  try {
    await page.waitForFunction(() => {
      const c = document.querySelector('div[role="dialog"] canvas');
      if (!c || c.width === 0 || c.height === 0) return false;
      return c.getAttribute('data-status') === 'live' && Number(c.getAttribute('data-frames') || '0') >= 3;
    }, null, { timeout: 25000 });
  } catch (e) {
    const dbg = await page.evaluate(() => {
      const dlg = document.querySelector('div[role="dialog"]');
      const c = dlg?.querySelector('canvas');
      return {
        status: c?.getAttribute('data-status'),
        frames: c?.getAttribute('data-frames'),
        codec: c?.getAttribute('data-codec'),
        w: c?.width,
        h: c?.height,
        text: dlg?.textContent,
      };
    });
    console.log('canvas debug snapshot on timeout:', JSON.stringify(dbg));
    throw e;
  }
  console.log('ok   remote view live stream active');

  // 1. Send Home action from dashboard toolbar.
  await dialog.getByTestId('remote-nav-home').click();
  await page.waitForTimeout(1200);
  const homeTop = topResumed();
  console.log('after Home top activity:', homeTop);
  check('Home action switched to launcher', homeTop.includes('launcher') || !homeTop.includes('StatusActivity'), true);

  // 2. Swipe up on canvas to open App Drawer, find Settings icon, and tap it via canvas!
  await swipeCanvasNorm(page, 0.5, 0.78, 0.5, 0.20);
  await page.waitForTimeout(1000);
  let xml = dumpUiXml();
  let settingsBounds = findNodeBounds(xml, (t) => /text="Settings"|content-desc="Settings"/.test(t));
  if (!settingsBounds) {
    // Scroll slightly more in case icon is further down drawer
    await swipeCanvasNorm(page, 0.5, 0.75, 0.5, 0.30);
    await page.waitForTimeout(800);
    xml = dumpUiXml();
    settingsBounds = findNodeBounds(xml, (t) => /text="Settings"|content-desc="Settings"/.test(t));
  }
  if (!settingsBounds) throw new Error('Settings icon not found in app drawer dump');

  const tapSetX = ((settingsBounds.x1 + settingsBounds.x2) / 2) / dispW;
  const tapSetY = ((settingsBounds.y1 + settingsBounds.y2) / 2) / dispH;
  await tapCanvasNorm(page, tapSetX, tapSetY);
  await page.waitForTimeout(1200);
  const settingsTop = topResumed();
  check('Settings opened via canvas tap', settingsTop.includes('com.android.settings'), true);

  // 3. Find Settings search bar, tap it via canvas, then type text via dashboard input bar.
  xml = dumpUiXml();
  const searchBounds = findNodeBounds(xml, (t) =>
    /Search settings|search_action_bar|search_bar/.test(t)
  );
  if (!searchBounds) throw new Error('Search settings bar not found');
  const tapSearchX = ((searchBounds.x1 + searchBounds.x2) / 2) / dispW;
  const tapSearchY = ((searchBounds.y1 + searchBounds.y2) / 2) / dispH;
  await tapCanvasNorm(page, tapSearchX, tapSearchY);
  await page.waitForTimeout(1000);

  const probeText = 'wifi';
  await dialog.getByTestId('remote-text-input').fill(probeText);
  await dialog.getByTestId('remote-text-send').click();
  await page.waitForTimeout(1200);

  xml = dumpUiXml();
  const typedPresent = xml.includes(`text="${probeText}"`) || xml.includes('Wi‑Fi') || xml.includes('Wi-Fi');
  check('Typed text appeared on TC22 Settings screen', typedPresent, true);

  // 4. Send Back navigation and verify modal stops cleanly.
  await dialog.getByTestId('remote-nav-back').click();
  await page.waitForTimeout(600);
  await dialog.getByRole('button', { name: 'Stop' }).first().click();
  await dialog.waitFor({ state: 'detached', timeout: 10000 });
  check('modal closed cleanly on Stop', await page.getByRole('dialog').count(), 0);
  check('no page errors', pageErrors.length, 0);

  await browser.close();
  try { adb(['shell', 'svc', 'power', 'stayon', 'false']); } catch {}
  console.log(`failures: ${failures}`);
  process.exit(failures === 0 ? 0 : 1);
})().catch((e) => { console.error(e); process.exit(1); });
