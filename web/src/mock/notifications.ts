/** Demo-mode bell content, counted from the sample fleet so it agrees with the sample /alerts. */
import type { ApiNotificationGroup, ApiNotifications } from '../lib/api'
import { devices, siteById, type Device } from './data'
import { DAY, HOUR, MIN } from './time'

export function sampleNotifications(now: number): { active: ApiNotifications; resolved: ApiNotifications } {
  const groups: ApiNotificationGroup[] = []
  const fleet = (type: string, match: (d: Device) => boolean, ages: number[]) => {
    Object.values(siteById).forEach((site, i) => {
      const hit = devices.filter((d) => d.siteId === site.id && match(d))
      if (hit.length === 0 || ages[i] === undefined) return
      groups.push({
        key: `${type}:${site.id}`, type, severity: 'warning', count: hit.length,
        latest_at: new Date(now - ages[i]).toISOString(), unread: ages[i] < DAY,
        site: { id: site.id, name: site.name },
        subject: hit.length === 1 ? { device_id: hit[0].id, name: hit[0].id } : null,
      })
    })
  }
  fleet('device.offline', (d) => d.status === 'offline', [4 * MIN, 25 * MIN, DAY + HOUR])
  fleet('device.battery_low', (d) => d.issues.includes('low_battery'), [2 * HOUR, DAY + 3 * HOUR])
  fleet('device.storage_low', (d) => d.issues.includes('storage_low'), [3 * DAY])
  const plain = (type: string, severity: ApiNotificationGroup['severity'], age: number): ApiNotificationGroup =>
    ({ key: type, type, severity, count: 1, latest_at: new Date(now - age).toISOString(), unread: age < DAY })
  groups.push(plain('backup.failed', 'critical', 50 * MIN), plain('license.package_expiring', 'warning', DAY + 2 * HOUR))

  const list = (items: ApiNotificationGroup[]): ApiNotifications =>
    ({ generated_at: new Date(now).toISOString(), unread: items.filter((g) => g.unread).length, truncated: false, groups: items })
  return { active: list(groups), resolved: list([{ ...plain('license.server_unreachable', 'critical', 2 * DAY), unread: false }]) }
}
