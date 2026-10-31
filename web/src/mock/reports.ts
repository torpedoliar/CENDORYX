import { NOW, deviceCustody, devices, policyById, type Device, type Issue, type SiteId } from './data'
import { rng } from './rng'

/**
 * Deterministic report sample. Everything is derived from the device snapshot in
 * mock/data.ts (status counts, issue lists, custody sessions) plus a seeded drift
 * per calendar day, so the same range always produces the same numbers.
 */
const DAY = 86_400_000
const JKT = 7 * 3_600_000

export const RANGES = [7, 30, 90] as const
export type RangeDays = (typeof RANGES)[number]
export type SiteScope = SiteId | 'all'

/** Compliance target drawn on the trend chart. */
export const COMPLIANCE_TARGET = 95

/** Midnight (WIB, UTC+7, no DST) of the day containing ts. */
export function dayStart(ts: number) {
  const d = new Date(ts + JKT)
  return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()) - JKT
}

const clamp = (n: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, n))
const round1 = (n: number) => Math.round(n * 10) / 10
const share = (n: number, total: number) => (total ? round1((n / total) * 100) : 0)

export type DayPoint = {
  /** Midnight WIB of the day. */
  day: number
  total: number
  online: number
  attention: number
  offline: number
  /** Devices in the violation state that day. */
  violations: number
  /** Devices still waiting for the current policy version (no violation). */
  pending: number
  /** Share of the fleet compliant with policy (0–100, one decimal). */
  compliance: number
  /** Mean custody session length that day, in minutes. */
  sessionMin: number
  /** Devices that dropped offline during the day. */
  incidents: number
}

export type KpiValue = { value: number; prev: number; diff: number }
export type IssueKey = Issue | 'offline'
export type IssueRow = { key: IssueKey; devices: number; share: number; sites: number; prev: number; diffPct: number }

export type ReportData = {
  site: SiteScope
  days: RangeDays
  total: number
  /** Devices not offline in the current snapshot. */
  reachable: number
  violations: number
  /** Devices with a violation or an out-of-date policy in the current snapshot. */
  nonCompliant: number
  series: DayPoint[]
  kpi: { availability: KpiValue; compliance: KpiValue; session: KpiValue; incidents: KpiValue }
  issues: IssueRow[]
}

type Counts = { total: number; online: number; attention: number; offline: number; violations: number; pending: number }

function countsOf(list: Device[]): Counts {
  let online = 0
  let offline = 0
  let violations = 0
  let pending = 0
  for (const d of list) {
    if (d.status === 'offline') offline++
    else if (d.status === 'online') online++
    if (d.issues.some((issue) => issue.startsWith('v_'))) violations++
    else if (d.policyApplied !== policyById[d.policyId].version) pending++
  }
  return { total: list.length, online, attention: list.length - online - offline, offline, violations, pending }
}

const sessionBase = new Map<SiteScope, number>()

/** Mean custody session length across the sample sessions, in minutes. */
function baseSession(list: Device[], scope: SiteScope) {
  const cached = sessionBase.get(scope)
  if (cached !== undefined) return cached
  let ms = 0
  let n = 0
  for (const d of list) {
    for (const s of deviceCustody(d)) {
      if (!s.end) continue
      const len = s.end - s.start
      if (len < 3 * 60_000 || len > 12 * 3_600_000) continue
      ms += len
      n++
    }
  }
  const value = n ? Math.round(ms / n / 60_000) : 7 * 60 + 30
  sessionBase.set(scope, value)
  return value
}

const seedOf = (scope: SiteScope) => (scope === 'all' ? 7 : scope.charCodeAt(0) * 131 + scope.charCodeAt(1) * 17)

/** Day 0 is the live snapshot; older days drift deterministically around it. */
function makeDay(base: Counts, sessionAvg: number, seed: number, back: number, todayIncidents: number): DayPoint {
  const day = dayStart(NOW) - back * DAY
  if (back === 0) {
    return {
      day,
      total: base.total,
      online: base.online,
      attention: base.attention,
      offline: base.offline,
      violations: base.violations,
      pending: base.pending,
      compliance: share(base.total - base.violations - base.pending, base.total),
      sessionMin: sessionAvg,
      incidents: todayIncidents,
    }
  }
  const r = rng(seed * 7919 + back * 131 + 11)
  const drift = 1 + 0.16 * Math.sin(back / 6)
  const offline = clamp(Math.round(base.offline * drift * (0.62 + r.next() * 0.78)), 0, Math.round(base.total * 0.24))
  const violations = clamp(Math.round(base.violations * (0.7 + r.next() * 0.6)), 0, Math.max(0, base.total - offline - 1))
  const floor = Math.max(violations, Math.round(base.attention * 0.4))
  const ceil = Math.max(floor, base.total - offline - 1)
  const attention = clamp(Math.round(base.attention * (0.82 + r.next() * 0.42)), floor, ceil)
  const pending = clamp(Math.round(base.pending * (0.85 + r.next() * 0.3)), 0, base.total - offline - violations)
  return {
    day,
    total: base.total,
    online: base.total - offline - attention,
    attention,
    offline,
    violations,
    pending,
    compliance: share(base.total - violations - pending, base.total),
    sessionMin: Math.round(sessionAvg * (0.9 + r.next() * 0.2)),
    incidents: Math.max(0, Math.round(offline * 0.12 * (0.5 + r.next() * 1.4))),
  }
}

const ISSUE_KEYS: IssueKey[] = ['offline', 'low_battery', 'storage_low', 'outdated_agent', 'v_devOptions', 'v_unapprovedApp', 'v_usbDebug']

function issueRows(list: Device[], counts: Counts, seed: number): IssueRow[] {
  return ISSUE_KEYS.map((key, i) => {
    const hit = key === 'offline' ? list.filter((d) => d.status === 'offline') : list.filter((d) => d.issues.includes(key))
    const count = hit.length
    const sites = new Set(hit.map((d) => d.siteId)).size
    const r = rng(seed * 977 + i * 173 + 29)
    const prev = Math.round(count * (0.7 + r.next() * 0.66))
    const diffPct = count === prev ? 0 : prev === 0 ? 100 : Math.round(((count - prev) / prev) * 100)
    return { key, devices: count, share: share(count, counts.total), sites, prev, diffPct }
  }).filter((row) => row.devices > 0).sort((a, b) => b.devices - a.devices)
}

export function reportFor(scope: SiteScope, days: RangeDays): ReportData {
  const list = scope === 'all' ? devices : devices.filter((d) => d.siteId === scope)
  const counts = countsOf(list)
  const seed = seedOf(scope)
  const sessionAvg = baseSession(list, scope)
  const todayIncidents = list.filter((d) => d.status === 'offline' && d.lastSeen >= dayStart(NOW)).length

  const all: DayPoint[] = []
  for (let back = 2 * days - 1; back >= 0; back--) all.push(makeDay(counts, sessionAvg, seed, back, todayIncidents))
  const prevSeries = all.slice(0, days)
  const series = all.slice(days)

  const avail = (xs: DayPoint[]) => xs.reduce((a, p) => a + ((p.total - p.offline) / p.total) * 100, 0) / xs.length
  const comp = (xs: DayPoint[]) => xs.reduce((a, p) => a + p.compliance, 0) / xs.length
  const sess = (xs: DayPoint[]) => xs.reduce((a, p) => a + p.sessionMin, 0) / xs.length
  const sum = (xs: DayPoint[]) => xs.reduce((a, p) => a + p.incidents, 0)

  const availability = round1(avail(series))
  const availabilityPrev = round1(avail(prevSeries))
  const compliance = round1(comp(series))
  const compliancePrev = round1(comp(prevSeries))
  const session = Math.round(sess(series))
  const sessionPrev = Math.round(sess(prevSeries))
  const incidents = sum(series)
  const incidentsPrev = sum(prevSeries)

  return {
    site: scope,
    days,
    total: counts.total,
    reachable: counts.total - counts.offline,
    violations: counts.violations,
    nonCompliant: counts.violations + counts.pending,
    series,
    kpi: {
      availability: { value: availability, prev: availabilityPrev, diff: round1(availability - availabilityPrev) },
      compliance: { value: compliance, prev: compliancePrev, diff: round1(compliance - compliancePrev) },
      session: { value: session, prev: sessionPrev, diff: session - sessionPrev },
      incidents: { value: incidents, prev: incidentsPrev, diff: incidents - incidentsPrev },
    },
    issues: issueRows(list, counts, seed),
  }
}

/* ── Scheduled report library (sample) ──────────────────────────────── */
export type Cadence = 'weekly' | 'monthly'
export type ReportNameKey = 'ops' | 'compliance' | 'shift' | 'fleet' | 'board'

export type ScheduledReport = {
  id: string
  nameKey: ReportNameKey
  site: SiteScope
  cadence: Cadence
  time: string
  email: string[]
  telegram: string[]
  lastSent: number | null
  active: boolean
}

export const scheduledReports: ScheduledReport[] = [
  { id: 'sr-ops', nameKey: 'ops', site: 'all', cadence: 'weekly', time: '07:00', email: ['ops@sinarlogam.co.id'], telegram: ['@sli_ops_bot'], lastSent: NOW - 2 * DAY, active: true },
  { id: 'sr-comp', nameKey: 'compliance', site: 'all', cadence: 'weekly', time: '08:30', email: ['policy@sinarlogam.co.id'], telegram: [], lastSent: NOW - 9 * DAY, active: true },
  { id: 'sr-shift', nameKey: 'shift', site: 'ckr', cadence: 'weekly', time: '06:30', email: ['ckr.sup@sinarlogam.co.id'], telegram: ['@sli_ckr_shift'], lastSent: NOW - 1 * DAY, active: true },
  { id: 'sr-fleet', nameKey: 'fleet', site: 'all', cadence: 'monthly', time: '09:00', email: ['it.asset@sinarlogam.co.id', 'finance@sinarlogam.co.id'], telegram: [], lastSent: NOW - 26 * DAY, active: true },
  { id: 'sr-board', nameKey: 'board', site: 'all', cadence: 'monthly', time: '16:00', email: ['coo@sinarlogam.co.id', 'plant.head@sinarlogam.co.id', 'hr@sinarlogam.co.id', 'finance@sinarlogam.co.id'], telegram: ['@sli_board'], lastSent: null, active: false },
]
