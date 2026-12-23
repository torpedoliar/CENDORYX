import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useBlocker, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { ArrowLeft, Check, Globe, Layers, LayoutGrid, Loader2, Package, Pencil, RefreshCw, ShieldCheck, Smartphone, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, cx } from '../../components/ui'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { Modal, inputCls } from '../../components/Modal'
import {
  ApiError, deleteGroup, fetchDevices, fetchGroups, fetchSites, resolveApiBase, shortId, updateGroup,
  type ApiGroup, type ApiSite, type DeviceMode,
} from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { fmtNum } from '../../lib/format'
import { ORG_MANAGE_ROLES, POLICY_WRITE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { useTaxonomy } from '../../app/Taxonomy'
import { useToast } from '../../app/toast'
import { groupById, siteById } from '../../mock/data'
import { useGroupPolicy } from './useGroupPolicy'
import type { GroupHandoff } from '../policies/inventoryAppChange'
import { CLEAN_TAB_CONTROLS, type TabDirtyControls } from './GroupPolicyControls'
import { GroupKioskTab } from './GroupKioskTab'
import { GroupAppsTab } from './GroupAppsTab'
import { GroupWebTab } from './GroupWebTab'
import { GroupSecurityTab } from './GroupSecurityTab'
import { GroupDevicesTab } from './GroupDevicesTab'

export const GROUP_TABS = ['kiosk', 'apps', 'web', 'security', 'devices'] as const
export type GroupTab = (typeof GROUP_TABS)[number]

const MODES: DeviceMode[] = ['dedicated', 'shared_login', 'shared_anonymous']
const selectCls = 'h-9 rounded-ctl border border-line-strong bg-surface px-2.5 text-[13px] outline-none focus:border-ink'

export function GroupDetailPage() {
  const { mode } = useSession()
  const { groupId } = useParams({ from: '/groups/$groupId' })
  if (mode === 'api') return <LiveGroupDetailPage groupId={groupId} />
  return <DemoGroupDetailPage groupId={groupId} />
}

function LiveGroupDetailPage({ groupId }: { groupId: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const navigate = useNavigate()
  const { admin } = useSession()
  const { reload: reloadTaxonomy } = useTaxonomy()
  const search = useSearch({ from: '/groups/$groupId' })
  const activeTab: GroupTab = GROUP_TABS.includes(search.tab as GroupTab) ? (search.tab as GroupTab) : 'kiosk'
  // The installed-apps handoff: a device, a package and the action the admin picked there.
  const handoff: GroupHandoff | undefined = search.deviceId && search.packageId && search.appAction
    ? { deviceId: search.deviceId, packageId: search.packageId, appAction: search.appAction }
    : undefined
  const base = useMemo(resolveApiBase, [])

  const canManage = admin != null && ORG_MANAGE_ROLES.has(admin.role)
  const canWritePolicy = admin != null && POLICY_WRITE_ROLES.has(admin.role)

  const [group, setGroup] = useState<ApiGroup | null>(null)
  const [sites, setSites] = useState<ApiSite[]>([])
  const [deviceCount, setDeviceCount] = useState(0)
  const [loadingGroup, setLoadingGroup] = useState(true)
  const [groupErr, setGroupErr] = useState('')
  const [busyGroup, setBusyGroup] = useState(false)
  const [renaming, setRenaming] = useState<string | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  const tabControlsRef = useRef<TabDirtyControls>(CLEAN_TAB_CONTROLS)
  const [tabDirty, setTabDirty] = useState(false)
  const [tabCanSave, setTabCanSave] = useState(true)
  const [pendingTab, setPendingTab] = useState<GroupTab | null>(null)
  const [savingUnsaved, setSavingUnsaved] = useState(false)
  const bypassBlockerRef = useRef(false)

  const handleDirtyChange = useCallback((controls: TabDirtyControls) => {
    tabControlsRef.current = controls
    setTabDirty(controls.dirty)
    setTabCanSave(controls.canSave)
  }, [])

  useEffect(() => {
    tabControlsRef.current = CLEAN_TAB_CONTROLS
    setTabDirty(false)
    setTabCanSave(true)
  }, [activeTab, groupId])

  const blocker = useBlocker({
    shouldBlockFn: () => !bypassBlockerRef.current && tabControlsRef.current.dirty,
    enableBeforeUnload: tabDirty,
    withResolver: true,
  })

  const loadGroup = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    setLoadingGroup(true)
    setGroupErr('')
    try {
      const [sitesRes, groupsRes, devRes] = await Promise.all([
        fetchSites(base, signal),
        fetchGroups(base, signal, 'include'),
        fetchDevices(base, { groupId, pageSize: 100, signal, credentials: 'include' }).catch(() => ({ devices: [], next_page_token: '' })),
      ])
      if (signal?.aborted) return
      setSites(sitesRes.sites)
      setGroup(groupsRes.groups.find((g) => g.id === groupId) ?? null)
      setDeviceCount(devRes.devices.length)
    } catch (e) {
      if (!signal?.aborted) setGroupErr(formatUserError(e, t, 'groups.error'))
    } finally {
      if (!signal?.aborted) setLoadingGroup(false)
    }
  }, [base, groupId, t])

  useEffect(() => {
    if (!base || !admin) return
    const c = new AbortController()
    void loadGroup(c.signal)
    return () => c.abort()
  }, [base, admin, loadGroup])

  const policy = useGroupPolicy(base, groupId, Boolean(base && admin && group))

  const siteName = useMemo(() => {
    if (!group) return ''
    return sites.find((s) => s.id === group.site_id)?.name ?? shortId(group.site_id)
  }, [group, sites])

  const performTabNav = useCallback((tab: GroupTab) => {
    bypassBlockerRef.current = true
    void navigate({ to: '/groups/$groupId', params: { groupId }, search: { tab } })
      .finally(() => { bypassBlockerRef.current = false })
  }, [groupId, navigate])

  const setTab = (tab: GroupTab) => {
    if (tab === activeTab) return
    if (tabControlsRef.current.dirty) {
      setPendingTab(tab)
      return
    }
    performTabNav(tab)
  }

  const unsavedOpen = pendingTab !== null || blocker.status === 'blocked'
  const unsavedBusy = policy.busy || savingUnsaved

  const handleUnsavedCancel = () => {
    if (unsavedBusy) return
    setPendingTab(null)
    if (blocker.status === 'blocked') blocker.reset()
  }

  const handleUnsavedDiscard = () => {
    if (unsavedBusy) return
    const nextTab = pendingTab
    setPendingTab(null)
    tabControlsRef.current.discard()
    tabControlsRef.current = CLEAN_TAB_CONTROLS
    setTabDirty(false)
    if (nextTab) {
      performTabNav(nextTab)
    } else if (blocker.status === 'blocked') {
      bypassBlockerRef.current = true
      blocker.proceed()
      queueMicrotask(() => { bypassBlockerRef.current = false })
    }
  }

  const handleUnsavedSaveFirst = async () => {
    if (unsavedBusy) return
    setSavingUnsaved(true)
    try {
      const saved = await tabControlsRef.current.saveDraft()
      if (!saved) {
        // Keep the user on the current tab so validation/conflict errors are visible.
        setPendingTab(null)
        if (blocker.status === 'blocked') blocker.reset()
        return
      }
      const nextTab = pendingTab
      setPendingTab(null)
      tabControlsRef.current = CLEAN_TAB_CONTROLS
      setTabDirty(false)
      if (nextTab) {
        performTabNav(nextTab)
      } else if (blocker.status === 'blocked') {
        bypassBlockerRef.current = true
        blocker.proceed()
        queueMicrotask(() => { bypassBlockerRef.current = false })
      }
    } finally {
      setSavingUnsaved(false)
    }
  }

  const handleUpdateGroup = async (patch: { name?: string; device_mode?: DeviceMode }) => {
    if (!base || !group || !canManage || busyGroup) return
    setBusyGroup(true)
    setGroupErr('')
    try {
      const updated = await updateGroup(base, group.id, patch)
      setGroup(updated)
      setRenaming(null)
      reloadTaxonomy()
      toast({ tone: 'ok', title: t('org.saved') })
    } catch (e) {
      setGroupErr(formatUserError(e, t, 'groups.error'))
    } finally {
      setBusyGroup(false)
    }
  }

  const handleDeleteGroup = async () => {
    if (!base || !group || !canManage || busyGroup) return
    const ok = await askConfirm(t('org.deleteGroupConfirm', { name: group.name }), { danger: true, title: t('org.deleteGroup', { name: group.name }), confirmLabel: t('org.deleteGroupAction') })
    if (!ok) return
    setBusyGroup(true)
    setGroupErr('')
    try {
      await deleteGroup(base, group.id)
      reloadTaxonomy()
      toast({ tone: 'ok', title: t('org.deleted', { name: group.name }) })
      bypassBlockerRef.current = true
      void navigate({ to: '/groups' }).finally(() => { bypassBlockerRef.current = false })
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && e.code === 'in_use') {
        setGroupErr(t('org.inUse'))
      } else {
        setGroupErr(formatUserError(e, t, 'groups.error'))
      }
    } finally {
      setBusyGroup(false)
    }
  }

  if (!base) {
    return (
      <div className="p-4 sm:p-6">
        <div className="rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">
          {t('live.unavailable')}
        </div>
      </div>
    )
  }

  if (loadingGroup && !group) {
    return (
      <div className="space-y-4 p-4 sm:p-6">
        <Link to="/groups" className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 hover:text-ink">
          <ArrowLeft className="size-3.5" />{t('groupHub.back')}
        </Link>
        <p className="text-[13px] text-ink-3">{t('live.loading')}</p>
      </div>
    )
  }

  if (!group) {
    return (
      <div className="space-y-4 p-4 sm:p-6">
        <Link to="/groups" className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 hover:text-ink">
          <ArrowLeft className="size-3.5" />{t('groupHub.back')}
        </Link>
        <Card className="p-6 text-[13px] text-ink-2">
          {groupErr || t('groupHub.notFound')}
        </Card>
      </div>
    )
  }

  const tabs: { id: GroupTab; label: string; icon: typeof LayoutGrid }[] = [
    { id: 'kiosk', label: t('groupHub.tabs.kiosk'), icon: LayoutGrid },
    { id: 'apps', label: t('groupHub.tabs.apps'), icon: Package },
    { id: 'web', label: t('groupHub.tabs.web'), icon: Globe },
    { id: 'security', label: t('groupHub.tabs.security'), icon: ShieldCheck },
    { id: 'devices', label: t('groupHub.tabs.devices'), icon: Smartphone },
  ]

  const detail = policy.detail

  return (
    <div className="pb-10" data-testid="group-hub-root">
      <div className="px-4 pt-4 pb-4 sm:px-6 sm:pt-6">
        <div className="flex flex-wrap items-center gap-2">
          <Link to="/groups" className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 hover:text-ink">
            <ArrowLeft className="size-3.5" />{t('groupHub.back')}
          </Link>
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={loadingGroup || policy.loading} onClick={() => { void loadGroup(); void policy.reload() }}>
              <RefreshCw className="size-3.5" />{t('live.reload')}
            </Button>
            {canManage && renaming === null && (
              <>
                <Button size="sm" disabled={busyGroup} onClick={() => setRenaming(group.name)}>
                  <Pencil className="size-3.5" />{t('groupHub.rename')}
                </Button>
                <Button size="sm" variant="danger" disabled={busyGroup} aria-label={t('org.deleteGroup', { name: group.name })} onClick={() => void handleDeleteGroup()}>
                  <Trash2 className="size-3.5" />{t('common.delete')}
                </Button>
              </>
            )}
          </div>
        </div>

        <div className="mt-3 flex flex-wrap items-center gap-3">
          {renaming !== null ? (
            <form
              className="flex flex-wrap items-center gap-2"
              onSubmit={(e) => {
                e.preventDefault()
                const next = renaming.trim()
                if (!next || next === group.name) { setRenaming(null); return }
                void handleUpdateGroup({ name: next })
              }}
            >
              <input
                value={renaming}
                onChange={(e) => setRenaming(e.target.value)}
                aria-label={t('groups.renameInput', { name: group.name })}
                autoFocus
                className={inputCls + ' h-9 max-w-[260px]'}
              />
              <Button type="submit" size="sm" variant="primary" disabled={busyGroup} aria-label={t('common.save')}>
                <Check className="size-3.5" />
              </Button>
              <Button type="button" size="sm" variant="ghost" disabled={busyGroup} onClick={() => setRenaming(null)} aria-label={t('common.cancel')}>
                <X className="size-3.5" />
              </Button>
            </form>
          ) : (
            <h1 className="font-display text-[28px] leading-none font-semibold uppercase sm:text-[34px]">{group.name}</h1>
          )}

          {canManage ? (
            <select
              className={selectCls}
              value={group.device_mode}
              disabled={busyGroup}
              aria-label={t('org.modeOf', { name: group.name })}
              onChange={(e) => void handleUpdateGroup({ device_mode: e.target.value as DeviceMode })}
            >
              {MODES.map((m) => <option key={m} value={m}>{t('org.mode.' + m)}</option>)}
            </select>
          ) : (
            <Badge>{t('org.mode.' + group.device_mode)}</Badge>
          )}
        </div>

        <div className="mt-2 flex flex-wrap items-center gap-2 text-[13px] text-ink-2">
          <span className="inline-flex items-center gap-1.5">
            <Layers className="size-3.5 text-ink-3" aria-hidden />
            <span>{siteName}</span>
          </span>
          <span className="text-ink-3">·</span>
          <span className="font-mono text-[13px]">{t('kiosk.devicesN', { n: fmtNum(deviceCount) })}</span>
          {detail && (
            <>
              <span className="text-ink-3">·</span>
              {detail.published_version != null ? (
                <Badge tone="ok">{t('groups.policyPublished', { v: detail.published_version })}</Badge>
              ) : (
                <Badge tone="neutral">{t('groups.policyNever')}</Badge>
              )}
              {detail.has_draft && <Badge tone="warn">{t('groups.policyDraft')}</Badge>}
              <span className="font-mono text-[12px] text-ink-3">{t('groupHub.revisionLabel', { n: detail.revision })}</span>
            </>
          )}
        </div>

        {groupErr && (
          <p role="alert" className="mt-3 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
            {groupErr}
          </p>
        )}
      </div>

      <div className="sticky top-0 z-10 border-b border-line bg-paper px-4 sm:px-6">
        <div role="tablist" className="flex gap-1 overflow-x-auto whitespace-nowrap">
          {tabs.map((tab) => {
            const on = activeTab === tab.id
            const Icon = tab.icon
            return (
              <button
                key={tab.id}
                role="tab"
                type="button"
                aria-selected={on}
                onClick={() => setTab(tab.id)}
                className={cx(
                  'relative inline-flex h-11 shrink-0 items-center gap-2 px-3 text-[14px] transition-colors',
                  on ? 'font-semibold text-ink' : 'text-ink-3 hover:text-ink',
                )}
              >
                <Icon className="size-4" aria-hidden />
                <span>{tab.label}</span>
                {on && <span className="absolute inset-x-2 bottom-0 h-[3px] rounded-t-full bg-safety" />}
              </button>
            )
          })}
        </div>
      </div>

      <div className="px-4 pt-5 sm:px-6">
        {activeTab === 'kiosk' && (
          <GroupKioskTab
            base={base}
            groupId={groupId}
            groupName={group.name}
            deviceCount={deviceCount}
            canWrite={canWritePolicy}
            policy={policy}
            onDirtyChange={handleDirtyChange}
            handoff={handoff}
          />
        )}
        {activeTab === 'apps' && (
          <GroupAppsTab
            base={base}
            groupId={groupId}
            groupName={group.name}
            deviceCount={deviceCount}
            canWrite={canWritePolicy}
            policy={policy}
            onDirtyChange={handleDirtyChange}
            handoff={handoff}
          />
        )}
        {activeTab === 'web' && (
          <GroupWebTab
            groupName={group.name}
            deviceCount={deviceCount}
            canWrite={canWritePolicy}
            policy={policy}
            onDirtyChange={handleDirtyChange}
          />
        )}
        {activeTab === 'security' && (
          <GroupSecurityTab
            groupName={group.name}
            deviceCount={deviceCount}
            canWrite={canWritePolicy}
            policy={policy}
            onDirtyChange={handleDirtyChange}
          />
        )}
        {activeTab === 'devices' && (
          <GroupDevicesTab
            base={base}
            groupId={groupId}
            onDevicesChanged={() => void loadGroup()}
          />
        )}
      </div>

      <Modal
        open={unsavedOpen}
        onClose={handleUnsavedCancel}
        closeDisabled={unsavedBusy}
        title={t('groupHub.unsaved.title')}
        footer={
          <>
            <Button size="sm" variant="ghost" disabled={unsavedBusy} onClick={handleUnsavedCancel}>
              {t('groupHub.unsaved.cancel')}
            </Button>
            <Button size="sm" variant="danger" disabled={unsavedBusy} onClick={handleUnsavedDiscard}>
              {t('groupHub.unsaved.discard')}
            </Button>
            <Button size="sm" variant="primary" disabled={unsavedBusy || !tabCanSave} aria-busy={unsavedBusy} onClick={() => void handleUnsavedSaveFirst()}>
              {unsavedBusy && <Loader2 className="size-3.5 animate-spin" aria-hidden />}
              {t('groupHub.unsaved.saveFirst')}
            </Button>
          </>
        }
      >
        <p className="text-[13px] text-ink-2">{t('groupHub.unsaved.body')}</p>
      </Modal>

      {confirmDialog}
    </div>
  )
}

function DemoGroupDetailPage({ groupId }: { groupId: string }) {
  const { t } = useTranslation()
  const g = groupById[groupId]
  return (
    <div className="space-y-4 p-4 sm:p-6">
      <Link to="/groups" className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 hover:text-ink">
        <ArrowLeft className="size-3.5" />{t('groupHub.back')}
      </Link>
      {!g ? (
        <Card className="p-6 text-[13px] text-ink-2">{t('groupHub.notFound')}</Card>
      ) : (
        <>
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="font-display text-[28px] leading-none font-semibold uppercase sm:text-[34px]">{g.name}</h1>
              <Badge>{t('mode.' + g.mode)}</Badge>
              <Badge tone="neutral">{t('shell.sample')}</Badge>
            </div>
            <p className="mt-1.5 text-[13px] text-ink-3">
              {siteById[g.siteId].name} · {t('kiosk.devicesN', { n: fmtNum(g.size) })}
            </p>
          </div>
          <Card className="p-5 text-[13px] text-ink-2">
            {t('groupHub.demoNotice')}
          </Card>
        </>
      )}
    </div>
  )
}
