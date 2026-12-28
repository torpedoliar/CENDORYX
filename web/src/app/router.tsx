import { createHashHistory, createRootRoute, createRoute, createRouter, defaultParseSearch, redirect } from '@tanstack/react-router'
import { Shell } from './Shell'
import { DevicesPage } from '../pages/devices/DevicesPage'
import { OverviewPage } from '../pages/overview/OverviewPage'
import { CustodyPage } from '../pages/custody/CustodyPage'
import { KioskBuilderPage } from '../pages/kiosk/KioskBuilderPage'
import { AgentSimulatorPage } from '../pages/agent/AgentSimulatorPage'
import { EnrollmentPage } from '../pages/enrollment/EnrollmentPage'
import { PoliciesPage } from '../pages/policies/PoliciesPage'
import { parseInventoryIntent, type InventoryAppIntent } from '../pages/policies/inventoryAppChange'
import { OperatorsPage } from '../pages/operators/OperatorsPage'
import { AppsPage } from '../pages/apps/AppsPage'
import { GroupsPage } from '../pages/groups/GroupsPage'
import { GROUP_TABS, GroupDetailPage, type GroupTab } from '../pages/groups/GroupDetailPage'

/** The group route search: the tab, plus the optional installed-apps handoff context. */
export type GroupSearch = { tab?: GroupTab } & Partial<InventoryAppIntent>
import { AlertsPage } from '../pages/alerts/AlertsPage'
import { WebFilterPage } from '../pages/webfilter/WebFilterPage'
import { ReportsPage } from '../pages/reports/ReportsPage'
import { AuditLogPage } from '../pages/audit/AuditLogPage'
import { SettingsPage } from '../pages/settings/SettingsPage'
import { HealthPage } from '../pages/health/HealthPage'
import { OrganizationPage } from '../pages/organization/OrganizationPage'
import { PartnerPage } from '../pages/partner/PartnerPage'
import { DeviceDetail } from '../pages/devices/DeviceDetail'
import { Soon } from '../pages/Soon'
import { StyleTile } from '../styletile/StyleTile'
import { allNavItems } from './nav'
import { INTERNAL_SCREENS } from '../lib/build'

const root = createRootRoute({ component: Shell })
const devOnly = () => { if (!INTERNAL_SCREENS) throw redirect({ to: '/overview' }) }
const index = createRoute({ getParentRoute: () => root, path: '/', beforeLoad: () => { throw redirect({ to: '/overview' }) } })
const overviewRoute = createRoute({ getParentRoute: () => root, path: '/overview', component: OverviewPage })
const STATUS = ['online', 'warning', 'danger', 'offline'] as const
type DevSearch = { status?: (typeof STATUS)[number] }
export const devicesRoute = createRoute({
  getParentRoute: () => root,
  path: '/devices',
  component: DevicesPage,
  validateSearch: (s: Record<string, unknown>): DevSearch => (STATUS.includes(s.status as never) ? { status: s.status as DevSearch['status'] } : {}),
})
const deviceRoute = createRoute({ getParentRoute: () => root, path: '/devices/$deviceId', component: DeviceDetail })
const custodyRoute = createRoute({ getParentRoute: () => root, path: '/custody', component: CustodyPage })
const kioskRoute = createRoute({ getParentRoute: () => root, path: '/kiosk', component: KioskBuilderPage })
const agentRoute = createRoute({ getParentRoute: () => root, path: '/agent', component: AgentSimulatorPage, beforeLoad: devOnly })
const enrollRoute = createRoute({ getParentRoute: () => root, path: '/enrollment', component: EnrollmentPage })
export const policiesRoute = createRoute({ getParentRoute: () => root, path: '/policies', component: PoliciesPage, validateSearch: (search: Record<string, unknown>): Partial<InventoryAppIntent> => parseInventoryIntent(search) ?? {} })
const operatorsRoute = createRoute({ getParentRoute: () => root, path: '/operators', component: OperatorsPage })
const appsRoute = createRoute({ getParentRoute: () => root, path: '/apps', component: AppsPage })
const groupsRoute = createRoute({
  getParentRoute: () => root,
  path: '/groups',
  component: GroupsPage,
  validateSearch: (s: Record<string, unknown>): { returnTo?: 'enrollment' } =>
    s.returnTo === 'enrollment' ? { returnTo: 'enrollment' } : {},
})
const groupDetailRoute = createRoute({
  getParentRoute: () => root,
  path: '/groups/$groupId',
  component: GroupDetailPage,
  validateSearch: (s: Record<string, unknown>): GroupSearch => {
    const raw = typeof s.tab === 'string' ? s.tab : ''
    // The installed-apps handoff carries the origin device, package and action so the tab
    // can open on that device and package instead of the group's first device.
    const intent = parseInventoryIntent(s)
    return {
      tab: GROUP_TABS.includes(raw as GroupTab) ? (raw as GroupTab) : 'kiosk',
      ...(intent ? { deviceId: intent.deviceId, packageId: intent.packageId, appAction: intent.appAction } : {}),
    }
  },
})
const releasesRoute = createRoute({ getParentRoute: () => root, path: '/releases', beforeLoad: () => { throw redirect({ to: '/apps' }) } })
const webFilterRoute = createRoute({ getParentRoute: () => root, path: '/web-filter', component: WebFilterPage })
const alertsRoute = createRoute({
  getParentRoute: () => root,
  path: '/alerts',
  component: AlertsPage,
  validateSearch: (s: Record<string, unknown>): { type?: string; site?: string } => {
    const read = (v: unknown) => (typeof v === 'string' ? v : '') || undefined
    return { type: read(s.type), site: read(s.site) }
  },
})
const SETTINGS_TABS = ['license', 'server'] as const
export type SettingsTab = (typeof SETTINGS_TABS)[number]
const SETTINGS_PANELS = ['network', 'agent', 'backup', 'updates'] as const
export type SettingsPanel = (typeof SETTINGS_PANELS)[number]
const settingsRoute = createRoute({
  getParentRoute: () => root,
  path: '/settings',
  component: SettingsPage,
  validateSearch: (s: Record<string, unknown>): { tab?: SettingsTab; panel?: SettingsPanel; returnTo?: 'enrollment' } => {
    const raw = typeof s.tab === 'string' ? s.tab : ''
    const panel = typeof s.panel === 'string' ? s.panel : ''
    return {
      ...(SETTINGS_TABS.includes(raw as SettingsTab) ? { tab: raw as SettingsTab } : {}),
      ...(SETTINGS_PANELS.includes(panel as SettingsPanel) ? { panel: panel as SettingsPanel } : {}),
      ...(s.returnTo === 'enrollment' ? { returnTo: 'enrollment' as const } : {}),
    }
  },
})
const healthRoute = createRoute({ getParentRoute: () => root, path: '/health', component: HealthPage })
const organizationRoute = createRoute({ getParentRoute: () => root, path: '/organization', component: OrganizationPage })
const partnerRoute = createRoute({ getParentRoute: () => root, path: '/partner', component: PartnerPage })
const reportsRoute = createRoute({ getParentRoute: () => root, path: '/reports', component: ReportsPage })
const auditRoute = createRoute({ getParentRoute: () => root, path: '/audit', component: AuditLogPage })
const designRoute = createRoute({ getParentRoute: () => root, path: '/design', component: StyleTile, beforeLoad: devOnly })
const soonRoutes = allNavItems
  .filter((n) => !n.ready)
  .map((n) => createRoute({ getParentRoute: () => root, path: n.to, component: () => <Soon navKey={n.key} /> }))

const routeTree = root.addChildren([index, overviewRoute, devicesRoute, deviceRoute, custodyRoute, kioskRoute, agentRoute, enrollRoute, policiesRoute, operatorsRoute, appsRoute, groupsRoute, groupDetailRoute, releasesRoute, webFilterRoute, alertsRoute, settingsRoute, healthRoute, organizationRoute, partnerRoute, reportsRoute, auditRoute, designRoute, ...soonRoutes])

// Hash history: works from a double-clicked file:// HTML and from any static host.
// Hash history appends the page's own ?api= (dev only) to the search inside the hash, which
// corrupts the last parameter ("panel=backup?api=…"), so it is cut off before parsing.
const parseSearch = (search: string) => defaultParseSearch(search.replace(/\?api=.*$/, ''))
export const router = createRouter({ routeTree, history: createHashHistory(), parseSearch, defaultPreload: false })

declare module '@tanstack/react-router' {
  interface Register { router: typeof router }
}
