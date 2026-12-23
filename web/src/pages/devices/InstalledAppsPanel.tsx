import { useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { useSession } from '../../app/AuthSession'
import { Badge } from '../../components/ui'
import { fetchDeviceApps, fetchGroupPolicies, fetchPolicyDetail, type ApiDeviceApps, type ApiDeviceDetail } from '../../lib/api'
import { POLICY_WRITE_ROLES } from '../../lib/roles'
import { allowedInventoryActions, packagesIn, publishedRules } from '../policies/inventoryAppChange'
import { formatUserError } from '../../lib/errors'

export function InstalledAppsPanel({ base, device }: { base: string; device: ApiDeviceDetail }) {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  // Policy edits now live in the group hub (revisi pilot Task 2). The device belongs to one
  // group, so "manage" continues there: kiosk actions in its Kiosk tab, block actions in Apps.
  const manageTab = (action: string) => (action === 'add-kiosk' || action === 'remove-kiosk' ? 'kiosk' : 'apps')
  const [inventory, setInventory] = useState<ApiDeviceApps | { error: unknown } | null>(null)
  const [policy, setPolicy] = useState<{ name: string; rules: Record<string, unknown> } | null>(null)
  const [query, setQuery] = useState('')
  const live = mode === 'api'
  const editable = live && admin != null && POLICY_WRITE_ROLES.has(admin.role) && !device.retired_at
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    fetchDeviceApps(base, device.id, { signal, credentials: live ? 'include' : 'omit' }).then(
      (result) => { if (!signal.aborted) setInventory(result) },
      (error: unknown) => { if (!signal.aborted) setInventory({ error }) },
    )
    if (live) void fetchGroupPolicies(base, device.group_id, signal).then(async (matches) => {
      if (matches.length !== 1) return
      const detail = await fetchPolicyDetail(base, matches[0].id, { signal, credentials: 'include' })
      if (!signal.aborted && detail.group_id === device.group_id) setPolicy({ name: detail.name, rules: publishedRules(detail) })
    }).catch(() => { /* Keep the unknown status when the policy cannot be read. */ })
    return () => controller.abort()
  }, [base, device.id, device.group_id, live])

  // A malformed inventory response (no apps array) is an error state, not a crash: the
  // whole device page must keep rendering when one endpoint answers oddly.
  const loaded = inventory && !('error' in inventory) ? inventory : null
  const apps = loaded && Array.isArray(loaded.apps)
    ? loaded.apps.filter((app) => app.package.toLowerCase().includes(query.trim().toLowerCase()))
    : []
  const label = (key: string) => t(`inventoryPolicy.${key}`)
  return <details className="mt-3 rounded-lg border border-line bg-surface px-3 py-2 text-sm" data-testid="installed-apps">
    <summary className="cursor-pointer font-medium">{t('device.appsTitle')}{loaded ? ` (${loaded.count})` : ''}</summary>
    <p className="mt-2 text-xs text-ink-3">{label('snapshot')}</p>
    {inventory && 'error' in inventory ? <p role="alert">{formatUserError(inventory.error, t, 'inventoryPolicy.readError')}</p> : !loaded ? <p>{label('loading')}</p> : !loaded.count ? <p>{label('empty')}</p> : <>
      <input type="search" aria-label={label('search')} placeholder={label('search')} value={query} onChange={(event) => setQuery(event.target.value)} className="my-2 w-full max-w-sm rounded border border-line bg-surface px-2 py-1" />
      {!apps.length && <p>{label('noMatch')}</p>}
      <ul className="max-h-80 divide-y divide-line overflow-auto">
        {apps.map((app) => {
          const kiosk = policy && packagesIn(policy.rules, 'kiosk').includes(app.package)
          const block = policy && packagesIn(policy.rules, 'apps').includes(app.package)
          return <li key={app.package} className="flex flex-wrap items-center gap-2 py-2">
            <span className="break-all font-mono text-xs">{app.package} {app.version_name}</span>
            {app.system && <Badge>{t('device.appsSystem')}</Badge>}
            <Badge tone={block ? 'warn' : 'neutral'}>{label(!policy ? 'unknown' : block && kiosk ? 'conflict' : block ? 'blocked' : kiosk ? 'allowed' : 'none')}</Badge>
            {editable && policy && <details className="ml-auto">
              <summary className="cursor-pointer underline">{label('manage')}</summary>
              <ul>{allowedInventoryActions(policy.rules, app.package).map((action) => <li key={action}>
                <Link
                  className="inline-block px-2 py-1 underline"
                  to="/groups/$groupId"
                  params={{ groupId: device.group_id }}
                  search={{ tab: manageTab(action), deviceId: device.id, packageId: app.package, appAction: action }}
                  data-testid={`manage-app-${action}`}
                >
                  {label(action)}
                </Link>
              </li>)}</ul>
            </details>}
          </li>
        })}
      </ul>
    </>}
  </details>
}
