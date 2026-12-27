/** Pure rules behind the bell: what a group is, where it leads, how it is counted and dated. */
import type { ApiNotificationGroup } from './api'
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
  label: 'device' | 'devices' | 'license' | 'server' | 'operators' | 'enrollment' | 'alerts'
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
