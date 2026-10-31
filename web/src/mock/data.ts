import { rng } from './rng'

/* ── Reference time ─────────────────────────────────────────────────── */
export const NOW = Date.now()
const MIN = 60_000
const HOUR = 60 * MIN
const DAY = 24 * HOUR

/* ── Tenant ─────────────────────────────────────────────────────────── */
export const tenant = { name: 'PT Sinar Logam Industri', short: 'SLI', seats: 1500, edition: 'Professional', plan: 'yearly' as const, renews: NOW + 142 * DAY }
export const LATEST_AGENT = '1.4.2'

/* ── Sites & groups ─────────────────────────────────────────────────── */
export type SiteId = 'ckr' | 'krw' | 'sby'
export type Site = { id: SiteId; name: string; city: string; lat: number; lng: number; ssid: string; net: number }
export const sites: Site[] = [
  { id: 'ckr', name: 'Cikarang Plant', city: 'Bekasi, West Java', lat: -6.3005, lng: 107.153, ssid: 'SLI-CKR-OPS', net: 21 },
  { id: 'krw', name: 'Karawang Plant', city: 'Karawang, West Java', lat: -6.3637, lng: 107.3017, ssid: 'SLI-KRW-OPS', net: 22 },
  { id: 'sby', name: 'Surabaya DC', city: 'Surabaya, East Java', lat: -7.2575, lng: 112.7521, ssid: 'SLI-SBY-DC', net: 31 },
]
export const siteById = Object.fromEntries(sites.map((s) => [s.id, s])) as Record<SiteId, Site>

export type DeviceMode = 'dedicated' | 'shared_login' | 'shared_anonymous'
export type Group = { id: string; siteId: SiteId; name: string; mode: DeviceMode; policyId: string; size: number; pool: [ModelKey, number][] }

/* ── Device models ──────────────────────────────────────────────────── */
export type Vendor = 'Zebra' | 'Honeywell' | 'Samsung' | 'Urovo'
type ModelKey = 'TC21' | 'TC26' | 'TC52' | 'TC53' | 'MC33' | 'ET40' | 'VC83' | 'WT63' | 'CT45' | 'CT60' | 'EDA52' | 'EDA51' | 'XC6' | 'TAB4' | 'DT40'
type ModelSpec = { vendor: Vendor; name: string; code: string; android: string[]; storage: number; cellular: boolean }
const MODELS: Record<ModelKey, ModelSpec> = {
  TC21: { vendor: 'Zebra', name: 'Zebra TC21', code: 'TC21', android: ['10', '11'], storage: 32, cellular: false },
  TC26: { vendor: 'Zebra', name: 'Zebra TC26', code: 'TC26', android: ['11'], storage: 32, cellular: true },
  TC52: { vendor: 'Zebra', name: 'Zebra TC52', code: 'TC52', android: ['10', '11'], storage: 32, cellular: false },
  TC53: { vendor: 'Zebra', name: 'Zebra TC53', code: 'TC53', android: ['13'], storage: 64, cellular: false },
  MC33: { vendor: 'Zebra', name: 'Zebra MC3300', code: 'MC33', android: ['8.1'], storage: 32, cellular: false },
  ET40: { vendor: 'Zebra', name: 'Zebra ET40', code: 'ET40', android: ['11'], storage: 64, cellular: false },
  VC83: { vendor: 'Zebra', name: 'Zebra VC8300', code: 'VC83', android: ['8.1'], storage: 32, cellular: false },
  WT63: { vendor: 'Zebra', name: 'Zebra WT6300', code: 'WT63', android: ['10'], storage: 32, cellular: false },
  CT45: { vendor: 'Honeywell', name: 'Honeywell CT45', code: 'CT45', android: ['11', '12'], storage: 32, cellular: true },
  CT60: { vendor: 'Honeywell', name: 'Honeywell CT60', code: 'CT60', android: ['9', '10'], storage: 32, cellular: true },
  EDA52: { vendor: 'Honeywell', name: 'Honeywell EDA52', code: 'EDA52', android: ['12'], storage: 64, cellular: false },
  EDA51: { vendor: 'Honeywell', name: 'Honeywell EDA51', code: 'EDA51', android: ['8.1'], storage: 16, cellular: false },
  XC6: { vendor: 'Samsung', name: 'Samsung XCover6 Pro', code: 'XC6', android: ['14'], storage: 128, cellular: true },
  TAB4: { vendor: 'Samsung', name: 'Samsung Tab Active4 Pro', code: 'TAB4', android: ['14'], storage: 128, cellular: true },
  DT40: { vendor: 'Urovo', name: 'Urovo DT40', code: 'DT40', android: ['9'], storage: 32, cellular: false },
}
const VENDOR_PREFIX: Record<Vendor, string> = { Zebra: 'ZBR', Honeywell: 'HON', Samsung: 'SMG', Urovo: 'URV' }
const API: Record<string, number> = { '8.1': 27, '9': 28, '10': 29, '11': 30, '12': 31, '13': 33, '14': 34 }
const PATCH: Record<string, string> = { '8.1': '2023-02-01', '9': '2024-06-01', '10': '2025-11-01', '11': '2026-03-01', '12': '2026-05-01', '13': '2026-08-01', '14': '2026-10-01' }
export const vendors: Vendor[] = ['Zebra', 'Honeywell', 'Samsung', 'Urovo']

export const groups: Group[] = [
  { id: 'g-wh-ckr', siteId: 'ckr', name: 'Warehouse Scanners', mode: 'shared_login', policyId: 'p-scan', size: 240, pool: [['TC52', 40], ['TC21', 25], ['CT45', 20], ['MC33', 15]] },
  { id: 'g-rcv-ckr', siteId: 'ckr', name: 'Receiving Dock', mode: 'shared_login', policyId: 'p-scan', size: 120, pool: [['TC53', 30], ['CT45', 30], ['EDA52', 20], ['MC33', 20]] },
  { id: 'g-l1-ckr', siteId: 'ckr', name: 'Line 1 Packing', mode: 'shared_anonymous', policyId: 'p-line', size: 200, pool: [['TC21', 50], ['DT40', 30], ['EDA51', 20]] },
  { id: 'g-sup-ckr', siteId: 'ckr', name: 'Supervisors', mode: 'dedicated', policyId: 'p-sup', size: 60, pool: [['XC6', 70], ['TAB4', 30]] },
  { id: 'g-l3-krw', siteId: 'krw', name: 'Line 3 Assembly', mode: 'shared_login', policyId: 'p-line', size: 260, pool: [['TC26', 40], ['CT60', 30], ['EDA52', 30]] },
  { id: 'g-qc-krw', siteId: 'krw', name: 'QC Tablets', mode: 'shared_anonymous', policyId: 'p-qc', size: 80, pool: [['ET40', 60], ['TAB4', 40]] },
  { id: 'g-fl-krw', siteId: 'krw', name: 'Forklift Terminals', mode: 'dedicated', policyId: 'p-veh', size: 70, pool: [['VC83', 100]] },
  { id: 'g-sup-krw', siteId: 'krw', name: 'Supervisors', mode: 'dedicated', policyId: 'p-sup', size: 60, pool: [['XC6', 70], ['TAB4', 30]] },
  { id: 'g-pick-sby', siteId: 'sby', name: 'Picking', mode: 'shared_login', policyId: 'p-scan', size: 130, pool: [['WT63', 40], ['TC53', 40], ['CT45', 20]] },
  { id: 'g-ship-sby', siteId: 'sby', name: 'Shipping', mode: 'shared_login', policyId: 'p-scan', size: 92, pool: [['TC52', 50], ['EDA52', 50]] },
]
export const groupById = Object.fromEntries(groups.map((g) => [g.id, g])) as Record<string, Group>

/* ── Shifts ─────────────────────────────────────────────────────────── */
export type ShiftNo = 1 | 2 | 3
export const shifts: { no: ShiftNo; start: number; end: number }[] = [
  { no: 1, start: 7, end: 15 },
  { no: 2, start: 15, end: 23 },
  { no: 3, start: 23, end: 7 },
]
/** Jakarta is UTC+7 with no DST. */
export function jktHour(ts: number) {
  return new Date(ts + 7 * HOUR).getUTCHours()
}
export function shiftAt(ts: number): ShiftNo {
  const h = jktHour(ts)
  return h >= 7 && h < 15 ? 1 : h >= 15 && h < 23 ? 2 : 3
}
/** Start timestamp (ms) of the shift that contains ts. */
export function shiftStart(ts: number) {
  const d = new Date(ts + 7 * HOUR)
  const h = d.getUTCHours()
  const startH = h >= 7 && h < 15 ? 7 : h >= 15 && h < 23 ? 15 : 23
  const base = Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate(), startH) - 7 * HOUR
  return h < 7 ? base - DAY : base
}

/* ── Operators ──────────────────────────────────────────────────────── */
export type Operator = { id: string; emp: string; name: string; siteId: SiteId; dept: string; lang: 'en' | 'id' | null }
const FIRST = ['Budi', 'Siti', 'Agus', 'Dewi', 'Rizky', 'Andi', 'Sri', 'Joko', 'Rina', 'Hendra', 'Yuli', 'Eko', 'Wahyu', 'Fitri', 'Dian', 'Bambang', 'Nur', 'Ahmad', 'Putri', 'Indra', 'Lestari', 'Fajar', 'Ratna', 'Arif', 'Maya', 'Dedi', 'Ayu', 'Rudi', 'Nina', 'Teguh', 'Wulan', 'Yoga', 'Intan', 'Bayu', 'Sari', 'Hadi', 'Tika', 'Iwan', 'Lina', 'Gilang', 'Novi', 'Reza', 'Mega', 'Adi', 'Citra', 'Dimas', 'Eka', 'Fikri', 'Hana', 'Irfan']
const LAST = ['Santoso', 'Rahmawati', 'Prasetyo', 'Lestari', 'Hidayat', 'Wijaya', 'Saputra', 'Kurniawan', 'Setiawan', 'Susanto', 'Nugroho', 'Wibowo', 'Purnomo', 'Hartono', 'Gunawan', 'Siregar', 'Nasution', 'Pratama', 'Utami', 'Permana', 'Simanjuntak', 'Halim', 'Firmansyah', 'Ramadhan', 'Maulana', 'Kusuma', 'Anggraini', 'Syahputra', 'Hakim', 'Fauzi']
const DEPTS = ['Warehouse', 'Receiving', 'Production', 'Quality', 'Logistics', 'Maintenance']
export const operators: Operator[] = (() => {
  const r = rng(7)
  const out: Operator[] = []
  const perSite: [SiteId, number][] = [['ckr', 460], ['krw', 420], ['sby', 210]]
  let n = 10000
  for (const [siteId, count] of perSite) {
    for (let i = 0; i < count; i++) {
      n += r.int(1, 3)
      out.push({
        id: 'op-' + n, emp: 'EMP-' + n, name: r.pick(FIRST) + ' ' + r.pick(LAST), siteId,
        dept: r.pick(DEPTS), lang: r.weighted([['id', 6], [null, 3], ['en', 1]] as const),
      })
    }
  }
  return out
})()
export const operatorById = Object.fromEntries(operators.map((o) => [o.id, o])) as Record<string, Operator>
const opsBySite = (s: SiteId) => operators.filter((o) => o.siteId === s)
function shuffle<T>(arr: T[], r: ReturnType<typeof rng>): T[] {
  const a = [...arr]
  for (let i = a.length - 1; i > 0; i--) { const j = Math.floor(r.next() * (i + 1)); [a[i], a[j]] = [a[j], a[i]] }
  return a
}

/* ── Policies ───────────────────────────────────────────────────────── */
export type Rule =
  | { k: 'kiosk_multi'; apps: number }
  | { k: 'kiosk_single'; app: string }
  | { k: 'camera_off' } | { k: 'camera_on' } | { k: 'usb_blocked' } | { k: 'dev_blocked' }
  | { k: 'reset_blocked' } | { k: 'statusbar_off' } | { k: 'pin_required' } | { k: 'apps_allow' }
  | { k: 'web_allow'; count: number } | { k: 'web_block'; cats: string }
  | { k: 'location'; min: number }
export type Policy = { id: string; name: string; version: number; rules: Rule[] }
export const policies: Policy[] = [
  { id: 'p-scan', name: 'Warehouse Scanner Lockdown', version: 14, rules: [{ k: 'kiosk_multi', apps: 3 }, { k: 'apps_allow' }, { k: 'web_allow', count: 4 }, { k: 'usb_blocked' }, { k: 'dev_blocked' }, { k: 'reset_blocked' }, { k: 'statusbar_off' }, { k: 'location', min: 15 }] },
  { id: 'p-line', name: 'Production Line Terminal', version: 9, rules: [{ k: 'kiosk_single', app: 'MES Operator' }, { k: 'camera_off' }, { k: 'usb_blocked' }, { k: 'dev_blocked' }, { k: 'reset_blocked' }, { k: 'statusbar_off' }] },
  { id: 'p-sup', name: 'Supervisor Standard', version: 6, rules: [{ k: 'pin_required' }, { k: 'camera_on' }, { k: 'web_block', cats: 'Gambling, Adult, Streaming' }, { k: 'dev_blocked' }, { k: 'location', min: 30 }] },
  { id: 'p-qc', name: 'QC Tablet', version: 4, rules: [{ k: 'kiosk_multi', apps: 4 }, { k: 'camera_on' }, { k: 'apps_allow' }, { k: 'usb_blocked' }, { k: 'dev_blocked' }] },
  { id: 'p-veh', name: 'Vehicle Terminal', version: 3, rules: [{ k: 'kiosk_single', app: 'WMS Scanner' }, { k: 'camera_off' }, { k: 'usb_blocked' }, { k: 'reset_blocked' }, { k: 'statusbar_off' }] },
]
export const policyById = Object.fromEntries(policies.map((p) => [p.id, p])) as Record<string, Policy>

/* ── Apps ───────────────────────────────────────────────────────────── */
export type App = { id: string; name: string; pkg: string; version: string; kind: 'managed' | 'system' | 'unapproved' }
export const apps: App[] = [
  { id: 'wms', name: 'WMS Scanner', pkg: 'com.sli.wms', version: '4.2.0', kind: 'managed' },
  { id: 'mes', name: 'MES Operator', pkg: 'com.sli.mes', version: '2.8.1', kind: 'managed' },
  { id: 'qc', name: 'QC Inspect', pkg: 'com.sli.qc', version: '1.12.0', kind: 'managed' },
  { id: 'chrome', name: 'Chrome', pkg: 'com.android.chrome', version: '131.0.6778', kind: 'managed' },
  { id: 'teams', name: 'Microsoft Teams', pkg: 'com.microsoft.teams', version: '1416.1.0', kind: 'managed' },
  { id: 'agent', name: 'Cendoryx Agent', pkg: 'io.cendoryx.agent', version: '1.4.2', kind: 'system' },
  { id: 'dw', name: 'DataWedge', pkg: 'com.symbol.datawedge', version: '13.0.24', kind: 'system' },
  { id: 'zoem', name: 'Zebra OEMConfig', pkg: 'com.zebra.oemconfig.release', version: '13.4.0', kind: 'system' },
  { id: 'hscan', name: 'Honeywell Scanner Service', pkg: 'com.honeywell.scanner', version: '5.1.8', kind: 'system' },
  { id: 'hoem', name: 'Honeywell OEMConfig', pkg: 'com.honeywell.oemconfig', version: '3.2.1', kind: 'system' },
  { id: 'vpn', name: 'Free VPN Master', pkg: 'com.freevpn.master', version: '3.0.4', kind: 'unapproved' },
]
const appById = Object.fromEntries(apps.map((a) => [a.id, a])) as Record<string, App>

/* ── Devices ────────────────────────────────────────────────────────── */
export type DeviceStatus = 'online' | 'warning' | 'danger' | 'offline'
export type Issue = 'low_battery' | 'storage_low' | 'outdated_agent' | 'v_devOptions' | 'v_unapprovedApp' | 'v_usbDebug'
export type Device = {
  idx: number
  id: string
  serial: string
  imei: string | null
  vendor: Vendor
  model: string
  android: string
  api: number
  patch: string
  status: DeviceStatus
  issues: Issue[]
  siteId: SiteId
  groupId: string
  mode: DeviceMode
  holderId: string | null
  holderSince: number | null
  battery: number
  charging: boolean
  batteryHealth: 'good' | 'fair' | 'poor'
  storageTotal: number
  storageUsed: number
  ssid: string
  rssi: number
  ip: string
  lastSeen: number
  agent: string
  enrolledAt: number
  policyId: string
  /** Policy version the device last confirmed. Lower than the policy's version = waiting to sync. */
  policyApplied: number
}

export const devices: Device[] = (() => {
  const r = rng(42)
  const r2 = rng(4242) // separate stream so adding fields doesn't reshuffle existing mock data
  const out: Device[] = []
  const counters: Record<string, number> = {}
  const curShiftStart = shiftStart(NOW)
  // one operator holds at most one device: hand out operators from a shuffled per-site queue
  const queue: Record<string, Operator[]> = {}
  const nextOp = (siteId: SiteId) => {
    if (!queue[siteId]) queue[siteId] = shuffle(opsBySite(siteId), rng(siteId.charCodeAt(0) * 7 + 1))
    return queue[siteId].shift() ?? null
  }
  let idx = 0
  for (const g of groups) {
    const site = siteById[g.siteId]
    const pool = opsBySite(g.siteId)
    for (let i = 0; i < g.size; i++) {
      const mk = r.weighted(g.pool)
      const m = MODELS[mk]
      counters[mk] = (counters[mk] ?? r.int(10, 400)) + r.int(1, 4)
      const android = r.pick(m.android)
      const offline = r.chance(0.062)
      const issues: Issue[] = []
      let battery = r.int(28, 100)
      if (!offline && r.chance(0.03)) { battery = r.int(4, 15); issues.push('low_battery') }
      const storageUsedPct = !offline && r.chance(0.012) ? r.int(91, 98) : r.int(28, 84)
      if (storageUsedPct > 90) issues.push('storage_low')
      const agent = r.weighted([['1.4.2', 90], ['1.4.1', 8], ['1.3.9', 2]] as const)
      if (agent === '1.3.9') issues.push('outdated_agent')
      if (!offline && r.chance(0.005)) issues.push(r.pick(['v_devOptions', 'v_unapprovedApp', 'v_usbDebug'] as const))
      const status: DeviceStatus = offline ? 'offline' : issues.some((x) => x.startsWith('v_')) ? 'danger' : issues.length ? 'warning' : 'online'
      const lastSeen = offline ? NOW - r.int(20 * MIN, 3 * DAY) : NOW - r.int(0, 50_000)

      let holderId: string | null = null
      let holderSince: number | null = null
      if (g.mode === 'dedicated') {
        r.pick(pool)
        holderId = nextOp(g.siteId)?.id ?? null
        holderSince = NOW - r.int(30, 400) * DAY
      } else if (g.mode === 'shared_login' && !offline && r.chance(0.86)) {
        r.pick(pool)
        holderId = nextOp(g.siteId)?.id ?? null
        holderSince = curShiftStart + r.int(2, 28) * MIN
      }
      const tag = VENDOR_PREFIX[m.vendor] + '-' + m.code + '-' + String(counters[mk]).padStart(5, '0')
      out.push({
        idx: idx++,
        id: tag,
        serial: m.vendor === 'Zebra' ? String(r.int(20, 24)) + String(r.int(100, 365)) + '52' + String(r.int(1000000, 9999999)) : m.vendor === 'Honeywell' ? String(r.int(20, 24)) + String(r.int(100, 365)) + 'D' + String(r.int(10000, 99999)) : 'R' + String(r.int(5, 9)) + 'C' + Math.floor(r.next() * 1e8).toString(36).toUpperCase().padStart(6, '0'),
        imei: m.cellular ? '35' + String(r.int(1000000, 9999999)) + String(r.int(100000, 999999)) : null,
        vendor: m.vendor,
        model: m.name,
        android,
        api: API[android],
        patch: PATCH[android],
        status,
        issues,
        siteId: g.siteId,
        groupId: g.id,
        mode: g.mode,
        holderId,
        holderSince,
        battery,
        charging: !offline && battery < 95 && r.chance(0.14),
        batteryHealth: r.weighted([['good', 80], ['fair', 15], ['poor', 5]] as const),
        storageTotal: m.storage,
        storageUsed: Math.round((m.storage * storageUsedPct) / 10) / 10,
        ssid: site.ssid,
        rssi: -r.int(42, 78),
        ip: '10.' + site.net + '.' + r.int(10, 60) + '.' + r.int(2, 250),
        lastSeen,
        agent,
        enrolledAt: NOW - r.int(20, 540) * DAY,
        policyId: g.policyId,
        policyApplied: (offline ? r2.chance(0.7) : r2.chance(0.012)) ? policyById[g.policyId].version - 1 : policyById[g.policyId].version,
      })
    }
  }
  return out
})()
export const deviceById = Object.fromEntries(devices.map((d) => [d.id, d])) as Record<string, Device>

/* ── Per-device detail (generated lazily, deterministic) ────────────── */
export type InstalledApp = App & { installed: string }
export function deviceApps(d: Device): InstalledApp[] {
  const ids: string[] = ['agent']
  const g = groupById[d.groupId]
  if (d.vendor === 'Zebra') ids.push('dw', 'zoem')
  if (d.vendor === 'Honeywell') ids.push('hscan', 'hoem')
  if (g.policyId === 'p-scan' || g.policyId === 'p-veh') ids.push('wms')
  if (g.policyId === 'p-line') ids.push('mes')
  if (g.policyId === 'p-qc') ids.push('qc', 'chrome')
  if (g.policyId === 'p-sup') ids.push('teams', 'chrome', 'wms')
  if (g.policyId === 'p-scan') ids.push('chrome')
  if (d.issues.includes('v_unapprovedApp')) ids.push('vpn')
  const r = rng(d.idx * 13 + 5)
  return ids.map((id) => {
    const a = appById[id]
    return { ...a, version: id === 'agent' ? d.agent : a.version, installed: new Date(d.enrolledAt + r.int(0, 20) * DAY).toISOString() }
  })
}

export type CmdType = 'lock' | 'reboot' | 'locate' | 'message' | 'install' | 'policy' | 'wipe' | 'move'
export type CmdStatus = 'queued' | 'sent' | 'acknowledged' | 'succeeded' | 'failed' | 'expired'
export type Command = { id: string; type: CmdType; arg?: string; status: CmdStatus; at: number[]; by: string }
const ADMINS = ['Rizky Yohanes', 'Dimas Pratama', 'Helpdesk Bot', 'Policy engine']
export function deviceCommands(d: Device): Command[] {
  const r = rng(d.idx * 31 + 11)
  const n = r.int(4, 9)
  const out: Command[] = []
  let t = NOW - r.int(2, 30) * HOUR
  for (let i = 0; i < n; i++) {
    const type = r.weighted([['policy', 4], ['lock', 2], ['reboot', 2], ['install', 3], ['message', 2], ['locate', 1]] as const)
    const failed = r.chance(0.08)
    const s = t
    const at = failed ? [s, s + 400] : [s, s + r.int(200, 900), s + r.int(1000, 4000), s + r.int(4000, 30000)]
    out.push({
      id: d.id + '-c' + i, type,
      arg: type === 'install' ? 'WMS Scanner 4.2.0' : type === 'policy' ? policyById[d.policyId].name + ' v' + policyById[d.policyId].version : undefined,
      status: failed ? 'expired' : 'succeeded', at, by: type === 'policy' ? 'Policy engine' : r.pick(ADMINS),
    })
    t -= r.int(5, 60) * HOUR
  }
  return out
}

export type Session = { start: number; end: number | null; operatorId: string | null; shift: ShiftNo; notLoggedOut?: boolean }
/** Custody sessions over the last 3 days. */
const custodyCache = new Map<string, Session[]>()
/** Past shift slot k (1 = previous shift) → operators not yet holding a device in that slot. */
const slotQueues = new Map<string, Operator[]>()
function slotOperator(siteId: SiteId, k: number): string | null {
  const key = siteId + ':' + k
  let q = slotQueues.get(key)
  if (!q) {
    const dedicated = new Set(devices.filter((d) => d.mode === 'dedicated' && d.siteId === siteId).map((d) => d.holderId))
    q = shuffle(opsBySite(siteId).filter((o) => !dedicated.has(o.id)), rng(k * 131 + siteId.charCodeAt(0)))
    slotQueues.set(key, q)
  }
  return q.shift()?.id ?? null
}
export function deviceCustody(d: Device): Session[] {
  if (!custodyCache.size) for (const x of devices) custodyCache.set(x.id, buildCustody(x))
  return custodyCache.get(d.id) ?? []
}
function buildCustody(d: Device): Session[] {
  const r = rng(d.idx * 17 + 3)
  const out: Session[] = []
  const pool = opsBySite(d.siteId)
  if (d.mode === 'dedicated') {
    out.push({ start: NOW - 3 * DAY, end: d.status === 'offline' ? d.lastSeen : null, operatorId: d.holderId, shift: shiftAt(NOW) })
    return out
  }
  const cur = shiftStart(NOW)
  for (let k = 9; k >= 0; k--) {
    const ss = cur - k * 8 * HOUR
    const se = ss + 8 * HOUR
    const shift = shiftAt(ss + MIN)
    const isCurrent = k === 0
    if (isCurrent) {
      if (d.mode === 'shared_login' && d.holderId) out.push({ start: d.holderSince ?? ss, end: null, operatorId: d.holderId, shift })
      else if (d.mode === 'shared_anonymous' && d.status !== 'offline') out.push({ start: ss + r.int(3, 20) * MIN, end: null, operatorId: null, shift })
      continue
    }
    if (d.status === 'offline' && ss > d.lastSeen) continue
    if (!r.chance(0.78)) continue
    const start = ss + r.int(2, 30) * MIN
    const notLoggedOut = d.mode === 'shared_login' && r.chance(0.05)
    const end = notLoggedOut ? se + r.int(10, 50) * MIN : se - r.int(2, 25) * MIN
    r.pick(pool)
    out.push({ start, end: Math.min(end, d.status === 'offline' ? d.lastSeen : end), operatorId: d.mode === 'shared_login' ? slotOperator(d.siteId, k) : null, shift, notLoggedOut })
  }
  return out
}

/* ── Aggregates ─────────────────────────────────────────────────────── */
export function countBy<T extends string>(items: Device[], key: (d: Device) => T) {
  const m = {} as Record<T, number>
  for (const d of items) m[key(d)] = (m[key(d)] ?? 0) + 1
  return m
}

/* ── Activity feed ──────────────────────────────────────────────────── */
export type Activity = { ts: number; kind: 'policy' | 'login' | 'violation' | 'install' | 'enroll' | 'logout'; who?: string; what?: string; target?: string; n?: number; issue?: string; deviceId?: string }
export const activity: Activity[] = (() => {
  const r = rng(99)
  const out: Activity[] = []
  const shared = devices.filter((d) => d.mode === 'shared_login' && d.holderId)
  const bad = devices.filter((d) => d.status === 'danger')
  let t = NOW - r.int(20, 90) * 1000
  const push = (a: Omit<Activity, 'ts'>) => { out.push({ ...a, ts: t }); t -= r.int(2, 26) * MIN }
  for (let i = 0; i < 14; i++) {
    const kind = i % 4 === 1 && bad.length ? 'violation' : r.weighted([['login', 5], ['logout', 2], ['policy', 1], ['install', 1], ['enroll', 1]] as const)
    if (kind === 'violation') { const d = bad[Math.floor(i / 4) % bad.length]; push({ kind, what: d.id, issue: d.issues[0], deviceId: d.id }) }
    else if (kind === 'login' || kind === 'logout') { const d = r.pick(shared); push({ kind, who: operatorById[d.holderId!].name, what: d.id, n: shiftAt(t), deviceId: d.id }) }
    else if (kind === 'policy') { const g = r.pick(groups); push({ kind, who: r.pick(ADMINS.slice(0, 2)), what: policyById[g.policyId].name + ' v' + policyById[g.policyId].version, target: g.name + ' · ' + siteById[g.siteId].name.split(' ')[0] }) }
    else if (kind === 'install') { const g = r.pick(groups); push({ kind, who: r.pick(ADMINS.slice(0, 2)), what: 'WMS Scanner 4.2.0', target: g.name }) }
    else { const g = r.pick(groups); push({ kind, n: r.int(4, 24), target: g.name + ' · ' + siteById[g.siteId].name.split(' ')[0] }) }
  }
  return out
})()
