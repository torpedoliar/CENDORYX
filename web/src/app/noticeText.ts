/** How a notification group reads and looks. Shared by the bell and the home page. */
import type { TFunction } from 'i18next'
import {
  BatteryLow, BellRing, CalendarClock, CircleArrowUp, ClipboardCheck, Clock, CloudOff, DatabaseBackup, HardDrive, KeyRound, MapPinOff,
  PackageX, ShieldAlert, Smartphone, UserX, Users, WifiOff, type LucideIcon,
} from 'lucide-react'
import { shortId, type ApiNotificationGroup } from '../lib/api'
import { fmtDateTime, fmtNum } from '../lib/format'
import { kindOf, type Kind } from '../lib/notifications'

export const noticeIcon: Record<Kind, LucideIcon> = {
  wipeFailed: ShieldAlert, geofence: MapPinOff, offline: WifiOff, battery: BatteryLow, storage: HardDrive,
  operatorUnknown: UserX, notShared: Users,
  licenseUnreachable: CloudOff, licenseConflict: KeyRound, licenseForfeited: KeyRound,
  packageExpiring: CalendarClock, packageExpired: CalendarClock, packageVoided: PackageX,
  backupFailed: DatabaseBackup, updateFailed: PackageX, remoteTask: ClipboardCheck,
  updateAvailable: CircleArrowUp, updateOverdue30: Clock, updateOverdue60: Clock, updateSecurity: ShieldAlert, updateUnsupported: Clock, updateNotStarted: Clock,
  enrollment: Smartphone, unknown: BellRing,
}

export function noticeTitle(t: TFunction, g: ApiNotificationGroup) {
  return t(`notifications.title.${kindOf(g.type)}.${g.count > 1 ? 'many' : 'one'}`, { n: fmtNum(g.count) })
}

/** The phone (when there is only one) and the site it is about. */
export function noticeWhere(g: ApiNotificationGroup) {
  // A phone without a serial number is named by its id on the server: show the short form.
  const phone = g.subject?.name && g.subject.name === g.subject.device_id ? shortId(g.subject.name) : g.subject?.name
  return [g.count === 1 ? phone : null, g.site?.name].filter(Boolean).join(' · ')
}

export function noticeDeadline(t: TFunction, g: ApiNotificationGroup) {
  return g.expires_at ? t('notifications.answerBy', { time: fmtDateTime(Date.parse(g.expires_at)) }) : ''
}
