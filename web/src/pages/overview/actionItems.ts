import type { ApiAlert, ApiDevice, ApiGroup, ApiInstanceHealth, ApiLicense, ApiPolicy } from '../../lib/api'
import { KNOWN_LICENSE_STATES } from '../../lib/licenseReadiness'

/** A source that answered, failed (`failed`), or has not answered yet (`null`). */
export type Source<T> = T | { failed: unknown } | null

export type ActionTarget =
  | { to: '/devices' | '/alerts' | '/groups' }
  | { to: '/devices/$deviceId'; params: { deviceId: string } }
  | { to: '/groups/$groupId'; params: { groupId: string } }
  | { to: '/settings'; search: { tab: 'license' | 'server' } }

export type ActionItem = {
  id: string
  tone: 'danger' | 'warn' | 'unknown'
  /** i18n keys under `todo.` for the problem, its consequence and the button. */
  title: string
  effect: string
  button: string
  vars?: Record<string, string | number>
  /** Absent only for unchecked sources, whose button reloads instead. */
  target?: ActionTarget
  error?: unknown
  testId?: string
}

export type ActionSources = {
  license: Source<ApiLicense>
  devices: Source<{ list: ApiDevice[]; partial: boolean }>
  alerts: Source<ApiAlert[]>
  policies: Source<ApiPolicy[]>
  groups: ApiGroup[]
  /** `undefined` when the signed-in admin may not read backups. */
  health: Source<ApiInstanceHealth> | undefined
  instanceAdmin: boolean
}

export const isFailed = <T,>(s: Source<T> | undefined): s is { failed: unknown } =>
  typeof s === 'object' && s !== null && 'failed' in s

const unchecked = (id: string, error: unknown, testId?: string): ActionItem => ({
  id: 'unchecked-' + id, tone: 'unknown', title: `unchecked.${id}`, effect: `unchecked.${id}Effect`, button: 'retry', error, testId,
})

function licenseItems(license: Source<ApiLicense>, instanceAdmin: boolean): ActionItem[] {
  if (license === null) return []
  if (isFailed(license)) return [unchecked('license', license.failed, 'onboarding-license-unknown')]
  // An unavailable or unrecognised state is not "fine": the server could not vouch for it.
  if (!KNOWN_LICENSE_STATES.has(license.state)) return [unchecked('license', undefined, 'onboarding-license-unknown')]

  const settings = {
    target: { to: '/settings', search: { tab: 'license' } } as ActionTarget,
    button: instanceAdmin ? 'manageLicense' : 'viewLicense',
  }
  const item = (id: string, tone: ActionItem['tone'], testId?: string, vars?: ActionItem['vars']): ActionItem =>
    ({ id, tone, title: `license.${id}`, effect: `license.${id}Effect`, testId, vars, ...settings })

  const out: ActionItem[] = []
  if (license.over_capacity) {
    const id = license.writes_blocked ? 'overBlocked' : 'over'
    out.push({ ...item(id, 'danger', license.writes_blocked ? 'onboarding-license-readonly' : undefined), target: { to: '/devices' }, button: 'viewDevices' })
  } else if (license.writes_blocked || license.state === 'expired') {
    const id = license.state === 'revoked' ? 'revoked' : license.state === 'invalid' ? 'invalid' : license.state === 'expired' ? 'expired' : 'blocked'
    out.push(item(id, 'danger', license.writes_blocked ? 'onboarding-license-readonly' : undefined))
  } else if (license.state === 'revoked' || license.state === 'invalid') {
    out.push(item(license.state, 'danger'))
  } else if (license.state === 'unlicensed') {
    out.push(license.strict_unlicensed
      ? item('required', 'danger', 'onboarding-license-required')
      : item('unlicensed', 'warn', 'onboarding-license-warning'))
  } else if (license.state === 'grace') {
    out.push(item('grace', 'warn', 'onboarding-license-warning'))
  } else if (license.legacy_v1) {
    out.push(item('legacy', 'warn', 'onboarding-license-warning'))
  }

  if (license.state === 'valid') {
    const days = (license.reminders ?? [])
      .filter((r) => r.kind === 'expiring')
      .map((r) => r.days_left ?? r.threshold_days)
      .filter((d): d is number => typeof d === 'number')
    if (days.length > 0) out.push(item('expiring', 'warn', undefined, { days: Math.min(...days) }))
  }
  if (typeof license.checkin_stale_days === 'number' && license.checkin_stale_days > 14) {
    out.push(item('stale', 'warn', undefined, { days: license.checkin_stale_days }))
  } else if (license.checkin_never && license.configured && license.state !== 'none' && license.state !== 'unlicensed') {
    out.push(item('never', 'warn'))
  }
  return out
}

/** Turns what the API reports today into "one problem, one consequence, one button" rows. */
export function buildActionItems(s: ActionSources): ActionItem[] {
  const out = licenseItems(s.license, s.instanceAdmin)

  if (isFailed(s.devices)) out.push(unchecked('devices', s.devices.failed))
  else if (s.devices) {
    const off = s.devices.list.filter((d) => d.connection_state === 'offline')
    if (off.length === 1 && !s.devices.partial) {
      const d = off[0]
      out.push({ id: 'offline', tone: 'warn', title: 'offlineOne', effect: 'offlineEffect', button: 'viewDevice', vars: { name: d.name || d.serial_number || d.id }, target: { to: '/devices/$deviceId', params: { deviceId: d.id } } })
    } else if (off.length > 0) {
      out.push({ id: 'offline', tone: 'warn', title: s.devices.partial ? 'offlineAtLeast' : 'offlineMany', effect: 'offlineEffect', button: 'viewDevices', vars: { n: off.length }, target: { to: '/devices' } })
    } else if (s.devices.partial) {
      // Only part of the fleet was read, so "nothing offline" is not proven.
      out.push(unchecked('devices', undefined))
    }
  }

  if (isFailed(s.alerts)) out.push(unchecked('alerts', s.alerts.failed))
  else if (s.alerts && s.alerts.length > 0) {
    out.push({
      id: 'alerts',
      tone: s.alerts.some((a) => a.severity === 'critical') ? 'danger' : 'warn',
      title: s.alerts.length >= 100 ? 'alertsAtLeast' : 'alerts', effect: 'alertsEffect', button: 'viewAlerts',
      vars: { n: s.alerts.length }, target: { to: '/alerts' },
    })
  }

  if (isFailed(s.health)) out.push(unchecked('backup', s.health.failed))
  else if (s.health?.last_backup?.status === 'failed') {
    out.push({ id: 'backup', tone: 'danger', title: 'backup', effect: 'backupEffect', button: 'openBackup', target: { to: '/settings', search: { tab: 'server' } } })
  }

  if (isFailed(s.policies)) out.push(unchecked('policies', s.policies.failed))
  else if (s.policies) {
    const drafts = s.policies.filter((p) => p.has_draft)
    if (drafts.length === 1) {
      const group = s.groups.find((g) => g.id === drafts[0].group_id)
      out.push({ id: 'draft', tone: 'warn', title: 'draftOne', effect: 'draftEffect', button: 'openGroup', vars: { name: group?.name ?? drafts[0].name }, target: { to: '/groups/$groupId', params: { groupId: drafts[0].group_id } } })
    } else if (drafts.length > 1) {
      out.push({ id: 'draft', tone: 'warn', title: 'draftMany', effect: 'draftEffect', button: 'viewGroups', vars: { n: drafts.length }, target: { to: '/groups' } })
    }
  }

  const order = { danger: 0, warn: 1, unknown: 2 }
  return out.sort((a, b) => order[a.tone] - order[b.tone])
}

/** True while any source has not answered, so the card must not claim that all is well. */
export function actionsPending(s: ActionSources): boolean {
  return s.license === null || s.devices === null || s.alerts === null || s.policies === null || s.health === null
}
