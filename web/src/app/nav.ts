import {
  Activity, Bell, Building2, ChartColumn, Layers, Network, ScanLine, Globe, History, LayoutDashboard, LayoutGrid, Package, Palette, QrCode, ScrollText, Settings, ShieldCheck, Smartphone, Users,
  type LucideIcon,
} from 'lucide-react'
import type { SessionMode } from './AuthSession'

export type NavItem = { to: string; key: string; icon: LucideIcon; ready?: boolean }
export const navSections: { key: string; items: NavItem[] }[] = [
  { key: 'monitor', items: [
    { to: '/overview', key: 'overview', icon: LayoutDashboard, ready: true },
    { to: '/devices', key: 'devices', icon: Smartphone, ready: true },
    { to: '/alerts', key: 'alerts', icon: Bell, ready: true },
  ] },
  { key: 'manage', items: [
    { to: '/groups', key: 'groups', icon: Layers, ready: true },
    { to: '/enrollment', key: 'enrollment', icon: QrCode, ready: true },
    { to: '/policies', key: 'policies', icon: ShieldCheck, ready: true },
    { to: '/apps', key: 'apps', icon: Package, ready: true },
    { to: '/web-filter', key: 'webFilter', icon: Globe, ready: true },
    { to: '/kiosk', key: 'kiosk', icon: LayoutGrid, ready: true },
  ] },
  { key: 'people', items: [
    { to: '/operators', key: 'operators', icon: Users, ready: true },
    { to: '/custody', key: 'custody', icon: History, ready: true },
    { to: '/agent', key: 'agent', icon: ScanLine, ready: true },
  ] },
  { key: 'system', items: [
    { to: '/reports', key: 'reports', icon: ChartColumn, ready: true },
    { to: '/audit', key: 'audit', icon: ScrollText, ready: true },
    { to: '/organization', key: 'organization', icon: Building2, ready: true },
    { to: '/settings', key: 'settings', icon: Settings, ready: true },
    { to: '/health', key: 'health', icon: Activity, ready: true },
    { to: '/partner', key: 'partner', icon: Network, ready: true },
    { to: '/design', key: 'design', icon: Palette, ready: true },
  ] },
]

const INTERNAL_KEYS = new Set(['agent', 'partner', 'design'])
const LEGACY_API_KEYS = new Set(['policies', 'webFilter', 'kiosk'])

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
  return visibleNavSections(mode).flatMap((s) => s.items)
}

export const allNavItems = navSections.flatMap((s) => s.items)
