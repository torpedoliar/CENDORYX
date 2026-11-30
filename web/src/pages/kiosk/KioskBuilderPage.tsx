import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { AnimatePresence, Reorder, motion, useDragControls } from 'motion/react'
import { Check, Eye, EyeOff, GripVertical, Info, KeyRound, Lock, Plus, Rocket, Save, Smartphone, Tablet, Undo2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { groupById, siteById, tenant } from '../../mock/data'
import { fmtNum } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { POLICY_WRITE_ROLES } from '../../lib/roles'
import {
  ApiError, fetchKioskProfiles, fetchPolicyDetail, publishPolicy, resolveApiBase, savePolicyDraft,
  type ApiKioskLayout, type ApiKioskProfile, type ApiPolicyDetail,
} from '../../lib/api'
import {
  catalog, kioskProfiles, packageIdOf, resolveKioskApp,
  type KioskConfig, type KioskProfile,
} from './kioskModel'
import { KioskPreview } from './KioskPreview'

const LAUNCHER_PKG = 'id.cendoryx.agent'
const PKG_RE = /^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$/

const DEFAULT_STRIP: KioskConfig['strip'] = { operator: true, battery: true, wifi: true, clock: true, endShift: true }

function configFromApi(p: ApiKioskProfile): KioskConfig {
  const lay = p.layout ?? {}
  const allow = Array.isArray(p.allowlist) ? p.allowlist : []
  const filtered = allow.length === 1 && allow[0] === LAUNCHER_PKG ? allow : allow.filter((pkg) => pkg !== LAUNCHER_PKG)
  const inferredMode: 'multi' | 'single' =
    lay.mode === 'single' || lay.mode === 'multi' ? lay.mode : filtered.length === 1 && !allow.includes(LAUNCHER_PKG) ? 'single' : 'multi'
  return {
    mode: inferredMode,
    apps: filtered,
    columns: lay.columns === 2 || lay.columns === 3 || lay.columns === 4 ? lay.columns : 2,
    tile: lay.tile === 'l' || lay.tile === 'm' ? lay.tile : 'm',
    showLogo: lay.show_logo ?? true,
    headerTitle: typeof lay.header_title === 'string' && lay.header_title ? lay.header_title : p.group_name.slice(0, 28),
    wallpaper: lay.wallpaper === 'graphite' || lay.wallpaper === 'blueprint' || lay.wallpaper === 'paper' ? lay.wallpaper : 'paper',
    strip: {
      operator: lay.strip?.operator ?? DEFAULT_STRIP.operator,
      battery: lay.strip?.battery ?? DEFAULT_STRIP.battery,
      wifi: lay.strip?.wifi ?? DEFAULT_STRIP.wifi,
      clock: lay.strip?.clock ?? DEFAULT_STRIP.clock,
      endShift: lay.strip?.end_shift ?? DEFAULT_STRIP.endShift,
    },
  }
}

function layoutPayload(cfg: KioskConfig): ApiKioskLayout {
  return {
    mode: cfg.mode,
    columns: cfg.columns,
    tile: cfg.tile,
    wallpaper: cfg.wallpaper,
    header_title: cfg.headerTitle.trim().slice(0, 28),
    show_logo: cfg.showLogo,
    strip: {
      operator: cfg.strip.operator,
      battery: cfg.strip.battery,
      wifi: cfg.strip.wifi,
      clock: cfg.strip.clock,
      end_shift: cfg.strip.endShift,
    },
  }
}

function allowlistFromConfig(cfg: KioskConfig): string[] {
  const unique = Array.from(new Set(cfg.apps.map(packageIdOf)))
  if (unique.length === 0) return []
  if (cfg.mode === 'single') return [unique[0]]
  if (unique.length === 1 && unique[0] === LAUNCHER_PKG) return unique
  return unique.includes(LAUNCHER_PKG) ? unique : [LAUNCHER_PKG, ...unique]
}

async function deriveExitPinVerifier(pin: string): Promise<{ salt: string; hash: string; iterations: number }> {
  const iterations = 120_000
  const salt = crypto.getRandomValues(new Uint8Array(16))
  const key = await crypto.subtle.importKey('raw', new TextEncoder().encode(pin), 'PBKDF2', false, ['deriveBits'])
  const bits = await crypto.subtle.deriveBits({ name: 'PBKDF2', salt, iterations, hash: 'SHA-256' }, key, 256)
  const b64 = (buf: Uint8Array) => btoa(String.fromCharCode(...buf))
  return { salt: b64(salt), hash: b64(new Uint8Array(bits)), iterations }
}

function currentRules(d: ApiPolicyDetail): Record<string, unknown> {
  const versions = Array.isArray(d?.versions) ? d.versions : []
  const draft = versions.find((v) => v.state === 'draft')
  const published = versions.filter((v) => v.state !== 'draft').sort((a, b) => b.version_number - a.version_number)[0]
  return (draft ?? published)?.rules ?? {}
}

export function KioskBuilderPage() {
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  if (mode === 'api' && admin != null && base) {
    return <LiveKioskBuilder base={base} canWrite={POLICY_WRITE_ROLES.has(admin.role)} />
  }
  return <DemoKioskBuilder />
}

/* ── Live group-backed Kiosk Builder ───────────────────────────────────────── */

function LiveKioskBuilder({ base, canWrite }: { base: string; canWrite: boolean }) {
  const { t, i18n } = useTranslation()
  const toast = useToast()
  const [profiles, setProfiles] = useState<ApiKioskProfile[]>([])
  const [selectedGroupId, setSelectedGroupId] = useState('')
  const [baseline, setBaseline] = useState<KioskConfig | null>(null)
  const [draft, setDraft] = useState<KioskConfig | null>(null)
  const [newPin, setNewPin] = useState('')
  const [detail, setDetail] = useState<ApiPolicyDetail | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [reviewOpen, setReviewOpen] = useState(false)
  const [tablet, setTablet] = useState(false)
  const [lang, setLang] = useState<'en' | 'id'>((i18n.language as 'en' | 'id') ?? 'en')

  const loadProfiles = useCallback(async (signal?: AbortSignal, pickGroup?: string) => {
    setLoading(true)
    try {
      const list = await fetchKioskProfiles(base, { signal, credentials: 'include' })
      if (signal?.aborted) return
      setProfiles(list)
      setError('')
      const targetId = pickGroup || selectedGroupId || list[0]?.group_id || ''
      setSelectedGroupId(targetId)
      const chosen = list.find((p) => p.group_id === targetId) ?? list[0]
      if (chosen) {
        const cfg = configFromApi(chosen)
        setBaseline(cfg)
        setDraft(cfg)
      }
    } catch {
      if (!signal?.aborted) setError(t('kiosk.loadError'))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [base, selectedGroupId, t])

  useEffect(() => {
    const c = new AbortController()
    void loadProfiles(c.signal)
    return () => c.abort()
  }, [base]) // initial mount load; group changes use selectGroup

  const active = profiles.find((p) => p.group_id === selectedGroupId) ?? null

  useEffect(() => {
    if (!active) { setDetail(null); return }
    const c = new AbortController()
    fetchPolicyDetail(base, active.policy_id, { signal: c.signal, credentials: 'include' })
      .then((d) => { if (!c.signal.aborted) setDetail(d) })
      .catch(() => { /* detail fetched lazily on save too */ })
    return () => c.abort()
  }, [base, active?.policy_id, active?.revision])

  const selectGroup = (groupId: string) => {
    setSelectedGroupId(groupId)
    setReviewOpen(false)
    setNewPin('')
    setError('')
    const found = profiles.find((p) => p.group_id === groupId)
    if (found) {
      const cfg = configFromApi(found)
      setBaseline(cfg)
      setDraft(cfg)
    }
  }

  const set = <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) =>
    setDraft((d) => (d ? { ...d, [k]: v } : d))
  const setStrip = (k: keyof KioskConfig['strip'], v: boolean) =>
    setDraft((d) => (d ? { ...d, strip: { ...d.strip, [k]: v } } : d))

  const dirty = Boolean(draft && baseline && (JSON.stringify(draft) !== JSON.stringify(baseline) || newPin.trim() !== ''))

  const buildUpdatedRules = async (): Promise<{ revision: number; rules: Record<string, unknown> }> => {
    if (!active || !draft) throw new Error('missing profile')
    const latest = await fetchPolicyDetail(base, active.policy_id, { credentials: 'include' })
    const rules = currentRules(latest)
    const priorKiosk = (rules['kiosk'] as Record<string, unknown> | undefined) ?? {}
    const nextKiosk: Record<string, unknown> = {
      allowlist: allowlistFromConfig(draft),
      layout: layoutPayload(draft),
    }
    if (newPin.trim()) {
      nextKiosk['exit_pin'] = await deriveExitPinVerifier(newPin.trim())
    } else if (priorKiosk['exit_pin']) {
      nextKiosk['exit_pin'] = priorKiosk['exit_pin']
    }
    return { revision: latest.revision, rules: { ...rules, kiosk: nextKiosk } }
  }

  const saveDraft = async () => {
    if (!active || !draft || !canWrite || busy) return
    setBusy(true)
    setError('')
    try {
      const { revision, rules } = await buildUpdatedRules()
      await savePolicyDraft(base, active.policy_id, revision, rules, 'include')
      setNewPin('')
      toast({ tone: 'ok', title: t('kiosk.draftSaved') })
      await loadProfiles(undefined, active.group_id)
    } catch (e) {
      setError(e instanceof ApiError && e.status === 409 ? t('kiosk.conflictError') : e instanceof Error ? e.message : t('kiosk.liveError'))
    } finally {
      setBusy(false)
    }
  }

  const confirmPublish = async () => {
    if (!active || !draft || !canWrite || busy) return
    setBusy(true)
    setError('')
    try {
      let latest = detail ?? await fetchPolicyDetail(base, active.policy_id, { credentials: 'include' })
      if (dirty || !active.has_draft) {
        const { revision, rules } = await buildUpdatedRules()
        latest = await savePolicyDraft(base, active.policy_id, revision, rules, 'include')
      }
      const published = await publishPolicy(base, active.policy_id, latest.revision, 'include')
      setReviewOpen(false)
      setNewPin('')
      toast({ tone: 'ok', title: t('kiosk.publishedToast', { v: published.published_version ?? '?', n: fmtNum(active.device_count) }) })
      await loadProfiles(undefined, active.group_id)
    } catch (e) {
      setError(e instanceof ApiError && e.status === 409 ? t('kiosk.conflictError') : e instanceof Error ? e.message : t('kiosk.liveError'))
    } finally {
      setBusy(false)
    }
  }

  const pinConfigured = Boolean(detail && ((currentRules(detail)['kiosk'] as Record<string, unknown> | undefined)?.['exit_pin']))

  if (loading && profiles.length === 0) {
    return (
      <div className="pb-8">
        <PageHeader title={t('kiosk.title')} subtitle={t('kiosk.subtitle')} />
        <p className="px-6 text-[13px] text-ink-3">{t('kiosk.loading')}</p>
      </div>
    )
  }

  if (!active || !draft) {
    return (
      <div className="pb-8">
        <PageHeader title={t('kiosk.title')} subtitle={t('kiosk.subtitle')} />
        {error && <p role="alert" className="px-6 text-[13px] text-danger">{error}</p>}
        {!error && <p className="px-6 text-[13px] text-ink-3">{t('kiosk.liveNone')}</p>}
      </div>
    )
  }

  return (
    <div className="pb-8">
      <PageHeader
        title={t('kiosk.title')}
        subtitle={t('kiosk.subtitle')}
        actions={
          <div className="flex items-center gap-2">
            <Badge tone="ok">{t('shell.live')}</Badge>
            <select aria-label={t('kiosk.groupLabel')} value={active.group_id} onChange={(e) => selectGroup(e.target.value)}
              className="h-9 min-w-[200px] rounded-ctl border border-line-strong bg-surface px-3 text-[13px] font-medium">
              {profiles.map((p) => (
                <option key={p.group_id} value={p.group_id}>{p.group_name}</option>
              ))}
            </select>
          </div>
        }
      />

      {!canWrite && (
        <div className="mx-6 mb-4 flex items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2">
          <Info className="size-4 shrink-0 text-ink-3" />{t('kiosk.readOnlyNotice')}
        </div>
      )}

      {/* profile & publish bar */}
      <div className="mx-6 mb-4 flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-5 py-3">
        <div>
          <MechLabel>{t('kiosk.assignedTo')}</MechLabel>
          <div className="mt-0.5 flex flex-wrap items-center gap-1.5">
            <Badge>{active.group_name}</Badge>
            <span className="font-mono text-[12px] text-ink-3">{t('kiosk.devicesN', { n: fmtNum(active.device_count) })}</span>
          </div>
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {dirty ? (
            <span className="flex items-center gap-2 text-[13px] font-medium text-safety-ink">
              <span className="size-2 rounded-full bg-safety" />{t('kiosk.draft')}
            </span>
          ) : active.has_draft ? (
            <Badge tone="warn">{t('kiosk.draft')}</Badge>
          ) : active.published_version != null ? (
            <span className="flex items-center gap-1.5 font-mono text-[12px] text-ink-3">
              <Check className="size-3.5 text-ok" />{t('kiosk.published', { v: active.published_version })}
            </span>
          ) : (
            <span className="font-mono text-[12px] text-ink-3">{t('kiosk.neverPublished')}</span>
          )}
          {canWrite && (
            <>
              <Button disabled={!dirty || busy} onClick={() => { if (baseline) { setDraft(baseline); setNewPin('') } }}>
                <Undo2 className="size-4" />{t('kiosk.discard')}
              </Button>
              <Button disabled={!dirty || busy} onClick={() => void saveDraft()}>
                <Save className="size-4" />{t('kiosk.saveDraft')}
              </Button>
              <Button variant="primary" disabled={busy || (!dirty && !active.has_draft)} onClick={() => setReviewOpen(true)}>
                <Rocket className="size-4" />{t('kiosk.reviewOpen')}
              </Button>
            </>
          )}
        </div>
      </div>

      {error && <p role="alert" className="mx-6 mb-4 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">{error}</p>}

      {reviewOpen && (
        <div role="region" aria-label={t('kiosk.reviewTitle')} className="mx-6 mb-4 rounded-card border border-graphite bg-surface p-5">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-[15px] font-semibold">{t('kiosk.reviewTitle')}</h2>
            <Badge tone="info">{t('kiosk.devicesN', { n: fmtNum(active.device_count) })}</Badge>
          </div>
          <p className="mt-1 text-[13px] text-ink-2">{t('kiosk.reviewScope', { group: active.group_name, n: fmtNum(active.device_count) })}</p>
          <div className="mt-3 rounded-ctl border border-line bg-sunken p-3 font-mono text-[12px] text-ink-2 space-y-1">
            <div>allowlist: {allowlistFromConfig(draft).join(', ') || '[] (kiosk off)'}</div>
            <div>layout: mode={draft.mode}, columns={draft.columns}, tile={draft.tile}, wallpaper={draft.wallpaper}, title=&quot;{draft.headerTitle || '—'}&quot;, logo={String(draft.showLogo)}</div>
          </div>
          <div className="mt-4 flex flex-wrap gap-2">
            <Button variant="primary" disabled={busy} onClick={() => void confirmPublish()}>
              <Rocket className="size-4" />{t('kiosk.reviewConfirm')}
            </Button>
            <Button disabled={busy} onClick={() => setReviewOpen(false)}>{t('kiosk.cancelReview')}</Button>
          </div>
        </div>
      )}

      <BuilderWorkspace
        draft={draft}
        set={set}
        setStrip={setStrip}
        readOnly={!canWrite}
        tablet={tablet}
        setTablet={setTablet}
        lang={lang}
        setLang={setLang}
        tenantShort={active.group_name.slice(0, 3).toUpperCase() || tenant.short}
        allowCustomPkg
        exitSlot={
          <div className="space-y-2">
            <p className="font-mono text-[12px] text-ink-3">{pinConfigured ? t('kiosk.pinConfigured') : t('kiosk.pinNotSet')}</p>
            {canWrite && (
              <Field label={t('kiosk.setPinLabel')}>
                <input type="password" inputMode="numeric" maxLength={12} value={newPin} onChange={(e) => setNewPin(e.target.value)}
                  placeholder="••••••" className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[14px] outline-none focus:border-ink" />
              </Field>
            )}
          </div>
        }
      />
    </div>
  )
}

/* ── Demo (browser-only sample mode) ───────────────────────────────────────── */

function DemoKioskBuilder() {
  const { t, i18n } = useTranslation()
  const toast = useToast()
  const [profiles, setProfiles] = useState<KioskProfile[]>(kioskProfiles)
  const [activeId, setActiveId] = useState(kioskProfiles[0].id)
  const active = profiles.find((p) => p.id === activeId)!
  const [draft, setDraft] = useState<KioskConfig>(active.config)
  const [tablet, setTablet] = useState(false)
  const [lang, setLang] = useState<'en' | 'id'>((i18n.language as 'en' | 'id') ?? 'en')
  const dirty = JSON.stringify(draft) !== JSON.stringify(active.config)
  const deviceCount = active.groupIds.reduce((a, g) => a + groupById[g].size, 0)

  const switchProfile = (id: string) => { setActiveId(id); setDraft(profiles.find((p) => p.id === id)!.config) }
  const set = <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => setDraft((d) => ({ ...d, [k]: v }))
  const setStrip = (k: keyof KioskConfig['strip'], v: boolean) => setDraft((d) => ({ ...d, strip: { ...d.strip, [k]: v } }))
  const publish = () => {
    const v = active.version + 1
    setProfiles((ps) => ps.map((p) => (p.id === active.id ? { ...p, version: v, config: draft } : p)))
    toast({ tone: 'ok', title: t('kiosk.publishedToast', { v, n: fmtNum(deviceCount) }), body: t('kiosk.demoBanner') })
  }

  return (
    <div className="pb-8">
      <PageHeader
        title={t('kiosk.title')}
        subtitle={t('kiosk.subtitle')}
        actions={
          <div className="flex rounded-ctl border border-line bg-sunken p-[2px]">
            {profiles.map((p) => (
              <button key={p.id} onClick={() => switchProfile(p.id)} aria-pressed={p.id === activeId}
                className={cx('h-8 rounded-[4px] px-3 text-[13px] font-medium transition-colors', p.id === activeId ? 'border border-line-strong bg-surface text-ink' : 'text-ink-3 hover:text-ink')}>
                {p.name}
              </button>
            ))}
          </div>
        }
      />

      <div className="mx-6 mb-4 flex items-center gap-2 rounded-card border border-safety/50 bg-safety-soft px-4 py-2.5 text-[13px] text-safety-ink" role="note">
        <Info className="size-4 shrink-0" />{t('kiosk.demoBanner')}
      </div>

      <div className="mx-6 mb-4 flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-5 py-3">
        <div>
          <MechLabel>{t('kiosk.assignedTo')}</MechLabel>
          <div className="mt-0.5 flex flex-wrap gap-1.5">
            {active.groupIds.map((g) => <Badge key={g}>{groupById[g].name} · {siteById[groupById[g].siteId].name.split(' ')[0]}</Badge>)}
            <span className="font-mono text-[12px] text-ink-3">{t('kiosk.devicesN', { n: fmtNum(deviceCount) })}</span>
          </div>
        </div>
        <div className="ml-auto flex items-center gap-2">
          {dirty ? (
            <span className="flex items-center gap-2 text-[13px] font-medium text-safety-ink">
              <span className="size-2 rounded-full bg-safety" />{t('kiosk.draft')}
            </span>
          ) : (
            <span className="flex items-center gap-1.5 font-mono text-[12px] text-ink-3">
              <Check className="size-3.5 text-ok" />{t('kiosk.published', { v: active.version })}
            </span>
          )}
          <Button disabled={!dirty} onClick={() => setDraft(active.config)}><Undo2 className="size-4" />{t('kiosk.discard')}</Button>
          <Button variant="primary" disabled={!dirty} onClick={publish}><Rocket className="size-4" />{t('kiosk.publish', { n: fmtNum(deviceCount) })}</Button>
        </div>
      </div>

      <BuilderWorkspace
        draft={draft}
        set={set}
        setStrip={setStrip}
        readOnly={false}
        tablet={tablet}
        setTablet={setTablet}
        lang={lang}
        setLang={setLang}
        tenantShort={tenant.short}
        allowCustomPkg={false}
        exitSlot={<PinRow />}
      />
    </div>
  )
}

/* ── Shared workspace (apps + layout/branding/strip + preview) ─────────────── */

function BuilderWorkspace({
  draft, set, setStrip, readOnly, tablet, setTablet, lang, setLang, tenantShort, allowCustomPkg, exitSlot,
}: {
  draft: KioskConfig
  set: <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => void
  setStrip: (k: keyof KioskConfig['strip'], v: boolean) => void
  readOnly: boolean
  tablet: boolean
  setTablet: (v: boolean) => void
  lang: 'en' | 'id'
  setLang: (v: 'en' | 'id') => void
  tenantShort: string
  allowCustomPkg: boolean
  exitSlot: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <div className="grid gap-4 px-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]">
      <div className="space-y-4">
        <AppsEditor draft={draft} setApps={(apps) => set('apps', apps)} readOnly={readOnly} allowCustomPkg={allowCustomPkg} />
      </div>
      <div className="space-y-4">
        <Section title={t('kiosk.layout')}>
          <Field label={t('kiosk.mode')}>
            <Segmented label={t('kiosk.mode')} value={draft.mode} onChange={(v) => { if (!readOnly) set('mode', v) }}
              options={[{ value: 'multi', label: t('kiosk.multi') }, { value: 'single', label: t('kiosk.single') }]} />
            {draft.mode === 'single' && <Hint>{t('kiosk.singleHint')} {t('kiosk.singleNeedsOne')}</Hint>}
          </Field>
          {draft.mode === 'multi' && <>
            <Field label={t('kiosk.columns')}>
              <Segmented label={t('kiosk.columns')} value={String(draft.columns) as '2' | '3' | '4'}
                onChange={(v) => { if (!readOnly) set('columns', Number(v) as 2 | 3 | 4) }}
                options={[{ value: '2', label: '2' }, { value: '3', label: '3' }, { value: '4', label: '4' }]} />
              <Hint>{t('kiosk.perPage')}</Hint>
            </Field>
            <Field label={t('kiosk.tileSize')}>
              <Segmented label={t('kiosk.tileSize')} value={draft.tile} onChange={(v) => { if (!readOnly) set('tile', v) }}
                options={[{ value: 'm', label: t('kiosk.tile.m') }, { value: 'l', label: t('kiosk.tile.l') }]} />
              {draft.tile === 'l' && draft.columns > 2 && !tablet && <Hint warn>{t('kiosk.warnBig', { c: draft.columns })}</Hint>}
            </Field>
          </>}
        </Section>
        <Section title={t('kiosk.branding')}>
          <Toggle on={draft.showLogo} disabled={readOnly} onChange={(v) => set('showLogo', v)} label={t('kiosk.showLogo')} />
          <Field label={t('kiosk.headerTitle')}>
            <input disabled={readOnly} aria-label={t('kiosk.headerTitle')} value={draft.headerTitle} maxLength={28}
              onChange={(e) => set('headerTitle', e.target.value)}
              className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60" />
          </Field>
          <Field label={t('kiosk.wallpaper')}>
            <div className="flex gap-2">
              {(['paper', 'graphite', 'blueprint'] as const).map((w) => (
                <button key={w} disabled={readOnly} onClick={() => set('wallpaper', w)} aria-pressed={draft.wallpaper === w}
                  className={cx('flex flex-1 flex-col items-center gap-1.5 rounded-ctl border p-2 text-[12px] disabled:opacity-60', draft.wallpaper === w ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}>
                  <span className={cx('h-9 w-full rounded-[3px] border border-line', w === 'graphite' ? 'bg-[#1F2328]' : 'bg-[#F6F5F2]', w === 'blueprint' && 'blueprint')} />
                  {t('kiosk.wp.' + w)}
                </button>
              ))}
            </div>
          </Field>
        </Section>
        <Section title={t('kiosk.statusStrip')}>
          <Toggle on={draft.strip.operator} disabled={readOnly} onChange={(v) => setStrip('operator', v)} label={t('kiosk.showOperator')} />
          <Toggle on={draft.strip.endShift} disabled={readOnly} onChange={(v) => setStrip('endShift', v)} label={t('kiosk.showEndShift')} />
          <Toggle on={draft.strip.battery} disabled={readOnly} onChange={(v) => setStrip('battery', v)} label={t('kiosk.showBattery')} />
          <Toggle on={draft.strip.wifi} disabled={readOnly} onChange={(v) => setStrip('wifi', v)} label={t('kiosk.showWifi')} />
          <Toggle on={draft.strip.clock} disabled={readOnly} onChange={(v) => setStrip('clock', v)} label={t('kiosk.showClock')} />
        </Section>
        <Section title={t('kiosk.exit')}>
          <p className="text-[13px] text-ink-2">{t('kiosk.exitHow')}</p>
          {exitSlot}
        </Section>
      </div>

      {/* preview */}
      <div className="xl:sticky xl:top-4 xl:self-start">
        <Card className="p-5">
          <div className="flex items-center gap-2">
            <MechLabel>{t('kiosk.preview')}</MechLabel>
            <span className="size-1.5 rounded-full bg-ok" style={{ animation: 'led-on 900ms linear 1' }} key={JSON.stringify(draft)} />
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            <Segmented label={t('kiosk.device')} value={tablet ? 'tab' : 'hh'} onChange={(v) => setTablet(v === 'tab')}
              options={[{ value: 'hh', label: <><Smartphone className="size-3.5" />{t('kiosk.handheld')}</> }, { value: 'tab', label: <><Tablet className="size-3.5" />{t('kiosk.tablet')}</> }]} />
            <Segmented label={t('kiosk.lang')} value={lang} onChange={setLang} options={[{ value: 'en', label: 'EN' }, { value: 'id', label: 'ID' }]} />
          </div>
          <div className="mt-5">
            <KioskPreview cfg={draft} tablet={tablet} lang={lang} tenantShort={tenantShort} />
          </div>
          <Summary cfg={draft} lang={lang} />
          <p className="mt-2 text-center text-[11px] text-ink-3">{t('kiosk.previewNote')}</p>
        </Card>
      </div>
    </div>
  )
}

function AppsEditor({ draft, setApps, readOnly, allowCustomPkg }: {
  draft: KioskConfig; setApps: (a: string[]) => void; readOnly: boolean; allowCustomPkg: boolean
}) {
  const { t, i18n } = useTranslation()
  const [pkgInput, setPkgInput] = useState('')
  const [pkgError, setPkgError] = useState('')
  const nm = (idOrPkg: string) => {
    const a = resolveKioskApp(idOrPkg)
    return i18n.language === 'id' ? a.nameId : a.name
  }
  const activePkgs = new Set(draft.apps.map(packageIdOf))
  const available = catalog.filter((a) => !draft.apps.includes(a.id) && !activePkgs.has(a.pkg))

  const addCustomPkg = () => {
    if (readOnly) return
    const p = pkgInput.trim()
    if (!PKG_RE.test(p)) { setPkgError(t('kiosk.addPkgInvalid')); return }
    if (!activePkgs.has(p)) setApps([...draft.apps, p])
    setPkgInput('')
    setPkgError('')
  }

  return (
    <>
      <Section title={t('kiosk.apps')} aside={<span className="font-mono text-[12px] text-ink-3">{draft.apps.length}</span>}>
        <p className="-mt-1 text-[12px] text-ink-3">{t('kiosk.appsHint')}</p>
        {draft.apps.length === 0 ? (
          <div className="rounded-ctl border-2 border-dashed border-line-strong px-4 py-6 text-center text-[13px] text-ink-3">{t('kiosk.empty')}</div>
        ) : (
          <Reorder.Group axis="y" values={draft.apps} onReorder={(v) => { if (!readOnly) setApps(v) }} className="space-y-1.5">
            {draft.apps.map((id, i) => (
              <AppRow key={id} id={id} index={i} single={draft.mode === 'single'} name={nm(id)} readOnly={readOnly}
                onRemove={() => { if (!readOnly) setApps(draft.apps.filter((x) => x !== id)) }} />
            ))}
          </Reorder.Group>
        )}
        {allowCustomPkg && !readOnly && (
          <div className="pt-2">
            <div className="flex gap-2">
              <input value={pkgInput} onChange={(e) => { setPkgInput(e.target.value); setPkgError('') }} placeholder={t('kiosk.addPkgPlaceholder')}
                className="h-9 flex-1 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
              <Button size="sm" onClick={addCustomPkg}><Plus className="size-4" />{t('kiosk.add')}</Button>
            </div>
            {pkgError && <p className="mt-1 text-[12px] text-danger">{pkgError}</p>}
          </div>
        )}
      </Section>
      <Section title={t('kiosk.available')} aside={<span className="font-mono text-[12px] text-ink-3">{available.length}</span>}>
        <div className="grid grid-cols-2 gap-1.5">
          <AnimatePresence initial={false}>
            {available.map((a) => (
              <motion.button layout key={a.id} disabled={readOnly} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
                onClick={() => setApps([...draft.apps, allowCustomPkg ? a.pkg : a.id])}
                className="group flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50">
                <span className="flex size-7 items-center justify-center rounded-[6px] text-white" style={{ background: a.tone }}><a.icon className="size-3.5" /></span>
                <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{i18n.language === 'id' ? a.nameId : a.name}</span>
                <Plus className="size-4 text-ink-3 group-hover:text-ink" />
              </motion.button>
            ))}
          </AnimatePresence>
        </div>
      </Section>
    </>
  )
}

function AppRow({ id, index, name, single, readOnly, onRemove }: {
  id: string; index: number; name: string; single: boolean; readOnly: boolean; onRemove: () => void
}) {
  const { t } = useTranslation()
  const controls = useDragControls()
  const a = resolveKioskApp(id)
  const dim = single && index > 0
  return (
    <Reorder.Item value={id} dragListener={false} dragControls={controls} transition={{ duration: dur.base, ease: snap }}
      whileDrag={{ scale: 1.015, boxShadow: '0 10px 24px rgba(0,0,0,.14)' }}
      className={cx('relative flex items-center gap-2.5 rounded-ctl border border-line bg-surface py-1.5 pr-2 pl-1 select-none', dim && 'opacity-45')}>
      <button aria-label="Drag to reorder" disabled={readOnly} onPointerDown={(e) => { if (!readOnly) controls.start(e) }}
        className="flex h-8 w-6 cursor-grab touch-none items-center justify-center text-ink-3 hover:text-ink active:cursor-grabbing disabled:opacity-40"><GripVertical className="size-4" /></button>
      <span className="w-4 text-right font-mono text-[11px] text-ink-3">{index + 1}</span>
      <span className="flex size-8 items-center justify-center rounded-[7px] text-white" style={{ background: a.tone }}><a.icon className="size-4" /></span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[14px] font-medium">{name}</span>
        <span className="block truncate font-mono text-[11px] text-ink-3">{a.pkg}</span>
      </span>
      {single && index === 0 && <Badge tone="info"><Lock className="size-3" />{t('kiosk.single')}</Badge>}
      {!readOnly && <button aria-label={t('kiosk.remove')} onClick={onRemove} className="flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-danger"><X className="size-4" /></button>}
    </Reorder.Item>
  )
}

function Section({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <Card className="p-5">
      <div className="mb-3 flex items-center"><h2 className="text-[15px] font-semibold">{title}</h2><span className="ml-auto">{aside}</span></div>
      <div className="space-y-3.5">{children}</div>
    </Card>
  )
}
function Field({ label, children }: { label: string; children: ReactNode }) {
  return <div className="flex flex-col gap-1.5"><MechLabel>{label}</MechLabel>{children}</div>
}
function Hint({ children, warn }: { children: ReactNode; warn?: boolean }) {
  return <p className={cx('flex items-start gap-1.5 text-[12px]', warn ? 'text-safety-ink' : 'text-ink-3')}><Info className="mt-[1px] size-3.5 shrink-0" />{children}</p>
}
function Toggle({ on, disabled, onChange, label }: { on: boolean; disabled?: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <button role="switch" aria-checked={on} disabled={disabled} onClick={() => onChange(!on)} className="flex w-full items-center gap-3 text-left text-[14px] disabled:opacity-60">
      <span className={cx('relative h-[22px] w-10 shrink-0 rounded-full border transition-colors duration-[160ms]', on ? 'border-graphite bg-graphite' : 'border-line-strong bg-sunken')}>
        <motion.span className={cx('absolute top-[2px] size-4 rounded-full', on ? 'bg-safety' : 'border border-line-strong bg-surface')} animate={{ left: on ? 20 : 2 }} transition={{ duration: dur.quick, ease: snap }} />
      </span>
      {label}
    </button>
  )
}
function PinRow() {
  const { t } = useTranslation()
  const [show, setShow] = useState(false)
  const [pin, setPin] = useState('482915')
  return (
    <div className="flex items-center gap-2">
      <span className="flex h-9 flex-1 items-center gap-2 rounded-ctl border border-line-strong bg-sunken px-3">
        <KeyRound className="size-4 text-ink-3" /><span className="label-mech">{t('kiosk.pin')}</span>
        <span className="ml-auto font-mono text-[14px] tracking-[0.3em]">{show ? pin : '••••••'}</span>
      </span>
      <Button size="md" variant="ghost" aria-label="Show PIN" onClick={() => setShow(!show)}>{show ? <EyeOff className="size-4" /> : <Eye className="size-4" />}</Button>
      <Button onClick={() => setPin(String(Math.floor(100000 + Math.random() * 900000)))}>{t('kiosk.rotatePin')}</Button>
    </div>
  )
}
function Summary({ cfg, lang }: { cfg: KioskConfig; lang: 'en' | 'id' }) {
  const { t } = useTranslation()
  const firstApp = cfg.apps[0] ? resolveKioskApp(cfg.apps[0]) : null
  const first = firstApp ? (lang === 'id' ? firstApp.nameId : firstApp.name) : '—'
  const items = useMemo(() => [
    cfg.mode === 'single' ? t('kiosk.summarySingle', { app: first }) : t('kiosk.summaryApps', { n: cfg.apps.length }),
    t('kiosk.summaryLocked'),
  ], [cfg, first, t])
  return (
    <div className="mt-5 rounded-ctl border border-line bg-sunken px-4 py-3">
      <MechLabel>{t('kiosk.summary')}</MechLabel>
      <ul className="mt-1.5 space-y-1 text-[13px]">
        {items.map((s) => <li key={s} className="flex items-center gap-2"><Check className="size-3.5 text-ok" />{s}</li>)}
      </ul>
    </div>
  )
}
