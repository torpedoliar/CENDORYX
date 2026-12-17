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
