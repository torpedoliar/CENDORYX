import { DAY, HOUR } from './time'
import { NOW, devices, groups } from './data'

/* ── Enrollment tokens ──────────────────────────────────────────────── */
export type Token = {
  id: string; name: string; code: string; groupId: string; ssid: string; includePw: boolean
  server: string; createdAt: number; expiresAt: number | null; maxUses: number | null; uses: number; revoked: boolean
}
export const enrollServer = 'https://mdm.sli.co.id'
export const tokens: Token[] = [
  { id: 't1', name: 'Cikarang warehouse — November batch', code: 'CKR-WH-7Q4M', groupId: 'g-wh-ckr', ssid: 'SLI-CKR-OPS', includePw: true, server: enrollServer, createdAt: NOW - 6 * DAY, expiresAt: NOW + 24 * DAY, maxUses: 60, uses: 38, revoked: false },
  { id: 't2', name: 'Karawang Line 3 — replacements', code: 'KRW-L3-2HXP', groupId: 'g-l3-krw', ssid: 'SLI-KRW-OPS', includePw: true, server: enrollServer, createdAt: NOW - 2 * DAY, expiresAt: NOW + 5 * DAY, maxUses: 20, uses: 4, revoked: false },
  { id: 't3', name: 'Surabaya picking — pilot', code: 'SBY-PK-9KD2', groupId: 'g-pick-sby', ssid: 'SLI-SBY-DC', includePw: false, server: enrollServer, createdAt: NOW - 40 * DAY, expiresAt: NOW - 10 * DAY, maxUses: 30, uses: 30, revoked: false },
  { id: 't4', name: 'QC tablets', code: 'KRW-QC-4TN8', groupId: 'g-qc-krw', ssid: 'SLI-KRW-OPS', includePw: true, server: enrollServer, createdAt: NOW - 90 * DAY, expiresAt: null, maxUses: null, uses: 80, revoked: false },
  { id: 't5', name: 'Supervisor phones (old)', code: 'CKR-SV-1AB3', groupId: 'g-sup-ckr', ssid: 'SLI-CKR-OPS', includePw: true, server: enrollServer, createdAt: NOW - 120 * DAY, expiresAt: NOW + 60 * DAY, maxUses: 100, uses: 12, revoked: true },
]
export type TokenStatus = 'active' | 'expired' | 'exhausted' | 'revoked'
export function tokenStatus(t: Token): TokenStatus {
  if (t.revoked) return 'revoked'
  if (t.expiresAt !== null && t.expiresAt < NOW) return 'expired'
  if (t.maxUses !== null && t.uses >= t.maxUses) return 'exhausted'
  return 'active'
}
/** Android Device-Owner provisioning payload (shape follows the DevicePolicyManager extras). */
export function qrPayload(t: Token) {
  return {
    'android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME': 'io.cendoryx.agent/.AdminReceiver',
    'android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION': t.server + '/agent/cendoryx-agent-1.4.2.apk',
    'android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM': 'q3Vb0Ye1mJ8kF2xR7wN4cT6pL9sA5dH0gK1zU8iO3eM',
    'android.app.extra.PROVISIONING_WIFI_SSID': t.ssid,
    ...(t.includePw ? { 'android.app.extra.PROVISIONING_WIFI_PASSWORD': '••••••••', 'android.app.extra.PROVISIONING_WIFI_SECURITY_TYPE': 'WPA' } : {}),
    'android.app.extra.PROVISIONING_SKIP_ENCRYPTION': false,
    'android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE': { server: t.server, token: t.code },
  }
}
/** Devices recently enrolled through a token (mock: newest devices in the target group). */
export function recentEnrolled(t: Token, n = 5) {
  return devices.filter((d) => d.groupId === t.groupId).sort((a, b) => b.enrolledAt - a.enrolledAt).slice(0, n).map((d, i) => ({ d, at: NOW - (i * 7 + 3) * HOUR }))
}
export const enrollGroups = groups
