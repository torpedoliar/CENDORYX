import type { ApiLicensePackage } from './api'

// The combined end date is the first package to end. When another counted package runs
// longer, say which is which, so renewing one package does not look like it failed.
export function expirySplit(packages: ApiLicensePackage[] = []) {
  const counted = packages.filter((p) => p.counted)
  const day = (p: ApiLicensePackage) => (p.expires_at ? new Date(p.expires_at).toDateString() : '')
  const dated = counted.filter((p) => p.expires_at).sort((a, b) => Date.parse(a.expires_at!) - Date.parse(b.expires_at!))
  if (!dated.length) return null
  const ending = counted.filter((p) => day(p) === day(dated[0]))
  const later = counted.filter((p) => day(p) !== day(dated[0]))
  return later.length ? { ending, later } : null
}
