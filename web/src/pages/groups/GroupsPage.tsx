import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { ArrowRight, Check, Layers, Pencil, Plus, RefreshCw, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { inputCls } from '../../components/Modal'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import {
  ApiError, createGroup, deleteGroup, fetchDevices, fetchGroups, fetchSites, resolveApiBase, updateGroup,
  type ApiGroup, type ApiSite, type DeviceMode,
} from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { fmtNum } from '../../lib/format'
import { ORG_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { useTaxonomy } from '../../app/Taxonomy'
import { useToast } from '../../app/toast'
import { groups as sampleGroups, siteById as sampleSiteById } from '../../mock/data'

const MODES: DeviceMode[] = ['dedicated', 'shared_login', 'shared_anonymous']
const selectCls = 'h-9 rounded-ctl border border-line-strong bg-surface px-2.5 text-[13px] outline-none focus:border-ink'
const MAX_DEVICE_PAGES = 10

export function GroupsPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveGroupsPage />
  return <SampleGroupsPage />
}

function LiveGroupsPage() {
  const { t } = useTranslation()
  const toast = useToast()
  const { admin } = useSession()
  const { reload: reloadTaxonomy } = useTaxonomy()
  const base = useMemo(resolveApiBase, [])
  const canManage = admin != null && ORG_MANAGE_ROLES.has(admin.role)

  const [sites, setSites] = useState<ApiSite[]>([])
  const [groups, setGroups] = useState<ApiGroup[] | null>(null)
  const [counts, setCounts] = useState<Map<string, number> | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const [name, setName] = useState('')
  const [siteId, setSiteId] = useState('')
  const [deviceMode, setDeviceMode] = useState<DeviceMode>('dedicated')
  const [renaming, setRenaming] = useState<{ id: string; name: string } | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    setLoading(true)
    setErr('')
    try {
      const [sitesRes, groupsRes] = await Promise.all([
        fetchSites(base, signal),
        fetchGroups(base, signal, 'include'),
      ])
      if (signal?.aborted) return
      setSites(sitesRes.sites)
      setGroups(groupsRes.groups)
      setSiteId((prev) => prev || sitesRes.sites[0]?.id || '')

      const map = new Map<string, number>()
      let token = ''
      for (let page = 0; page < MAX_DEVICE_PAGES; page++) {
        const res = await fetchDevices(base, {
          pageSize: 100,
          pageToken: token || undefined,
          signal,
          credentials: 'include',
        })
        for (const d of res.devices) {
          map.set(d.group_id, (map.get(d.group_id) ?? 0) + 1)
        }
        token = res.next_page_token
        if (!token || signal?.aborted) break
      }
      if (!signal?.aborted) setCounts(map)
    } catch (e) {
      if (!signal?.aborted) setErr(formatUserError(e, t, 'groups.error'))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [base, t])

  useEffect(() => {
    if (!base || !admin) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [base, admin, load])

  const siteNameById = useMemo(() => new Map(sites.map((s) => [s.id, s.name])), [sites])

  const mutate = async (fn: () => Promise<unknown>, okText: string): Promise<boolean> => {
    setBusy(true)
    setErr('')
    try {
      await fn()
      toast({ tone: 'ok', title: okText })
      reloadTaxonomy()
      await load()
      return true
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && e.code === 'in_use') {
        setErr(t('org.inUse'))
      } else {
        setErr(formatUserError(e, t, 'groups.error'))
      }
      return false
    } finally {
      setBusy(false)
    }
  }

  const effectiveSiteId = siteId || sites[0]?.id || ''

  return (
    <div className="pb-10">
      <PageHeader
        title={t('groups.title')}
        subtitle={t('groups.subtitle')}
        actions={
          <Button size="sm" onClick={() => void load()} disabled={loading || busy}>
            <RefreshCw className="size-3.5" />{t('live.reload')}
          </Button>
        }
      />

      {!base && (
        <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">
          {t('live.unavailable')}
        </div>
      )}

      {base && (
        <div className="space-y-4 px-6">
          <Card className="overflow-hidden">
            <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
              <Layers className="size-4 text-ink-3" aria-hidden />
              <MechLabel>{t('groups.listTitle')}</MechLabel>
              <Badge tone="ok">{t('shell.live')}</Badge>
              {groups != null && <Badge tone="neutral">{fmtNum(groups.length)}</Badge>}
            </div>

            {err && (
              <p role="alert" className="border-b border-line bg-danger-soft/40 px-5 py-3 text-[13px] text-danger">
                {err}
              </p>
            )}

            {loading && groups == null && (
              <p className="p-5 text-[13px] text-ink-3">{t('live.loading')}</p>
            )}

            {!loading && groups != null && groups.length === 0 && (
              <div className="p-8 text-center text-[13px] text-ink-3">
                <p>{t('groups.empty')}</p>
                {sites.length === 0 && (
                  <p className="mt-2">
                    <Link to="/organization" className="font-medium text-ink underline underline-offset-2">
                      {t('groups.createSiteFirst')} →
                    </Link>
                  </p>
                )}
              </div>
            )}

            {groups != null && groups.length > 0 && (
              <div className="overflow-x-auto">
                <table className="w-full min-w-[760px] text-left text-[13px]">
                  <thead className="bg-sunken">
                    <tr className="h-9 border-b border-line">
                      <th className="px-5 font-normal"><MechLabel>{t('groups.col.name')}</MechLabel></th>
                      <th className="px-4 font-normal"><MechLabel>{t('groups.col.site')}</MechLabel></th>
                      <th className="px-4 font-normal"><MechLabel>{t('groups.col.devices')}</MechLabel></th>
                      <th className="px-4 font-normal"><MechLabel>{t('groups.col.mode')}</MechLabel></th>
                      <th className="px-4 font-normal"><MechLabel>{t('groups.col.links')}</MechLabel></th>
                      {canManage && <th className="px-5 text-right font-normal"><MechLabel>{t('groups.col.actions')}</MechLabel></th>}
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {groups.map((g) => {
                      const isRenaming = renaming?.id === g.id
                      const count = counts?.get(g.id) ?? 0
                      return (
                        <tr key={g.id} data-testid={`group-row-${g.id}`} className="hover:bg-sunken/40">
                          <td className="px-5 py-3 font-medium">
                            {isRenaming ? (
                              <form
                                className="flex items-center gap-1.5"
                                onSubmit={(e) => {
                                  e.preventDefault()
                                  const nextName = renaming.name.trim()
                                  if (!nextName || nextName === g.name) { setRenaming(null); return }
                                  void mutate(() => updateGroup(base, g.id, { name: nextName }), t('org.saved'))
                                    .then((ok) => { if (ok) setRenaming(null) })
                                }}
                              >
                                <input
                                  value={renaming.name}
                                  onChange={(e) => setRenaming({ id: g.id, name: e.target.value })}
                                  aria-label={t('groups.renameInput', { name: g.name })}
                                  autoFocus
                                  className={inputCls + ' h-8 max-w-[220px]'}
                                />
                                <Button type="submit" size="sm" variant="primary" disabled={busy} aria-label={t('common.save')}>
                                  <Check className="size-3.5" />
                                </Button>
                                <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => setRenaming(null)} aria-label={t('common.cancel')}>
                                  <X className="size-3.5" />
                                </Button>
                              </form>
                            ) : (
                              <span>{g.name}</span>
                            )}
                          </td>
                          <td className="px-4 py-3 text-ink-2">{siteNameById.get(g.site_id) ?? '—'}</td>
                          <td className="px-4 py-3 font-mono text-[12px] tnum">
                            {counts == null ? '—' : fmtNum(count)}
                          </td>
                          <td className="px-4 py-3">
                            {canManage ? (
                              <select
                                className={selectCls}
                                value={g.device_mode}
                                disabled={busy}
                                aria-label={t('org.modeOf', { name: g.name })}
                                onChange={(e) => void mutate(() => updateGroup(base, g.id, { device_mode: e.target.value as DeviceMode }), t('org.saved'))}
                              >
                                {MODES.map((m) => <option key={m} value={m}>{t('org.mode.' + m)}</option>)}
                              </select>
                            ) : (
                              <Badge>{t('org.mode.' + g.device_mode)}</Badge>
                            )}
                          </td>
                          <td className="px-4 py-3">
                            <div className="flex flex-wrap gap-3 text-[12px]">
                              <Link to="/policies" className="inline-flex items-center gap-1 font-medium text-ink-2 hover:text-ink hover:underline">
                                {t('nav.policies')}<ArrowRight className="size-3" />
                              </Link>
                              <Link to="/enrollment" className="inline-flex items-center gap-1 font-medium text-ink-2 hover:text-ink hover:underline">
                                {t('nav.enrollment')}<ArrowRight className="size-3" />
                              </Link>
                            </div>
                          </td>
                          {canManage && (
                            <td className="px-5 py-3 text-right">
                              <div className="inline-flex items-center gap-1">
                                <Button
                                  size="sm"
                                  variant="ghost"
                                  disabled={busy}
                                  aria-label={t('groups.renameGroup', { name: g.name })}
                                  onClick={() => setRenaming({ id: g.id, name: g.name })}
                                >
                                  <Pencil className="size-3.5" />
                                </Button>
                                <Button
                                  size="sm"
                                  variant="ghost"
                                  disabled={busy}
                                  aria-label={t('org.deleteGroup', { name: g.name })}
                                  onClick={() => {
                                    void askConfirm(t('org.deleteConfirm', { name: g.name }), { danger: true }).then((ok) => {
                                      if (ok) void mutate(() => deleteGroup(base, g.id), t('org.deleted', { name: g.name }))
                                    })
                                  }}
                                >
                                  <Trash2 className="size-3.5" />
                                </Button>
                              </div>
                            </td>
                          )}
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}

            {canManage && (
              <form
                className="flex flex-wrap items-center gap-2 border-t border-line bg-sunken/40 p-4"
                onSubmit={(e) => {
                  e.preventDefault()
                  const trimmed = name.trim()
                  if (!trimmed || !effectiveSiteId) return
                  void mutate(
                    () => createGroup(base, { site_id: effectiveSiteId, name: trimmed, device_mode: deviceMode }),
                    t('org.groupCreated', { name: trimmed }),
                  ).then((ok) => { if (ok) setName('') })
                }}
              >
                <input
                  className={inputCls + ' min-w-[180px] flex-1'}
                  placeholder={t('org.groupName')}
                  aria-label={t('org.groupName')}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
                <select
                  className={selectCls}
                  aria-label={t('org.groupSite')}
                  value={effectiveSiteId}
                  onChange={(e) => setSiteId(e.target.value)}
                >
                  {sites.length === 0 && <option value="">{t('groups.noSitesOption')}</option>}
                  {sites.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
                </select>
                <select
                  className={selectCls}
                  aria-label={t('org.groupMode')}
                  value={deviceMode}
                  onChange={(e) => setDeviceMode(e.target.value as DeviceMode)}
                >
                  {MODES.map((m) => <option key={m} value={m}>{t('org.mode.' + m)}</option>)}
                </select>
                <Button type="submit" variant="primary" disabled={busy || !effectiveSiteId || !name.trim()}>
                  <Plus className="size-4" />{t('org.addGroup')}
                </Button>
              </form>
            )}
          </Card>
        </div>
      )}
      {confirmDialog}
    </div>
  )
}

function SampleGroupsPage() {
  const { t } = useTranslation()
  return (
    <div className="pb-10">
      <PageHeader title={t('groups.title')} subtitle={t('groups.subtitle')} />
      <div className="px-6">
        <Card className="overflow-hidden">
          <div className="flex items-center gap-2 border-b border-line px-5 py-3">
            <Layers className="size-4 text-ink-3" aria-hidden />
            <MechLabel>{t('groups.listTitle')}</MechLabel>
            <Badge tone="neutral">{t('shell.sample')}</Badge>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full min-w-[680px] text-left text-[13px]">
              <thead className="bg-sunken">
                <tr className="h-9 border-b border-line">
                  <th className="px-5 font-normal"><MechLabel>{t('groups.col.name')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('groups.col.site')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('groups.col.devices')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('groups.col.mode')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('groups.col.links')}</MechLabel></th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {sampleGroups.map((g) => (
                  <tr key={g.id} className="hover:bg-sunken/40">
                    <td className="px-5 py-3 font-medium">{g.name}</td>
                    <td className="px-4 py-3 text-ink-2">{sampleSiteById[g.siteId].name}</td>
                    <td className="px-4 py-3 font-mono text-[12px] tnum">{fmtNum(g.size)}</td>
                    <td className="px-4 py-3"><Badge>{t('mode.' + g.mode)}</Badge></td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap gap-3 text-[12px]">
                        <Link to="/policies" className="inline-flex items-center gap-1 font-medium text-ink-2 hover:text-ink hover:underline">
                          {t('nav.policies')}<ArrowRight className="size-3" />
                        </Link>
                        <Link to="/enrollment" className="inline-flex items-center gap-1 font-medium text-ink-2 hover:text-ink hover:underline">
                          {t('nav.enrollment')}<ArrowRight className="size-3" />
                        </Link>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      </div>
    </div>
  )
}
