import {
  Activity, Bell, Building2, ChartColumn, Network, ScanLine, ServerCog, Globe, History, LayoutDashboard, LayoutGrid, Package, Palette, QrCode, ScrollText, Settings, ShieldCheck, Smartphone, Users,
  type LucideIcon,
} from 'lucide-react'

export type NavItem = { to: string; key: string; icon: LucideIcon; ready?: boolean }
export const navSections: { key: string; items: NavItem[] }[] = [
  { key: 'monitor', items: [
    { to: '/overview', key: 'overview', icon: LayoutDashboard, ready: true },
    { to: '/devices', key: 'devices', icon: Smartphone, ready: true },
    { to: '/alerts', key: 'alerts', icon: Bell, ready: true },
  ] },
  { key: 'manage', items: [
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
    { to: '/releases', key: 'releases', icon: ServerCog, ready: true },
    { to: '/partner', key: 'partner', icon: Network, ready: true },
    { to: '/design', key: 'design', icon: Palette, ready: true },
  ] },
]
export const allNavItems = navSections.flatMap((s) => s.items)
