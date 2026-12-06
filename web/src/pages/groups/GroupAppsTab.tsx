import { useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, ExternalLink, Package, Plus, RefreshCw, Rocket, Save, Trash2, Undo2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { fetchDeviceApps, fetchDevices, type ApiDevice, type ApiDeviceApp, type ManagedConfigRule } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { ManagedConfigEditor } from '../policies/ManagedConfigEditor'
import { packagesIn } from '../policies/inventoryAppChange'
import { PKG_RE } from '../kiosk/KioskBuilderShared'
import type { GroupPolicyHandle } from './useGroupPolicy'

const PROTECTED_BLOCK_PKGS = new Set(['id.cendoryx.agent', 'android', 'com.android.systemui'])

export function GroupAppsTab({
  base,
  groupId,
  canWrite,
  policy,
}: {
  base: string
  groupId: string
  canWrite: boolean
  policy: GroupPolicyHandle
}) {
  const { t } = useTranslation()
  const detail = policy.detail
  const savedBlocked = packagesIn(policy.rules, 'apps')
  const savedManaged = policy.rules['managed_config'] as ManagedConfigRule | undefined
  const kioskPkgs = new Set(packagesIn(policy.rules, 'kiosk'))

  const [blocked, setBlocked] = useState<string[]>(savedBlocked)
  const [managedConfig, setManagedConfig] = useState<ManagedConfigRule | undefined>(savedManaged)
  const [pkgInput, setPkgInput] = useState('')
  const [pkgError, setPkgError] = useState('')

  const [devices, setDevices] = useState<ApiDevice[]>([])
  const [selectedDeviceId, setSelectedDeviceId] = useState('')
  const [deviceApps, setDeviceApps] = useState<ApiDeviceApp[] | null>(null)
  const [appsLoading, setAppsLoading] = useState(false)
  const [appsError, setAppsError] = useState('')

  useEffect(() => {
    setBlocked(packagesIn(policy.rules, 'apps'))
    setManagedConfig(policy.rules['managed_config'] as ManagedConfigRule | undefined)
    setPkgError('')
  }, [detail?.id, detail?.revision])

  useEffect(() => {
    const c = new AbortController()
    fetchDevices(base, { groupId, pageSize: 50, signal: c.signal, credentials: 'include' })
      .then((res) => {
        if (c.signal.aborted) return
        setDevices(res.devices)
        setSelectedDeviceId((prev) => (prev && res.devices.some((d) => d.id === prev) ? prev : res.devices[0]?.id ?? ''))
      })
      .catch(() => { if (!c.signal.aborted) setDevices([]) })
    return () => c.abort()
  }, [base, groupId])

  useEffect(() => {
    if (!selectedDeviceId) { setDeviceApps(null); return }
    const c = new AbortController()
    setAppsLoading(true)
    setAppsError('')
    fetchDeviceApps(base, selectedDeviceId, { signal: c.signal, credentials: 'include' })
      .then((res) => { if (!c.signal.aborted) setDeviceApps(res.apps) })
      .catch((e) => { if (!c.signal.aborted) setAppsError(formatUserError(e, t, 'groupHub.apps.loadAppsError')) })
      .finally(() => { if (!c.signal.aborted) setAppsLoading(false) })
    return () => c.abort()
  }, [base, selectedDeviceId, t])

  if (policy.loading && !detail) {
    return <p className="text-[13px] text-ink-3">{t('groupHub.policyLoading')}</p>
  }
  if (!detail) {
    return <p className="text-[13px] text-ink-3">{policy.error || t('groupHub.policyMissing')}</p>
  }

  const dirty =
    JSON.stringify(blocked) !== JSON.stringify(savedBlocked) ||
    JSON.stringify(managedConfig ?? null) !== JSON.stringify(savedManaged ?? null)

  const addBlocked = () => {
    const pkg = pkgInput.trim()
    if (!PKG_RE.test(pkg) || PROTECTED_BLOCK_PKGS.has(pkg)) {
      setPkgError(t('groupHub.apps.addPkgInvalid'))
      return
    }
    if (!blocked.includes(pkg)) setBlocked([...blocked, pkg])
    setPkgInput('')
    setPkgError('')
  }

  const toggleBlock = (pkg: string) => {
    if (!canWrite || PROTECTED_BLOCK_PKGS.has(pkg)) return
    setBlocked((prev) => (prev.includes(pkg) ? prev.filter((x) => x !== pkg) : [...prev, pkg]))
  }

  const patchFn = (rules: Record<string, unknown>) => {
    const next = { ...rules }
    if (blocked.length > 0) next['apps'] = { blocked }
    else delete next['apps']
    if (managedConfig) next['managed_config'] = managedConfig
    else delete next['managed_config']
    return next
  }

  return (
    <div className="space-y-4">
      {canWrite && (
        <div className="flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-4 py-3 sm:px-5">
          <span className="text-[13px] text-ink-2">
            {dirty ? t('kiosk.draft') : detail.has_draft ? t('pol.live.draftBadge') : detail.published_version != null ? t('kiosk.published', { v: detail.published_version }) : t('kiosk.neverPublished')}
          </span>
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={!dirty || policy.busy} onClick={() => { setBlocked(savedBlocked); setManagedConfig(savedManaged); setPkgError('') }}>
              <Undo2 className="size-4" />{t('groupHub.discard')}
            </Button>
            <Button size="sm" disabled={!dirty || policy.busy} onClick={() => void policy.saveRulesPatch(patchFn)}>
              <Save className="size-4" />{t('groupHub.saveDraft')}
            </Button>
            <Button size="sm" variant="primary" disabled={policy.busy || (!dirty && !detail.has_draft)} onClick={() => void policy.saveAndPublish(dirty ? patchFn : undefined)}>
              <Rocket className="size-4" />{t('groupHub.publish')}
            </Button>
          </div>
        </div>
      )}

      {policy.error && (
        <div role="alert" className="flex flex-wrap items-center gap-2 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
          <AlertTriangle className="size-4 shrink-0" />
          <span>{policy.error}</span>
          {policy.conflict && (
            <Button size="sm" className="ml-auto" onClick={() => void policy.reload()}>
              <RefreshCw className="size-3.5" />{t('live.reload')}
            </Button>
          )}
        </div>
      )}

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card className="p-4 sm:p-5">
          <div className="flex items-center gap-2">
            <MechLabel>{t('groupHub.apps.blocklistTitle')}</MechLabel>
            <Badge tone="neutral">{String(blocked.length)}</Badge>
          </div>
          <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.apps.blocklistHint')}</p>

          {canWrite && (
            <div className="mt-3 flex flex-wrap gap-2">
              <input
                aria-label={t('groupHub.apps.addPkgPlaceholder')}
                value={pkgInput}
                onChange={(e) => { setPkgInput(e.target.value); setPkgError('') }}
                placeholder={t('groupHub.apps.addPkgPlaceholder')}
                className="h-9 min-w-[180px] flex-1 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] outline-none focus:border-ink"
              />
              <Button size="sm" onClick={addBlocked}>
                <Plus className="size-4" />{t('groupHub.apps.addPkg')}
              </Button>
            </div>
          )}
          {pkgError && <p role="alert" className="mt-1.5 text-[13px] text-danger">{pkgError}</p>}

          {blocked.length === 0 ? (
            <p className="mt-4 rounded-ctl border border-dashed border-line-strong px-4 py-5 text-center text-[13px] text-ink-3">
              {t('groupHub.apps.blocklistEmpty')}
            </p>
          ) : (
            <ul className="mt-4 divide-y divide-line rounded-ctl border border-line">
              {blocked.map((pkg) => (
                <li key={pkg} className="flex items-center gap-2 px-3 py-2 text-[13px]">
                  <span className="min-w-0 flex-1 truncate font-mono">{pkg}</span>
                  {canWrite && (
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={t('groupHub.apps.removePkg', { pkg })}
                      onClick={() => setBlocked(blocked.filter((x) => x !== pkg))}
                    >
                      <Trash2 className="size-3.5 text-danger" />
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}

          <div className="mt-4 border-t border-line pt-4">
            <ManagedConfigEditor
              key={`${detail.id}:${detail.revision}`}
              base={base}
              policy={detail.id}
              group={groupId}
              rule={managedConfig}
              change={setManagedConfig}
            />
          </div>
        </Card>

        <div className="space-y-4">
          <Card className="p-4 sm:p-5">
            <MechLabel>{t('groupHub.apps.fleetAppsTitle')}</MechLabel>
            <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.apps.fleetAppsHint')}</p>
            {devices.length === 0 ? (
              <p className="mt-3 text-[13px] text-ink-3">{t('groupHub.apps.noDevices')}</p>
            ) : (
              <>
                <label className="mt-3 flex flex-col gap-1.5">
                  <span className="label-mech">{t('groupHub.apps.selectDevice')}</span>
                  <select
                    aria-label={t('groupHub.apps.selectDevice')}
                    value={selectedDeviceId}
                    onChange={(e) => setSelectedDeviceId(e.target.value)}
                    className="h-9 rounded-ctl border border-line-strong bg-surface px-3 text-[13px] outline-none focus:border-ink"
                  >
                    {devices.map((d) => (
                      <option key={d.id} value={d.id}>{d.name || d.serial_number || d.id}</option>
                    ))}
                  </select>
                </label>
                {appsLoading && <p className="mt-3 text-[13px] text-ink-3">{t('groupHub.apps.loadingApps')}</p>}
                {appsError && <p role="alert" className="mt-3 text-[13px] text-danger">{appsError}</p>}
                {!appsLoading && !appsError && deviceApps && deviceApps.length === 0 && (
                  <p className="mt-3 text-[13px] text-ink-3">{t('groupHub.apps.noInstalledApps')}</p>
                )}
                {!appsLoading && !appsError && deviceApps && deviceApps.length > 0 && (
                  <ul className="mt-3 max-h-80 divide-y divide-line overflow-y-auto rounded-ctl border border-line">
                    {deviceApps.map((app) => {
                      const isBlocked = blocked.includes(app.package)
                      const isKiosk = kioskPkgs.has(app.package)
                      const isProtected = PROTECTED_BLOCK_PKGS.has(app.package)
                      return (
                        <li key={app.package} className="flex flex-wrap items-center gap-2 px-3 py-2 text-[13px]">
                          <div className="min-w-0 flex-1">
                            <div className="truncate font-medium text-ink">{app.label || app.package}</div>
                            <div className="truncate font-mono text-[12px] text-ink-3">{app.package}</div>
                          </div>
                          {isKiosk && <Badge tone="info">{t('groupHub.apps.inKioskBadge')}</Badge>}
                          {isBlocked && <Badge tone="warn">{t('groupHub.apps.blockedBadge')}</Badge>}
                          {canWrite && !isProtected && (
                            <Button
                              size="sm"
                              disabled={!isBlocked && isKiosk}
                              onClick={() => toggleBlock(app.package)}
                            >
                              {isBlocked ? t('groupHub.apps.unblockAction') : t('groupHub.apps.blockAction')}
                            </Button>
                          )}
                        </li>
                      )
                    })}
                  </ul>
                )}
              </>
            )}
          </Card>

          <Card className="p-4 sm:p-5">
            <div className="flex items-start gap-3">
              <span className="flex size-9 shrink-0 items-center justify-center rounded-ctl bg-sunken">
                <Package className="size-4 text-ink-2" aria-hidden />
              </span>
              <div className="min-w-0 flex-1">
                <h3 className="text-[15px] font-semibold">{t('groupHub.apps.catalogTitle')}</h3>
                <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.apps.catalogHint')}</p>
                <Link to="/apps" className="mt-3 inline-flex">
                  <Button size="sm">
                    {t('groupHub.apps.openCatalog')}
                    <ExternalLink className="size-3.5" />
                  </Button>
                </Link>
              </div>
            </div>
          </Card>
        </div>
      </div>
    </div>
  )
}
