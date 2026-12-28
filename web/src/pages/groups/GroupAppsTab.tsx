import { useCallback, useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { ExternalLink, Info, Package, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card } from '../../components/ui'
import { fetchDeviceApps, fetchDevices, type ApiDevice, type ApiDeviceApp, type ManagedConfigRule } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { ManagedConfigEditor } from '../policies/ManagedConfigEditor'
import { packagesIn, type GroupHandoff } from '../policies/inventoryAppChange'
import { PKG_RE } from '../kiosk/KioskBuilderShared'
import { GroupPolicyActionBar, type TabDirtyControls } from './GroupPolicyControls'
import type { GroupPolicyHandle } from './useGroupPolicy'

const PROTECTED_BLOCK_PKGS = new Set(['id.cendoryx.agent', 'android', 'com.android.systemui'])

export function GroupAppsTab({
  base,
  groupId,
  groupName,
  deviceCount,
  canWrite,
  policy,
  onDirtyChange,
  handoff,
}: {
  base: string
  groupId: string
  groupName: string
  deviceCount: number
  canWrite: boolean
  policy: GroupPolicyHandle
  onDirtyChange?: (controls: TabDirtyControls) => void
  /** Device, package and action carried from the installed-apps panel. */
  handoff?: GroupHandoff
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

  // The handoff URL only selects and shows context. It never mutates the draft by itself:
  // the one explicit action below uses the same block toggle as the manual list, and only
  // when the origin device is proven to belong to this group, the role may write, and the
  // package passes the same protection rule as a manual action.
  const handoffDevice = handoff ? devices.find((d) => d.id === handoff.deviceId) : undefined
  const handoffProtected = handoff ? PROTECTED_BLOCK_PKGS.has(handoff.packageId) : true
  const handoffCanAct = Boolean(handoff) && detail != null && canWrite && handoffDevice != null && !handoffProtected

  useEffect(() => {
    const c = new AbortController()
    fetchDevices(base, { groupId, pageSize: 50, signal: c.signal, credentials: 'include' })
      .then((res) => {
        if (c.signal.aborted) return
        setDevices(res.devices)
        // A handoff names the device the admin came from: follow it even when it is not first.
        setSelectedDeviceId((prev) => {
          if (handoff?.deviceId && res.devices.some((d) => d.id === handoff.deviceId)) return handoff.deviceId
          return prev && res.devices.some((d) => d.id === prev) ? prev : res.devices[0]?.id ?? ''
        })
      })
      .catch(() => { if (!c.signal.aborted) setDevices([]) })
    return () => c.abort()
  }, [base, groupId, handoff?.deviceId])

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

  const dirty =
    Boolean(detail) &&
    (JSON.stringify(blocked) !== JSON.stringify(savedBlocked) ||
      JSON.stringify(managedConfig ?? null) !== JSON.stringify(savedManaged ?? null))

  const patchFn = useCallback((rules: Record<string, unknown>) => {
    const next = { ...rules }
    if (blocked.length > 0) next['apps'] = { blocked }
    else delete next['apps']
    if (managedConfig) next['managed_config'] = managedConfig
    else delete next['managed_config']
    return next
  }, [blocked, managedConfig])

  const saveDraft = useCallback(async () => {
    if (!canWrite || policy.busy) return false
    const saved = await policy.saveRulesPatch(patchFn)
    return Boolean(saved)
  }, [canWrite, patchFn, policy])

  const discard = useCallback(() => {
    setBlocked(packagesIn(policy.rules, 'apps'))
    setManagedConfig(policy.rules['managed_config'] as ManagedConfigRule | undefined)
    setPkgError('')
  }, [policy.rules])

  useEffect(() => {
    onDirtyChange?.({ dirty, canSave: true, saveDraft, discard })
  }, [dirty, discard, onDirtyChange, saveDraft])

  if (policy.loading && !detail) {
    return <p className="text-[13px] text-ink-3">{t('groupHub.policyLoading')}</p>
  }
  if (!detail) {
    return <p className="text-[13px] text-ink-3">{policy.error || t('groupHub.policyMissing')}</p>
  }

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

  return (
    <div className="space-y-4">
      {handoff && (
        <div role="note" data-testid="group-apps-handoff" className="flex flex-wrap items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2">
          <Info className="size-4 shrink-0 text-ink-3" />
          <span>{t('groupHub.apps.handoff', {
            app: handoff.packageId,
            device: handoffDevice?.name || handoff.deviceId,
            action: t(`inventoryPolicy.${handoff.appAction}`),
          })}</span>
          {handoffCanAct ? (
            <Button
              size="sm"
              className="ml-auto"
              data-testid="group-apps-handoff-action"
              onClick={() => toggleBlock(handoff.packageId)}
            >
              {blocked.includes(handoff.packageId) ? t('groupHub.apps.unblockAction') : t('groupHub.apps.blockAction')}
            </Button>
          ) : (
            <span className="ml-auto" data-testid="group-apps-handoff-note">
              {!canWrite ? t('groupHub.readOnlyBadge') : handoffProtected ? t('groupHub.apps.handoffProtected') : t('groupHub.apps.handoffUnverified')}
            </span>
          )}
        </div>
      )}
      <GroupPolicyActionBar
        section="apps"
        canWrite={canWrite}
        dirty={dirty}
        policy={policy}
        groupName={groupName}
        deviceCount={deviceCount}
        onDiscard={discard}
        onSaveDraft={saveDraft}
        buildCandidateRules={() => patchFn(policy.rules)}
        onConfirmPublish={async () => Boolean(await policy.saveAndPublish(dirty ? patchFn : undefined))}
      />

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card className="p-4 sm:p-5">
          <div className="flex items-center gap-2" data-testid="group-apps-blocklist">
            <h2 className="title-card">{t('groupHub.apps.blocklistTitle')}</h2>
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
              readOnly={!canWrite}
            />
          </div>
        </Card>

        <div className="space-y-4">
          <Card className="p-4 sm:p-5">
            <h2 className="title-card">{t('groupHub.apps.fleetAppsTitle')}</h2>
            <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.apps.fleetAppsHint')}</p>
            {devices.length === 0 ? (
              <p className="mt-3 text-[13px] text-ink-3">{t('groupHub.apps.noDevices')}</p>
            ) : (
              <>
                <label className="mt-3 flex flex-col gap-1.5">
                  <span className="label-mech">{t('groupHub.apps.selectDevice')}</span>
                  <select
                    data-testid="group-apps-device-select"
                    aria-label={t('groupHub.apps.selectDevice')}
                    value={selectedDeviceId}
                    onChange={(e) => setSelectedDeviceId(e.target.value)}
                    className="h-10 rounded-ctl border border-line-strong bg-surface px-3 text-[13px] outline-none focus:border-ink"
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
                      const isHandoff = handoff?.packageId === app.package
                      return (
                        <li key={app.package} data-testid={isHandoff ? 'group-apps-highlight' : undefined} className={`flex flex-wrap items-center gap-2 px-3 py-2 text-[13px]${isHandoff ? ' bg-safety-soft/40' : ''}`}>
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
