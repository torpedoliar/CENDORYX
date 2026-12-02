import type { ApiPolicyDetail } from '../../lib/api'

export type InventoryAppAction = 'add-kiosk' | 'remove-kiosk' | 'block' | 'unblock'
export type InventoryAppIntent = { deviceId: string; packageId: string; appAction: InventoryAppAction }
export const inventoryActions: InventoryAppAction[] = ['add-kiosk', 'remove-kiosk', 'block', 'unblock']
type Rules = Record<string, unknown>

export function parseInventoryIntent(search: Record<string, unknown>): InventoryAppIntent | undefined {
  // TanStack's hash history splices window.location.search into the hash query, so with the
  // dashboard's ?api= dev aid the last value reads "block?api=http://…". Intent values are
  // UUIDs, package names and enum words, so anything from "?api=" on is that artifact.
  const clean = (value: unknown) => (typeof value === 'string' ? value.replace(/\?api=.*$/, '') : value)
  const deviceId = clean(search.deviceId)
  const packageId = clean(search.packageId)
  const appAction = clean(search.appAction)
  if (typeof deviceId !== 'string' || !/^[0-9a-f-]{36}$/i.test(deviceId) || typeof packageId !== 'string' || packageId.length > 255 || !/^[a-zA-Z][\w]*(?:\.[a-zA-Z][\w]*)*$/.test(packageId)) return
  const action = inventoryActions.find((value) => value === appAction)
  if (action) return { deviceId, packageId, appAction: action }
}

export function publishedRules(detail: ApiPolicyDetail): Rules {
  return detail.versions.find((version) => version.state === 'published' && version.version_number === detail.published_version)?.rules ?? {}
}

export function packagesIn(rules: Rules, key: 'kiosk' | 'apps'): string[] {
  const obj = rules[key] as Rules | undefined
  if (key === 'apps') {
    const value = obj?.blocked
    return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
  }
  const allow = Array.isArray(obj?.allowlist) ? obj.allowlist.filter((item): item is string => typeof item === 'string') : []
  const items = Array.isArray(obj?.items)
    ? obj.items
        .filter((it): it is { type: string; package: string } => typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'package' && typeof (it as { package?: unknown }).package === 'string')
        .map((it) => it.package)
    : []
  return Array.from(new Set([...allow, ...items]))
}

export function applyInventoryAppAction(rules: Rules, packageId: string, action: InventoryAppAction): Rules {
  const key = action.endsWith('kiosk') ? 'kiosk' : 'apps'
  const add = action === 'add-kiosk' || action === 'block'
  if (key === 'apps') {
    const list = packagesIn(rules, 'apps')
    if (list.includes(packageId) === add) return rules
    return { ...rules, apps: { ...(rules.apps as Rules), blocked: add ? [...list, packageId] : list.filter((pkg) => pkg !== packageId) } }
  }
  const kiosk = (rules.kiosk as Rules | undefined) ?? {}
  const allowRaw = Array.isArray(kiosk.allowlist) ? kiosk.allowlist.filter((item): item is string => typeof item === 'string') : null
  const itemsRaw = Array.isArray(kiosk.items) ? kiosk.items : null
  const current = packagesIn(rules, 'kiosk')
  if (current.includes(packageId) === add) return rules

  const nextKiosk: Rules = { ...kiosk }
  if (allowRaw != null || itemsRaw == null) {
    const base = allowRaw ?? []
    nextKiosk.allowlist = add ? (base.includes(packageId) ? base : [...base, packageId]) : base.filter((pkg) => pkg !== packageId)
  }
  if (itemsRaw != null) {
    nextKiosk.items = add
      ? [...itemsRaw, { type: 'package', package: packageId }]
      : itemsRaw.filter((it) => !(typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'package' && (it as { package?: unknown }).package === packageId))
  }
  return { ...rules, kiosk: nextKiosk }
}

/** Actions that cannot be offered for an app without creating a rule conflict (Task 1). */
export function allowedInventoryActions(rules: Rules, packageId: string): InventoryAppAction[] {
  const kiosk = packagesIn(rules, 'kiosk').includes(packageId)
  const blocked = packagesIn(rules, 'apps').includes(packageId)
  return inventoryActions.filter((action) => {
    if (action === 'add-kiosk') return !kiosk && !blocked
    if (action === 'remove-kiosk') return kiosk
    if (action === 'block') return !blocked && !kiosk && packageId !== 'id.cendoryx.agent'
    return blocked
  })
}

export function appRuleDiff(before: Rules, after: Rules): string[] {
  return (['kiosk', 'apps'] as const).flatMap((key) => {
    const oldList = packagesIn(before, key)
    const newList = packagesIn(after, key)
    return [...newList.filter((id) => !oldList.includes(id)).map((id) => `${key} + ${id}`), ...oldList.filter((id) => !newList.includes(id)).map((id) => `${key} − ${id}`)]
  })
}
