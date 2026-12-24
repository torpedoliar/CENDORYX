import {
  Activity, Bell, Building2, ChartColumn, Layers, Network, ScanLine, Globe, History, LayoutDashboard, LayoutGrid, Package, Palette, QrCode, ScrollText, Settings, ShieldCheck, Smartphone, Users,
  type LucideIcon,
} from 'lucide-react'
import type { SessionMode } from './AuthSession'
import type { ApiAdmin } from '../lib/api'
import { AUDIT_READ_ROLES, CUSTODY_READ_ROLES, ENROLLMENT_ISSUE_ROLES, PEOPLE_MANAGE_ROLES } from '../lib/roles'
import { INTERNAL_SCREENS } from '../lib/build'

export type NavItem = {
  to: string
  key: string
  icon: LucideIcon
  ready?: boolean
  search?: Record<string, string>
  matchPrefixes?: string[]
  /** Legacy / plain-language synonyms so global search keeps finding moved features. */
  keywords?: string[]
  /** If set, item is hidden in api mode unless the signed-in admin holds one of these roles. */
  requiresRoles?: ReadonlySet<string>
  /** If true, item is hidden in api mode unless admin.instance_admin is true. */
  requiresInstanceAdmin?: boolean
}

export const navSections: { key: string; items: NavItem[] }[] = [
  { key: 'menu', items: [
    { to: '/overview', key: 'overview', icon: LayoutDashboard, ready: true, matchPrefixes: ['/alerts'], keywords: ['beranda', 'home', 'ringkasan', 'overview', 'perlu tindakan', 'action', 'peringatan', 'alert', 'seat', 'jatah'] },
    { to: '/devices', key: 'devices', icon: Smartphone, ready: true, matchPrefixes: ['/enrollment', '/custody', '/operators'], keywords: ['hp', 'perangkat', 'device', 'devices', 'retire', 'lepas', 'wipe', 'hapus data', 'seat', 'jatah'] },
    { to: '/groups', key: 'groups', icon: Layers, ready: true, matchPrefixes: ['/apps', '/releases', '/web-filter', '/policies', '/kiosk'], keywords: ['grup', 'group', 'groups', 'kebijakan', 'policy', 'policies', 'kiosk', 'aturan', 'keamanan', 'security'] },
    { to: '/reports', key: 'reports', icon: ChartColumn, ready: true, matchPrefixes: ['/audit'], keywords: ['laporan', 'report', 'reports', 'pilot', 'csv', 'statistik'] },
    { to: '/settings', key: 'settings', icon: Settings, ready: true, matchPrefixes: ['/organization', '/health'], keywords: ['pengaturan', 'settings', 'server', 'spki', 'lisensi', 'license', 'seat', 'jatah'] },
  ] },
  { key: 'legacy', items: [
    { to: '/policies', key: 'policies', icon: ShieldCheck, ready: true, keywords: ['kebijakan', 'policy', 'aturan'] },
    { to: '/kiosk', key: 'kiosk', icon: LayoutGrid, ready: true, keywords: ['kiosk', 'launcher'] },
  ] },
  { key: 'internal', items: [
    { to: '/agent', key: 'agent', icon: ScanLine, ready: true },
    { to: '/partner', key: 'partner', icon: Network, ready: true },
    { to: '/design', key: 'design', icon: Palette, ready: true },
  ] },
]

/** Extra tab/sub-page entries searchable via Command Palette (Ctrl+K) without crowding the sidebar. */
export const subPageNavItems: NavItem[] = [
  { to: '/alerts', key: 'allAlerts', icon: Bell, ready: true, keywords: ['peringatan', 'alert', 'alerts', 'masalah', 'semua peringatan'] },
  { to: '/enrollment', key: 'enrollment', icon: QrCode, ready: true, keywords: ['enrollment', 'pendaftaran', 'tambah hp', 'add device', 'qr', 'adb', 'token', 'windows', 'spki', 'provision'], requiresRoles: ENROLLMENT_ISSUE_ROLES },
  { to: '/custody', key: 'custody', icon: History, ready: true, keywords: ['custody', 'serah terima', 'pemegang', 'shift', 'orang', 'people'], requiresRoles: CUSTODY_READ_ROLES },
  { to: '/operators', key: 'operators', icon: Users, ready: true, keywords: ['operator', 'operators', 'shift', 'orang', 'karyawan', 'people', 'pegawai'], requiresRoles: PEOPLE_MANAGE_ROLES },
  { to: '/apps', key: 'appCatalog', icon: Package, ready: true, keywords: ['aplikasi', 'app', 'apps', 'apk', 'katalog', 'releases', 'rilis', 'kiosk'] },
  { to: '/web-filter', key: 'webFilter', icon: Globe, ready: true, keywords: ['web filter', 'filter web', 'domain', 'situs', 'kebijakan', 'policy'] },
  { to: '/audit', key: 'audit', icon: ScrollText, ready: true, keywords: ['audit', 'log', 'riwayat aktivitas', 'activity'], requiresRoles: AUDIT_READ_ROLES },
  { to: '/organization', key: 'organization', icon: Building2, ready: true, keywords: ['organisasi', 'organization', 'lokasi', 'site', 'admin', 'perusahaan', '2fa'] },
  { to: '/settings', key: 'license', icon: ShieldCheck, ready: true, search: { tab: 'license' }, keywords: ['lisensi', 'license', 'seat', 'jatah', 'kode koneksi', 'aktivasi', 'retire', 'offline'] },
  { to: '/settings', key: 'server', icon: Settings, ready: true, search: { tab: 'server' }, keywords: ['server', 'spki', 'sertifikat', 'certificate', 'backup', 'restore', 'cadangan', 'apk', 'agent', 'smtp', 'telegram', 'jaringan', 'network'] },
  { to: '/health', key: 'health', icon: Activity, ready: true, keywords: ['kesehatan', 'health', 'spki', 'sertifikat', 'certificate', 'status', 'server'], requiresInstanceAdmin: true },
]

const INTERNAL_KEYS = new Set(['agent', 'partner', 'design'])
/** Simulator and style tile: developer and sample builds only. */
const DEV_ONLY_KEYS = new Set(['agent', 'design'])
const LEGACY_API_KEYS = new Set(['policies', 'kiosk'])

export function isNavActive(path: string, item: NavItem): boolean {
  const prefixes = [item.to, ...(item.matchPrefixes ?? [])]
  return prefixes.some((p) => path === p || path.startsWith(p + '/'))
}

export function visibleNavSections(mode: SessionMode) {
  if (mode !== 'api') {
    return INTERNAL_SCREENS ? navSections : navSections.map((s) => ({ ...s, items: s.items.filter((it) => !DEV_ONLY_KEYS.has(it.key)) }))
  }
  return navSections
    .map((s) => ({
      ...s,
      items: s.items.filter((it) => !INTERNAL_KEYS.has(it.key) && !LEGACY_API_KEYS.has(it.key)),
    }))
    .filter((s) => s.items.length > 0)
}

export function canAccessNavItem(item: NavItem, mode: SessionMode, admin: ApiAdmin | null): boolean {
  if (mode !== 'api') return true
  if (item.requiresInstanceAdmin && !admin?.instance_admin) return false
  if (item.requiresRoles && (!admin || !item.requiresRoles.has(admin.role))) return false
  return true
}

export function visibleNavItems(mode: SessionMode, admin: ApiAdmin | null = null) {
  const main = visibleNavSections(mode).flatMap((s) => s.items)
  return [...main, ...subPageNavItems].filter((it) => canAccessNavItem(it, mode, admin))
}

export const allNavItems = navSections.flatMap((s) => s.items)
