import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { KeyRound, Plus, ShieldOff, Trash2, Building2, Layers, Users } from 'lucide-react'
import { Badge, Button, Card, IconTile } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { inputCls } from '../../components/Modal'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import {
  ApiError, createGroup, createSite, deleteGroup, deleteSite, fetchAdmins, inviteAdmin, resetAdminPassword, resetAdminTwoFactor,
  resolveApiBase, updateAdmin, updateGroup, updateSite,
  type AdminRole, type ApiResetLink, type ApiTenantAdmin, type DeviceMode,
} from '../../lib/api'
import { ADMINS_MANAGE_ROLES, ORG_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { SettingsTabs } from '../../app/AppTabs'
import { SecurityCard } from '../settings/SecurityCard'
import { useTaxonomy } from '../../app/Taxonomy'
import { useToast } from '../../app/toast'
import { formatEmailError, formatUserError } from '../../lib/errors'
import { DeviceModeOptions, EditionNotice, useLocked } from '../../components/EditionNotice'

const ROLES: AdminRole[] = ['owner', 'admin', 'operator_manager', 'helpdesk', 'viewer']
const ZONES: string[] = (() => {
  const intl = Intl as unknown as { supportedValuesOf?: (k: string) => string[] }
  return intl.supportedValuesOf?.('timeZone') ?? ['Asia/Jakarta', 'Asia/Makassar', 'Asia/Jayapura', 'UTC']
})()
const selectCls = 'h-10 rounded-ctl border border-line-strong bg-surface px-2 text-[13px] outline-none focus:border-ink'

/**
 * Sites, device groups and admins (pilot plan Task 6). The server decides every request;
 * this page only hides what the role cannot do. Deleting a site or group that devices,
 * operators or tokens still use is refused by the server (409) and explained here.
 */
export function OrganizationPage() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && !!base && !!admin
  const canOrg = live && ORG_MANAGE_ROLES.has(admin!.role)
  const canAdmins = live && ADMINS_MANAGE_ROLES.has(admin!.role)
  return (
    <div className="pb-8">
      <PageHeader title={t('org.title')} subtitle={t('org.subtitle')} />
      <div className="mb-4"><SettingsTabs /></div>
      {!live && <p className="px-6 text-[13px] text-ink-3">{t('org.liveOnly')}</p>}
      {live && !canOrg && !canAdmins && <p className="px-6 text-[13px] text-ink-3">{t('org.noAccess')}</p>}
      {canOrg && base && <SitesAndGroups base={base} />}
      {canAdmins && base && <Admins base={base} selfId={admin!.id} />}
      {live && <div className="px-6 pt-4"><SecurityCard /></div>}
    </div>
  )
}

function failure(t: TFunction, e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status === 409 && e.code === 'in_use') return t('org.inUse')
    if (e.status === 409 && e.code === 'last_owner') return t('org.lastOwner')
  }
  return formatUserError(e, t, 'org.error')
}

type FenceDraft = { latitude: string; longitude: string; radius_m: string }

function parseFenceDraft(d: FenceDraft): { kind: 'empty' } | { kind: 'set'; value: { latitude: number; longitude: number; radius_m: number } } | { kind: 'invalid' } {
  const latRaw = d.latitude.trim()
  const lonRaw = d.longitude.trim()
  const radRaw = d.radius_m.trim()
  if (!latRaw && !lonRaw && !radRaw) return { kind: 'empty' }
  if (!latRaw || !lonRaw || !radRaw) return { kind: 'invalid' }
  const latitude = Number(latRaw)
  const longitude = Number(lonRaw)
  const radius_m = Number(radRaw)
  if (!Number.isFinite(latitude) || latitude < -90 || latitude > 90) return { kind: 'invalid' }
  if (!Number.isFinite(longitude) || longitude < -180 || longitude > 180) return { kind: 'invalid' }
  if (!Number.isInteger(radius_m) || radius_m < 10 || radius_m > 100000) return { kind: 'invalid' }
  return { kind: 'set', value: { latitude, longitude, radius_m } }
}

function SitesAndGroups({ base }: { base: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { sites, groups, reload } = useTaxonomy()
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const geoLocked = useLocked('geofence')
  const [site, setSite] = useState({ name: '', time_zone: 'Asia/Jakarta', latitude: '', longitude: '', radius_m: '' })
  const [editingFence, setEditingFence] = useState<(FenceDraft & { id: string }) | null>(null)
  const [group, setGroup] = useState({ site_id: '', name: '', device_mode: 'dedicated' as DeviceMode })
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const run = async (fn: () => Promise<unknown>, ok: string): Promise<boolean> => {
    setBusy(true); setErr('')
    try { await fn(); toast({ tone: 'ok', title: ok }); reload(); return true } catch (e) { setErr(failure(t, e)); return false } finally { setBusy(false) }
  }
  const siteId = group.site_id || sites[0]?.id || ''
  return (
    <div className="grid gap-4 px-6 lg:grid-cols-2">
      <Card className="overflow-hidden">
        <div className="card-head"><IconTile size="sm"><Building2 className="size-4" /></IconTile><h2>{t('org.sites')}</h2></div>
        <ul className="max-h-[420px] divide-y divide-line overflow-auto">
          {sites.map((s) => {
            const hasFence = s.latitude != null && s.longitude != null && s.radius_m != null
            const isEditing = editingFence?.id === s.id
            return (
              <li key={s.id} className="px-5 py-2 text-[13px]">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{s.name}</span>
                  <span className="text-[12px] text-ink-3">{s.time_zone}</span>
                  {hasFence && <span className="font-mono text-[11px] text-ink-3">{s.latitude!.toFixed(4)}, {s.longitude!.toFixed(4)} · {s.radius_m} m</span>}
                  <span className="ml-auto flex gap-1">
                    <Button size="sm" disabled={busy} onClick={() => {
                      setErr('')
                      setEditingFence(isEditing ? null : {
                        id: s.id,
                        latitude: s.latitude != null ? String(s.latitude) : '',
                        longitude: s.longitude != null ? String(s.longitude) : '',
                        radius_m: s.radius_m != null ? String(s.radius_m) : '',
                      })
                    }}>{t('org.geofence')}</Button>
                    <Button size="sm" disabled={busy} onClick={() => {
                      const name = window.prompt(t('org.renamePrompt'), s.name)
                      if (name && name.trim() !== s.name) void run(() => updateSite(base, s.id, { name: name.trim() }), t('org.saved'))
                    }}>{t('org.rename')}</Button>
                    <Button size="sm" variant="ghost" disabled={busy} aria-label={t('org.deleteSite', { name: s.name })} onClick={() => {
                      void askConfirm(t('org.deleteConfirm', { name: s.name }), { danger: true, title: t('org.deleteSite', { name: s.name }), confirmLabel: t('org.deleteSite', { name: s.name }) }).then((ok) => {
                        if (ok) void run(() => deleteSite(base, s.id), t('org.deleted', { name: s.name }))
                      })
                    }}><Trash2 className="size-3.5" /></Button>
                  </span>
                </div>
                {isEditing && editingFence && (
                  <form className="mt-2 flex flex-wrap items-center gap-2 border-t border-line pt-2" onSubmit={(e) => {
                    e.preventDefault()
                    const parsed = parseFenceDraft(editingFence)
                    if (parsed.kind === 'invalid') { setErr(t('org.geofenceInvalid')); return }
                    const patch = parsed.kind === 'empty'
                      ? { latitude: null, longitude: null, radius_m: null }
                      : parsed.value
                    void run(() => updateSite(base, s.id, patch), t('org.saved')).then((ok) => { if (ok) setEditingFence(null) })
                  }}>
                    <input className={inputCls + ' w-[130px]'} type="number" step="any" placeholder={t('org.geofenceLat')} aria-label={t('org.geofenceLat')}
                      value={editingFence.latitude} onChange={(e) => setEditingFence({ ...editingFence, latitude: e.target.value })} />
                    <input className={inputCls + ' w-[135px]'} type="number" step="any" placeholder={t('org.geofenceLon')} aria-label={t('org.geofenceLon')}
                      value={editingFence.longitude} onChange={(e) => setEditingFence({ ...editingFence, longitude: e.target.value })} />
                    <input className={inputCls + ' w-[140px]'} type="number" min={10} max={100000} step={1} placeholder={t('org.geofenceRadius')} aria-label={t('org.geofenceRadius')}
                      value={editingFence.radius_m} onChange={(e) => setEditingFence({ ...editingFence, radius_m: e.target.value })} />
                    <Button type="submit" size="sm" variant="primary" disabled={busy || geoLocked}>{t('org.geofenceSave')}</Button>
                    <EditionNotice feature="geofence" className="w-full" />
                    {hasFence && (
                      <Button type="button" size="sm" disabled={busy} onClick={() => {
                        void run(() => updateSite(base, s.id, { latitude: null, longitude: null, radius_m: null }), t('org.saved')).then((ok) => { if (ok) setEditingFence(null) })
                      }}>{t('org.geofenceClear')}</Button>
                    )}
                    <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => setEditingFence(null)}>{t('org.geofenceCancel')}</Button>
                  </form>
                )}
              </li>
            )
          })}
        </ul>
        <form className="flex flex-wrap gap-2 border-t border-line p-4" onSubmit={(e) => {
          e.preventDefault()
          if (!site.name.trim()) return
          const parsed = parseFenceDraft(site)
          if (parsed.kind === 'invalid') { setErr(t('org.geofenceInvalid')); return }
          const body = parsed.kind === 'set'
            ? { name: site.name.trim(), time_zone: site.time_zone, ...parsed.value }
            : { name: site.name.trim(), time_zone: site.time_zone }
          void run(() => createSite(base, body), t('org.siteCreated', { name: site.name.trim() }))
            .then((ok) => { if (ok) setSite((s) => ({ ...s, name: '', latitude: '', longitude: '', radius_m: '' })) })
        }}>
          <input className={inputCls + ' min-w-[160px] flex-1'} placeholder={t('org.siteName')} aria-label={t('org.siteName')} value={site.name} onChange={(e) => setSite({ ...site, name: e.target.value })} />
          <input className={inputCls + ' w-[170px]'} list="org-zones" aria-label={t('org.timeZone')} value={site.time_zone} onChange={(e) => setSite({ ...site, time_zone: e.target.value })} />
          <datalist id="org-zones">{ZONES.map((z) => <option key={z} value={z} />)}</datalist>
          <input className={inputCls + ' w-[125px]'} type="number" step="any" placeholder={t('org.geofenceLat')} aria-label={t('org.geofenceLat')} disabled={geoLocked} value={site.latitude} onChange={(e) => setSite({ ...site, latitude: e.target.value })} />
          <input className={inputCls + ' w-[130px]'} type="number" step="any" placeholder={t('org.geofenceLon')} aria-label={t('org.geofenceLon')} disabled={geoLocked} value={site.longitude} onChange={(e) => setSite({ ...site, longitude: e.target.value })} />
          <input className={inputCls + ' w-[135px]'} type="number" min={10} max={100000} step={1} placeholder={t('org.geofenceRadius')} aria-label={t('org.geofenceRadius')} disabled={geoLocked} value={site.radius_m} onChange={(e) => setSite({ ...site, radius_m: e.target.value })} />
          <Button type="submit" variant="primary" disabled={busy}><Plus className="size-4" />{t('org.addSite')}</Button>
          <EditionNotice feature="geofence" className="w-full" />
        </form>
      </Card>
      <Card className="overflow-hidden">
        <div className="card-head"><IconTile size="sm"><Layers className="size-4" /></IconTile><h2>{t('org.groups')}</h2></div>
        <ul className="max-h-[420px] divide-y divide-line overflow-auto">
          {groups.map((g) => (
            <li key={g.id} className="flex flex-wrap items-center gap-2 px-5 py-2 text-[13px]">
              <span className="font-medium">{g.name}</span>
              <span className="text-ink-3">· {sites.find((s) => s.id === g.site_id)?.name ?? '—'}</span>
              <span className="ml-auto flex items-center gap-1">
                <select className={selectCls} value={g.device_mode} disabled={busy} aria-label={t('org.modeOf', { name: g.name })}
                  onChange={(e) => void run(() => updateGroup(base, g.id, { device_mode: e.target.value as DeviceMode }), t('org.saved'))}>
                  <DeviceModeOptions current={g.device_mode} />
                </select>
                <Button size="sm" variant="ghost" disabled={busy} aria-label={t('org.deleteGroup', { name: g.name })} onClick={() => {
                  void askConfirm(t('org.deleteGroupConfirm', { name: g.name }), { danger: true, title: t('org.deleteGroup', { name: g.name }), confirmLabel: t('org.deleteGroupAction') }).then((ok) => {
                    if (ok) void run(() => deleteGroup(base, g.id), t('org.deleted', { name: g.name }))
                  })
                }}><Trash2 className="size-3.5" /></Button>
              </span>
            </li>
          ))}
        </ul>
        <form className="flex flex-wrap gap-2 border-t border-line p-4" onSubmit={(e) => {
          e.preventDefault()
          if (!group.name.trim() || !siteId) return
          void run(() => createGroup(base, { site_id: siteId, name: group.name.trim(), device_mode: group.device_mode }), t('org.groupCreated', { name: group.name.trim() }))
            .then(() => setGroup((g) => ({ ...g, name: '' })))
        }}>
          <input className={inputCls + ' min-w-[140px] flex-1'} placeholder={t('org.groupName')} aria-label={t('org.groupName')} value={group.name} onChange={(e) => setGroup({ ...group, name: e.target.value })} />
          <select className={selectCls} aria-label={t('org.groupSite')} value={siteId} onChange={(e) => setGroup({ ...group, site_id: e.target.value })}>
            {sites.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
          </select>
          <select className={selectCls} aria-label={t('org.groupMode')} value={group.device_mode} onChange={(e) => setGroup({ ...group, device_mode: e.target.value as DeviceMode })}>
            <DeviceModeOptions />
          </select>
          <Button type="submit" variant="primary" disabled={busy || !siteId}><Plus className="size-4" />{t('org.addGroup')}</Button>
          <EditionNotice feature="shift_mode" className="w-full" />
        </form>
      </Card>
      {err && <p role="alert" className="text-[13px] text-danger lg:col-span-2">{err}</p>}
      {confirmDialog}
    </div>
  )
}

function Admins({ base, selfId }: { base: string; selfId: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const [list, setList] = useState<ApiTenantAdmin[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [link, setLink] = useState<{ email: string; r: ApiResetLink } | null>(null)
  const [form, setForm] = useState({ email: '', display_name: '', role: 'helpdesk' as AdminRole })
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const load = useCallback(async (signal?: AbortSignal) => {
    try { setList(await fetchAdmins(base, signal)) } catch (e) { if (!signal?.aborted) setErr(failure(t, e)) }
  }, [base, t])
  useEffect(() => { const c = new AbortController(); void load(c.signal); return () => c.abort() }, [load])
  const run = async (fn: () => Promise<unknown>, ok: string) => {
    setBusy(true); setErr('')
    try { await fn(); toast({ tone: 'ok', title: ok }); await load() } catch (e) { setErr(failure(t, e)) } finally { setBusy(false) }
  }
  const showLink = (email: string, r: ApiResetLink) => setLink({ email, r })
  let linkBox: ReactNode = null
  if (link) {
    linkBox = (
      <div className="m-4 rounded-ctl border border-safety/50 bg-safety-soft p-3 text-[12px] text-safety-ink" data-testid="reset-link-box">
        {link.r.emailed ? <p>{t('org.linkEmailed', { email: link.email })}</p> : <>
          <p className="font-semibold">{t('org.linkOnce', { email: link.email })}</p>
          {link.r.email_error && <p>{formatEmailError(link.r.email_error, t)}</p>}
          <p className="mt-1 break-all font-mono" data-testid="reset-link">{link.r.reset_url}</p>
        </>}
        <Button size="sm" className="mt-2" onClick={() => setLink(null)}>{t('org.linkDone')}</Button>
      </div>
    )
  }
  return (
    <div className="px-6 pt-4">
      <Card className="overflow-hidden">
        <div className="card-head"><IconTile size="sm" tone="warn"><Users className="size-4" /></IconTile><h2>{t('org.admins')}</h2></div>
        {linkBox}
        <ul className="max-h-[420px] divide-y divide-line overflow-auto">
          {(list ?? []).map((a) => (
            <li key={a.id} className="flex flex-wrap items-center gap-2 px-5 py-2 text-[13px]" data-testid={'admin-' + a.email}>
              <span className="font-medium">{a.display_name}</span>
              <span className="font-mono text-[12px] text-ink-2">{a.email}</span>
              {!a.active && <Badge tone="neutral">{t('org.inactive')}</Badge>}
              {a.two_factor && <Badge tone="ok">2FA</Badge>}
              {a.instance_admin && <Badge tone="warn">{t('org.instanceAdmin')}</Badge>}
              {a.locked && <Badge tone="danger">{t('org.locked')}</Badge>}
              <span className="ml-auto flex flex-wrap items-center gap-1">
                <select className={selectCls} value={a.role} disabled={busy} aria-label={t('org.roleOf', { email: a.email })}
                  onChange={(e) => void run(() => updateAdmin(base, a.id, { role: e.target.value as AdminRole }), t('org.saved'))}>
                  {ROLES.map((r) => <option key={r} value={r}>{t('org.role.' + r)}</option>)}
                </select>
                <Button size="sm" disabled={busy} onClick={() => void run(() => updateAdmin(base, a.id, { active: !a.active }), t('org.saved'))}>
                  {a.active ? t('org.deactivate') : t('org.activate')}
                </Button>
                <Button size="sm" disabled={busy || !a.active} aria-label={t('org.resetPassword', { email: a.email })}
                  onClick={() => void run(async () => showLink(a.email, await resetAdminPassword(base, a.id)), t('org.linkCreated'))}>
                  <KeyRound className="size-3.5" />
                </Button>
                {a.two_factor && a.id !== selfId && (
                  <Button size="sm" disabled={busy} aria-label={t('org.reset2fa', { email: a.email })} onClick={() => {
                    void askConfirm(t('org.reset2faConfirm', { email: a.email }), { danger: true, title: t('org.reset2fa', { email: a.email }), confirmLabel: t('org.reset2faAction') }).then((ok) => {
                      if (ok) void run(() => resetAdminTwoFactor(base, a.id), t('org.saved'))
                    })
                  }}><ShieldOff className="size-3.5" /></Button>
                )}
              </span>
            </li>
          ))}
        </ul>
        <form className="flex flex-wrap gap-2 border-t border-line p-4" onSubmit={(e) => {
          e.preventDefault()
          if (!form.email.trim() || !form.display_name.trim()) return
          const email = form.email.trim()
          void run(async () => {
            const r = await inviteAdmin(base, { email, display_name: form.display_name.trim(), role: form.role })
            showLink(r.admin.email, r)
            setForm((f) => ({ ...f, email: '', display_name: '' }))
          }, t('org.adminCreated', { email }))
        }}>
          <input className={inputCls + ' min-w-[160px] flex-1'} placeholder={t('org.adminName')} aria-label={t('org.adminName')} value={form.display_name} onChange={(e) => setForm({ ...form, display_name: e.target.value })} />
          <input className={inputCls + ' min-w-[200px] flex-1'} type="email" placeholder={t('org.adminEmail')} aria-label={t('org.adminEmail')} value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} />
          <select className={selectCls} aria-label={t('org.adminRole')} value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value as AdminRole })}>
            {ROLES.map((r) => <option key={r} value={r}>{t('org.role.' + r)}</option>)}
          </select>
          <Button type="submit" variant="primary" disabled={busy}><Plus className="size-4" />{t('org.invite')}</Button>
        </form>
        <p className="px-5 pb-4 text-[12px] text-ink-3">{t('org.inviteNote')}</p>
        {err && <p role="alert" className="px-5 pb-4 text-[13px] text-danger">{err}</p>}
      </Card>
      {confirmDialog}
    </div>
  )
}
