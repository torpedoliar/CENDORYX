import type { ComponentProps } from 'react'
import { useRouterState } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { SectionTabs } from '../components/SectionTabs'
import { useSession } from './AuthSession'
import { visibleNavItems } from './nav'

function usePathname() {
  return useRouterState({ select: (s) => s.location.pathname })
}

/** Tabs follow the same role rules as the menu and search (nav.ts). */
function RoleTabs({ label, items }: ComponentProps<typeof SectionTabs>) {
  const { mode, admin } = useSession()
  const allowed = new Set(visibleNavItems(mode, admin).map((i) => i.to))
  return <SectionTabs label={label} items={items.filter((i) => allowed.has(i.to))} />
}

export function OverviewTabs() {
  const { t } = useTranslation()
  const path = usePathname()
  return (
    <RoleTabs
      label={t('nav.overview')}
      items={[
        { to: '/overview', label: t('tabs.overview'), active: path === '/overview' },
        { to: '/alerts', label: t('tabs.allAlerts'), active: path === '/alerts' || path.startsWith('/alerts/') },
      ]}
    />
  )
}

export function DevicesTabs() {
  const { t } = useTranslation()
  const path = usePathname()
  return (
    <RoleTabs
      label={t('nav.devices')}
      items={[
        { to: '/devices', label: t('tabs.devices'), active: path === '/devices' || path.startsWith('/devices/') },
        { to: '/custody', label: t('tabs.custody'), active: path === '/custody' || path.startsWith('/custody/') },
        { to: '/operators', label: t('tabs.operators'), active: path === '/operators' || path.startsWith('/operators/') },
      ]}
    />
  )
}

export function GroupsTabs() {
  const { t } = useTranslation()
  const path = usePathname()
  return (
    <RoleTabs
      label={t('nav.groups')}
      items={[
        { to: '/groups', label: t('tabs.groups'), active: path === '/groups' || path.startsWith('/groups/') },
        { to: '/apps', label: t('tabs.appCatalog'), active: path === '/apps' || path.startsWith('/apps/') },
        { to: '/web-filter', label: t('tabs.webFilter'), active: path === '/web-filter' || path.startsWith('/web-filter/') },
      ]}
    />
  )
}

export function ReportsTabs() {
  const { t } = useTranslation()
  const path = usePathname()
  return (
    <RoleTabs
      label={t('nav.reports')}
      items={[
        { to: '/reports', label: t('tabs.reports'), active: path === '/reports' || path.startsWith('/reports/') },
        { to: '/audit', label: t('tabs.audit'), active: path === '/audit' || path.startsWith('/audit/') },
      ]}
    />
  )
}

export function SettingsTabs({ settingsTab }: { settingsTab?: 'license' | 'server' }) {
  const { t } = useTranslation()
  const path = usePathname()
  const onSettings = path === '/settings' || path.startsWith('/settings/')
  const activeSettings = settingsTab ?? 'license'
  return (
    <RoleTabs
      label={t('nav.settings')}
      items={[
        { to: '/organization', label: t('tabs.organization'), active: path === '/organization' || path.startsWith('/organization/') },
        { to: '/settings', search: { tab: 'license' }, label: t('tabs.license'), active: onSettings && activeSettings === 'license' },
        { to: '/settings', search: { tab: 'server' }, label: t('tabs.server'), active: onSettings && activeSettings === 'server' },
        { to: '/health', label: t('tabs.health'), active: path === '/health' || path.startsWith('/health/') },
      ]}
    />
  )
}
