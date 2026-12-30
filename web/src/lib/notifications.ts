/** Pure rules behind the bell: what a group is, where it leads, how it is counted and dated. */
import type { ApiInstanceUpdatesResponse, ApiNotificationGroup } from './api'
import { ENROLLMENT_ISSUE_ROLES, PEOPLE_MANAGE_ROLES } from './roles'

export type Category = 'device' | 'people' | 'license' | 'server' | 'other'
export type Tab = 'all' | 'action' | 'device' | 'license' | 'server'
/** `ops` is the "license & server" count box; it has no tab of its own. */
export type Filter = Tab | 'ops'
export const TABS: Tab[] = ['all', 'action', 'device', 'license', 'server']

const KINDS = {
  'device.wipe_failed': 'wipeFailed',
  'device.geofence': 'geofence',
  'device.offline': 'offline',
  'device.battery_low': 'battery',
  'device.storage_low': 'storage',
  'operator.unknown': 'operatorUnknown',
  'shift.not_shared_mode': 'notShared',
  'license.server_unreachable': 'licenseUnreachable',
  'license.set_conflict': 'licenseConflict',
  'license.v2_grace_forfeited': 'licenseForfeited',
  'license.package_expiring': 'packageExpiring',
  'license.package_expired': 'packageExpired',
  'license.package_voided': 'packageVoided',
  'backup.failed': 'backupFailed',
  update_run: 'updateFailed',
  'update.available': 'updateAvailable',
  'update.overdue_30': 'updateOverdue30',
  'update.overdue_60': 'updateOverdue60',
  'update.security': 'updateSecurity',
  'update.unsupported': 'updateUnsupported',
  'update.not_started': 'updateNotStarted',
  remote_task_execution: 'remoteTask',
  enrollment_rejection: 'enrollment',
} as const

export type Kind = (typeof KINDS)[keyof typeof KINDS] | 'unknown'

export function kindOf(type: string): Kind {
  const exact = (KINDS as Record<string, Kind>)[type]
  if (exact) return exact
  // The three non-alert sources have no settled type string, so match them by family.
  if (/^update/.test(type)) return 'updateFailed'
  if (/remote_task/.test(type)) return 'remoteTask'
  if (/^enrollment/.test(type)) return 'enrollment'
  return 'unknown'
}

export function categoryOf(type: string): Category {
  if (/^(device\.|enrollment)/.test(type)) return 'device'
  if (/^(operator\.|shift\.)/.test(type)) return 'people'
  if (/^license\./.test(type)) return 'license'
  if (/^(backup\.|update)|remote_task/.test(type)) return 'server'
  return 'other'
}

export function inFilter(g: ApiNotificationGroup, f: Filter): boolean {
  const c = categoryOf(g.type)
  if (f === 'all') return true
  if (f === 'action') return g.severity !== 'info'
  if (f === 'device') return c === 'device' || c === 'people'
  if (f === 'ops') return c === 'license' || c === 'server'
  return c === f
}

export function tally(groups: ApiNotificationGroup[]): Record<Filter, number> {
  const n = (f: Filter) => groups.filter((g) => inFilter(g, f)).length
  return { all: groups.length, action: n('action'), device: n('device'), license: n('license'), server: n('server'), ops: n('ops') }
}

export type Destination = {
  link:
    | { to: '/devices/$deviceId'; params: { deviceId: string } }
    | { to: '/alerts'; search: { type?: string; site?: string } }
    | { to: '/settings'; search: { tab: 'license' | 'server'; panel?: 'backup' | 'updates' } }
    | { to: '/operators' | '/enrollment' }
  /** `data-spot` names to highlight on arrival, best first. */
  spot: string[]
  /** i18n key under `notifications.go.`. */
  label: 'device' | 'devices' | 'license' | 'server' | 'update' | 'operators' | 'enrollment' | 'alerts'
}

/** Who is looking; null in demo mode, which sees everything. */
export type Viewer = { role: string; instanceAdmin: boolean } | null

/** null when the page would show this viewer nothing: the card then has no destination. */
export function destinationFor(g: ApiNotificationGroup, viewer: Viewer): Destination | null {
  const kind = kindOf(g.type)
  const category = categoryOf(g.type)
  if (category === 'license') return { link: { to: '/settings', search: { tab: 'license' } }, spot: ['license'], label: 'license' }
  if (category === 'server') {
    // InstanceSettingsCard and CentralTasksPanel render for instance admins only.
    if (viewer && !viewer.instanceAdmin) return null
    const panel = kind === 'backupFailed' ? 'backup' : kind === 'updateFailed' ? 'updates' : undefined
    // Update reminders open the update screen itself; the rest of the server card keeps its name.
    if (panel === 'updates' || kindOf(g.type).startsWith('update')) {
      return { link: { to: '/settings', search: { tab: 'server', panel: 'updates' } }, spot: ['instance'], label: 'update' }
    }
    return { link: { to: '/settings', search: { tab: 'server', panel } }, spot: [panel ? 'instance' : 'tasks'], label: 'server' }
  }
  if (kind === 'enrollment') {
    return viewer && !ENROLLMENT_ISSUE_ROLES.has(viewer.role) ? null : { link: { to: '/enrollment' }, spot: ['enrollment'], label: 'enrollment' }
  }

  const alerts: Destination = {
    link: { to: '/alerts', search: kind === 'unknown' ? {} : { type: g.type, site: g.site?.id } },
    spot: ['alerts'],
    label: g.count > 1 ? 'devices' : 'alerts',
  }
  if (kind === 'unknown' || g.count > 1) return alerts
  if (kind === 'operatorUnknown' && (!viewer || PEOPLE_MANAGE_ROLES.has(viewer.role))) {
    return { link: { to: '/operators' }, spot: ['operators'], label: 'operators' }
  }
  const deviceId = g.subject?.device_id
  if (!deviceId) return alerts
  return {
    link: { to: '/devices/$deviceId', params: { deviceId } },
    spot: kind === 'geofence' ? ['location', 'device'] : ['device'],
    label: 'device',
  }
}

/** Calendar day in the dashboard's zone (lib/format.ts), as YYYY-MM-DD. */
export const dayKey = (ms: number) =>
  new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Jakarta', year: 'numeric', month: '2-digit', day: '2-digit' }).format(ms)

export type DaySection = { day: string; rel: 'today' | 'yesterday' | 'date'; at: number; items: ApiNotificationGroup[] }

export function groupByDay(groups: ApiNotificationGroup[], now: number): DaySection[] {
  const today = dayKey(now)
  const yesterday = dayKey(now - 86_400_000)
  const out: DaySection[] = []
  for (const g of [...groups].sort((a, b) => Date.parse(b.latest_at) - Date.parse(a.latest_at))) {
    const at = Date.parse(g.latest_at)
    const day = dayKey(at)
    let section = out[out.length - 1]
    if (section?.day !== day) {
      section = { day, rel: day === today ? 'today' : day === yesterday ? 'yesterday' : 'date', at, items: [] }
      out.push(section)
    }
    section.items.push(g)
  }
  return out
}


/* ── Guided update: where the update screen stands (contract 0.6.0) ─── */

/** The four phases the stepper shows, and the local screens outside it. */
export type UpdatePhase =
  | { k: 'new' }
  | { k: 'check' }
  | { k: 'time' }
  | { k: 'scheduled'; approval: NonNullable<ApiInstanceUpdatesResponse['approval']> }
  | { k: 'run'; to: string; step: string; step_at?: string; started_at?: string }
  | { k: 'result'; result: NonNullable<ApiInstanceUpdatesResponse['last_result']> }
  | { k: 'upload' }
  | { k: 'verifying' }
  | { k: 'staged' }
  | { k: 'rejected' }
  | { k: 'waiting' }

/** The five steps of an update run, in order (contract 1.5). */
export const UPDATE_STEPS: readonly string[] = ['verify', 'backup', 'install', 'migrate', 'check']

/** "Menunggu terlalu lama" appears at 30 minutes (contract 1.5); no minute estimate is shown before. */
export const WAIT_LONG_MS = 30 * 60_000

/** Server time is more than 5 minutes away from the browser clock (contract 4, offline schedules). */
export function clockSkewed(u: ApiInstanceUpdatesResponse | null | undefined, browserNow = Date.now()): boolean {
  const t = u?.server_time ? Date.parse(u.server_time) : NaN
  return Number.isFinite(t) && Math.abs(t - browserNow) > 5 * 60_000
}

/** A "now" approval is due at once: the scheduler has not claimed it yet, but it starts now. */
export function approvalDue(u: ApiInstanceUpdatesResponse | null | undefined): boolean {
  const a = u?.approval
  if (!a || a.status !== 'scheduled') return false
  const start = Date.parse(a.start_at)
  const now = u?.server_time ? Date.parse(u.server_time) : Date.now()
  return Number.isFinite(start) && Number.isFinite(now) && start <= now + 2000
}

/** Where the panel should show the admin, from what the server last said. */
export function updatePhase(u: ApiInstanceUpdatesResponse): UpdatePhase {
  const a = u.approval
  if (a && a.status === 'starting') return { k: 'run', to: a.version, step: 'verify', started_at: a.start_at }
  if (u.run) return { k: 'run', to: u.run.to_version, step: u.run.step || 'verify', step_at: u.run.step_at ?? undefined, started_at: u.run.started_at ?? undefined }
  if (a && a.status === 'scheduled') {
    if (approvalDue(u)) return { k: 'run', to: a.version, step: 'verify', started_at: a.start_at }
    return { k: 'scheduled', approval: a }
  }
  // 'started' stays on the record after the updater ends; only without a result yet does it still mean running.
  if (a && a.status === 'started' && !u.last_result) return { k: 'run', to: a.version, step: 'install', started_at: a.start_at }
  if (u.last_result) return { k: 'result', result: u.last_result }
  return { k: 'new' }
}

/** The Beranda banner asks again only while something is moving: a schedule or a run. */
export const updateBannerPolls = (b: UpdateBanner | null): boolean => !!b && (b.kind === 'scheduled' || b.kind === 'running')

/** What Beranda says about an update, or null when there is nothing worth a banner. */
export type UpdateBanner =
  | { kind: 'offer'; level: string; security: boolean; days: number; version: string; supported: boolean }
  | { kind: 'scheduled'; version: string; start_at: string; deadline_at: string; timezone: string }
  | { kind: 'running'; version: string }
  | { kind: 'result'; result: NonNullable<ApiInstanceUpdatesResponse['last_result']> }

/** Result kinds from which the admin may go on to the next offer or an offline file (help waits for the provider). */
export const RESULT_CONTINUABLE: ReadonlyArray<string> = ['ok', 'not_started', 'restored', 'check']

/** Whether a finished result may offer the way to the next release / "Server has no internet?". Never after
 * `help` (the admin must contact the provider first) and never while a schedule or a run is active. */
export const resultCanContinue = (u: Pick<ApiInstanceUpdatesResponse, 'last_result' | 'approval' | 'run'> | null | undefined): boolean => {
  const r = u?.last_result
  if (!r || !RESULT_CONTINUABLE.includes(r.kind || '')) return false
  const a = u?.approval
  return !(u?.run || (a && (a.status === 'scheduled' || a.status === 'starting')))
}

export function updateBanner(u: ApiInstanceUpdatesResponse | null | undefined): UpdateBanner | null {
  if (!u) return null
  const p = updatePhase(u)
  if (p.k === 'run') return { kind: 'running', version: p.to }
  if (p.k === 'scheduled') {
    return { kind: 'scheduled', version: p.approval.version, start_at: p.approval.start_at, deadline_at: p.approval.deadline_at, timezone: p.approval.timezone }
  }
  if (p.k === 'result') return { kind: 'result', result: p.result }
  if (u.offer) {
    return { kind: 'offer', level: u.offer.level, security: u.offer.security, days: u.offer.days || 0, version: u.offer.version, supported: u.supported !== false }
  }
  return null
}
