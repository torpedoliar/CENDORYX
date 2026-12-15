import type { ApiPolicyDetail } from '../../lib/api'

export type InventoryAppAction = 'add-kiosk' | 'remove-kiosk' | 'block' | 'unblock'
export type InventoryAppIntent = { deviceId: string; packageId: string; appAction: InventoryAppAction }
/** The same context when it arrives at the group hub instead of the legacy /policies editor. */
export type GroupHandoff = InventoryAppIntent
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

const AGENT_PKG = 'id.cendoryx.agent'

export function syncKioskItemsFromAllowlist(existingItems: unknown[], allowlist: string[]): unknown[] {
  const seenCats = new Set<string>()
  const categories: Array<{ type: 'category'; category: string }> = []
  for (const raw of existingItems) {
    if (typeof raw === 'object' && raw != null && (raw as { type?: unknown }).type === 'category') {
      const cat = (raw as { category?: unknown }).category
      if (typeof cat === 'string' && !seenCats.has(cat)) {
        seenCats.add(cat)
        categories.push({ type: 'category', category: cat })
      }
    }
  }
  const uniqueAllow = Array.from(new Set(allowlist.filter((p) => typeof p === 'string' && p.trim() !== '')))
  const selfPin = categories.length === 0 && uniqueAllow.length === 1 && uniqueAllow[0] === AGENT_PKG
  const effectivePkgs = selfPin ? [AGENT_PKG] : uniqueAllow.filter((pkg) => pkg !== AGENT_PKG)
  const effectiveSet = new Set(effectivePkgs)

  const result: unknown[] = []
  const placedPkgs = new Set<string>()
  const placedCats = new Set<string>()
  for (const raw of existingItems) {
    if (typeof raw !== 'object' || raw == null) continue
    const t = (raw as { type?: unknown }).type
    if (t === 'category') {
      const cat = (raw as { category?: unknown }).category
      if (typeof cat === 'string' && !placedCats.has(cat)) {
        placedCats.add(cat)
        result.push({ type: 'category', category: cat })
      }
    } else if (t === 'package') {
      const pkg = (raw as { package?: unknown }).package
      if (typeof pkg === 'string' && effectiveSet.has(pkg) && !placedPkgs.has(pkg)) {
        placedPkgs.add(pkg)
        result.push({ type: 'package', package: pkg })
      }
    }
  }
  for (const pkg of effectivePkgs) {
    if (!placedPkgs.has(pkg)) {
      placedPkgs.add(pkg)
      result.push({ type: 'package', package: pkg })
    }
  }
  return result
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
  let nextAllow = allowRaw ?? []
  if (add) {
    nextAllow = nextAllow.includes(packageId) ? nextAllow : [...nextAllow, packageId]
    if (nextAllow.length > 1 && !nextAllow.includes(AGENT_PKG)) {
      nextAllow = [AGENT_PKG, ...nextAllow]
    }
  } else {
    nextAllow = nextAllow.filter((pkg) => pkg !== packageId)
    const itemExplicitAgent = itemsRaw?.some(
      (it) => typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'package' && (it as { package?: unknown }).package === AGENT_PKG,
    )
    if (itemsRaw != null && packageId !== AGENT_PKG && !itemExplicitAgent && nextAllow.length === 1 && nextAllow[0] === AGENT_PKG) {
      nextAllow = []
    }
  }

  if (itemsRaw != null) {
    const nextItems = syncKioskItemsFromAllowlist(itemsRaw, nextAllow)
    nextKiosk.items = nextItems
    const hasCategories = nextItems.some((it) => typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'category')
    if (hasCategories && nextAllow.length === 0) {
      delete nextKiosk.allowlist
    } else {
      nextKiosk.allowlist = nextAllow
    }
  } else {
    nextKiosk.allowlist = nextAllow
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
