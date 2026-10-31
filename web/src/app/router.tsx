import { createHashHistory, createRootRoute, createRoute, createRouter, redirect } from '@tanstack/react-router'
import { Shell } from './Shell'
import { DevicesPage } from '../pages/devices/DevicesPage'
import { DeviceDetail } from '../pages/devices/DeviceDetail'
import { Soon } from '../pages/Soon'
import { StyleTile } from '../styletile/StyleTile'
import { allNavItems } from './nav'

const root = createRootRoute({ component: Shell })
const index = createRoute({ getParentRoute: () => root, path: '/', beforeLoad: () => { throw redirect({ to: '/devices' }) } })
const devicesRoute = createRoute({ getParentRoute: () => root, path: '/devices', component: DevicesPage })
const deviceRoute = createRoute({ getParentRoute: () => root, path: '/devices/$deviceId', component: DeviceDetail })
const designRoute = createRoute({ getParentRoute: () => root, path: '/design', component: StyleTile })
const soonRoutes = allNavItems
  .filter((n) => !n.ready)
  .map((n) => createRoute({ getParentRoute: () => root, path: n.to, component: () => <Soon navKey={n.key} /> }))

const routeTree = root.addChildren([index, devicesRoute, deviceRoute, designRoute, ...soonRoutes])

// Hash history: works from a double-clicked file:// HTML and from any static host.
export const router = createRouter({ routeTree, history: createHashHistory(), defaultPreload: false })

declare module '@tanstack/react-router' {
  interface Register { router: typeof router }
}
