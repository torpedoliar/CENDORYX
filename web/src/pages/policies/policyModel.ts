export type Lock = 'none' | 'pin' | 'password'
export type PolicyDraft = {
  lock: Lock; minLen: number
  camera: boolean; screenshot: boolean; usb: boolean; bluetooth: boolean; dev: boolean; reset: boolean; statusBar: boolean; safeBoot: boolean
  apps: 'allowlist' | 'blocklist'
  web: 'off' | 'allowlist' | 'categories'; domains: number; cats: string[]; privateDns: boolean
  kiosk: string | null; kioskInfo: boolean
  location: number // 0 = off
  updates: 'auto' | 'window' | 'postpone'; window: [string, string]
}
/** true = allowed. Restrictions are stored as "allowed?" so the UI reads naturally. */
export const draftByPolicy: Record<string, PolicyDraft> = {
  'p-scan': { lock: 'none', minLen: 4, camera: true, screenshot: false, usb: false, bluetooth: true, dev: false, reset: false, statusBar: false, safeBoot: false, apps: 'allowlist', web: 'allowlist', domains: 4, cats: [], privateDns: true, kiosk: 'k-wh', kioskInfo: true, location: 15, updates: 'window', window: ['02:00', '04:00'] },
  'p-line': { lock: 'none', minLen: 4, camera: false, screenshot: false, usb: false, bluetooth: false, dev: false, reset: false, statusBar: false, safeBoot: false, apps: 'allowlist', web: 'off', domains: 0, cats: [], privateDns: true, kiosk: 'k-line', kioskInfo: true, location: 0, updates: 'window', window: ['22:30', '23:30'] },
  'p-sup': { lock: 'pin', minLen: 6, camera: true, screenshot: true, usb: false, bluetooth: true, dev: false, reset: true, statusBar: true, safeBoot: false, apps: 'blocklist', web: 'categories', domains: 0, cats: ['gambling', 'adult', 'streaming'], privateDns: true, kiosk: null, kioskInfo: false, location: 30, updates: 'auto', window: ['02:00', '04:00'] },
  'p-qc': { lock: 'none', minLen: 4, camera: true, screenshot: false, usb: false, bluetooth: true, dev: false, reset: false, statusBar: false, safeBoot: false, apps: 'allowlist', web: 'allowlist', domains: 6, cats: [], privateDns: true, kiosk: 'k-qc', kioskInfo: true, location: 0, updates: 'window', window: ['02:00', '04:00'] },
  'p-veh': { lock: 'none', minLen: 4, camera: false, screenshot: false, usb: false, bluetooth: true, dev: false, reset: false, statusBar: false, safeBoot: false, apps: 'allowlist', web: 'off', domains: 0, cats: [], privateDns: true, kiosk: 'k-wh', kioskInfo: true, location: 5, updates: 'postpone', window: ['02:00', '04:00'] },
}
/** Minimum Android API level for features that are not available on every supported device (minSdk 26). */
export const minApi: Partial<Record<keyof PolicyDraft, { api: number; android: string }>> = {
  privateDns: { api: 29, android: '10' },
  kioskInfo: { api: 28, android: '9' },
}
export const CATS = ['gambling', 'adult', 'streaming', 'social', 'games'] as const

export function diffCount(a: PolicyDraft, b: PolicyDraft) {
  return (Object.keys(a) as (keyof PolicyDraft)[]).filter((k) => JSON.stringify(a[k]) !== JSON.stringify(b[k])).length
}
