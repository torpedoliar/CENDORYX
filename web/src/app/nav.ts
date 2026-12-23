import {
  Activity, Bell, Building2, ChartColumn, Layers, Network, ScanLine, Globe, History, LayoutDashboard, LayoutGrid, Package, Palette, QrCode, ScrollText, Settings, ShieldCheck, Smartphone, Users,
  type LucideIcon,
} from 'lucide-react'
import type { SessionMode } from './AuthSession'

export type NavItem = {
  to: string
  key: string
  icon: LucideIcon
  ready?: boolean
  search?: Record<string, string>
  matchPrefixes?: string[]
}

export const navSections: { key: string; items: NavItem[] }[] = [
  { key: 'menu', items: [
    { to: '/overview', key: 'overview', icon: LayoutDashboard, ready: true, matchPrefixes: ['/alerts'] },
    { to: '/devices', key: 'devices', icon: Smartphone, ready: true, matchPrefixes: ['/enrollment', '/custody', '/operators'] },
    { to: '/groups', key: 'groups', icon: Layers, ready: true, matchPrefixes: ['/apps', '/releases', '/web-filter', '/policies', '/kiosk'] },
    { to: '/reports', key: 'reports', icon: ChartColumn, ready: true, matchPrefixes: ['/audit'] },
    { to: '/settings', key: 'settings', icon: Settings, ready: true, matchPrefixes: ['/organization', '/health'] },
  ] },
  { key: 'legacy', items: [
    { to: '/policies', key: 'policies', icon: ShieldCheck, ready: true },
    { to: '/kiosk', key: 'kiosk', icon: LayoutGrid, ready: true },
  ] },
  { key: 'internal', items: [
    { to: '/agent', key: 'agent', icon: ScanLine, ready: true },
    { to: '/partner', key: 'partner', icon: Network, ready: true },
    { to: '/design', key: 'design', icon: Palette, ready: true },
  ] },
]

/** Extra tab/sub-page entries searchable via Command Palette (Ctrl+K) without crowding the sidebar. */
export const subPageNavItems: NavItem[] = [
  { to: '/alerts', key: 'allAlerts', icon: Bell, ready: true },
  { to: '/enrollment', key: 'enrollment', icon: QrCode, ready: true },
  { to: '/custody', key: 'custody', icon: History, ready: true },
  { to: '/operators', key: 'operators', icon: Users, ready: true },
  { to: '/apps', key: 'appCatalog', icon: Package, ready: true },
  { to: '/web-filter', key: 'webFilter', icon: Globe, ready: true },
  { to: '/audit', key: 'audit', icon: ScrollText, ready: true },
  { to: '/organization', key: 'organization', icon: Building2, ready: true },
  { to: '/settings', key: 'license', icon: ShieldCheck, ready: true, search: { tab: 'license' } },
  { to: '/settings', key: 'server', icon: Settings, ready: true, search: { tab: 'server' } },
  { to: '/health', key: 'health', icon: Activity, ready: true },
]

const INTERNAL_KEYS = new Set(['agent', 'partner', 'design'])
const LEGACY_API_KEYS = new Set(['policies', 'kiosk'])

export function isNavActive(path: string, item: NavItem): boolean {
  const prefixes = [item.to, ...(item.matchPrefixes ?? [])]
  return prefixes.some((p) => path === p || path.startsWith(p + '/'))
}

export function visibleNavSections(mode: SessionMode) {
  if (mode !== 'api') return navSections
  return navSections
    .map((s) => ({
      ...s,
      items: s.items.filter((it) => !INTERNAL_KEYS.has(it.key) && !LEGACY_API_KEYS.has(it.key)),
    }))
    .filter((s) => s.items.length > 0)
}

export function visibleNavItems(mode: SessionMode) {
  const main = visibleNavSections(mode).flatMap((s) => s.items)
  return [...main, ...subPageNavItems]
}

export const allNavItems = navSections.flatMap((s) => s.items)
