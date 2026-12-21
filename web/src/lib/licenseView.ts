import type { ApiLicense } from './api'

/** The card's presentation status: the four owner-approved statuses plus Not connected. */
export type LicenseView = 'active' | 'pending' | 'revoked' | 'expired' | 'invalid' | 'none' | 'error'

/**
 * Maps GET /v1/license to a card status. "Pending" is a connected installation without a
 * license yet (phase 1 pull delivery); grace stays "active" (the card adds a note).
 */
export function licenseView(license: ApiLicense | null, failed: boolean): LicenseView | 'loading' {
  if (!license) return failed ? 'error' : 'loading'
  switch (license.state) {
    case 'valid':
    case 'grace': return 'active'
    case 'expired': return 'expired'
    case 'revoked': return 'revoked'
    case 'invalid': return 'invalid'
    case 'unavailable': return 'error'
    default: return license.server_url ? 'pending' : 'none'
  }
}

/** Whole days until an ISO date, negative once passed; null for a missing/invalid date. */
export function daysUntil(iso: string | undefined, now = Date.now()): number | null {
  const t = iso ? Date.parse(iso) : NaN
  return Number.isNaN(t) ? null : Math.ceil((t - now) / 86400000)
}

/** Formats API check_in_interval_seconds into whole minutes or hours for UI copy. */
export function checkInIntervalParts(seconds: number | undefined): { unit: 'minutes' | 'hours'; count: number } | null {
  if (!seconds || !Number.isFinite(seconds) || seconds <= 0) return null
  if (seconds < 3600) return { unit: 'minutes', count: Math.max(1, Math.round(seconds / 60)) }
  return { unit: 'hours', count: Math.max(1, Math.round(seconds / 3600)) }
}

const REMINDER_DISMISS_PREFIX = 'cendoryx.licenseReminderDismiss.'

function dayKey(now = Date.now()): string {
  return new Date(now).toISOString().slice(0, 10)
}

export function isReminderDismissedToday(id: string, storage: Pick<Storage, 'getItem'> | null | undefined, now = Date.now()): boolean {
  if (!storage || !id) return false
  try {
    return storage.getItem(REMINDER_DISMISS_PREFIX + id) === dayKey(now)
  } catch {
    return false
  }
}

export function dismissReminderToday(id: string, storage: Pick<Storage, 'setItem'> | null | undefined, now = Date.now()): void {
  if (!storage || !id) return
  try {
    storage.setItem(REMINDER_DISMISS_PREFIX + id, dayKey(now))
  } catch {
    /* ignore storage quota failures */
  }
}

export function isLegacyV2Grace(license: ApiLicense | null): boolean {
  return Boolean(license && license.state === 'grace' && license.legacy_v2 !== false && (license.format_version ?? 2) < 3)
}
