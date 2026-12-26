import type { ApiLicense } from './api'

/**
 * The license states this build can reason about. Anything else — including `unavailable`
 * and a state a newer server invented — is treated as unknown: the server could not vouch
 * for it, so the dashboard must not assume a write is allowed.
 */
export const KNOWN_LICENSE_STATES: ReadonlySet<string> = new Set(['valid', 'grace', 'expired', 'revoked', 'invalid', 'unlicensed', 'none'])

/** 'unknown' when the answer is not authoritative; otherwise 'readonly' or 'ok'. */
export function licenseWriteState(license: ApiLicense | null, unread: boolean): 'ok' | 'readonly' | 'unknown' {
  if (unread || license == null || !KNOWN_LICENSE_STATES.has(license.state)) return 'unknown'
  return license.writes_blocked ? 'readonly' : 'ok'
}

/** Phase 2 strict-unlicensed blocks new enrollments even though the dashboard stays writable. */
export function licenseBlocksEnrollment(license: ApiLicense | null): boolean {
  return Boolean(license?.strict_unlicensed && license.state === 'unlicensed')
}

/** A license in force with every device seat taken: an enrollment would be refused (403). */
export function seatsFull(license: ApiLicense | null): boolean {
  if (!license || (license.state !== 'valid' && license.state !== 'grace')) return false
  return (license.seats ?? 0) > 0 && (license.devices_used ?? 0) >= (license.seats ?? 0)
}
