import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { AnimatePresence, Reorder, motion, useDragControls } from 'motion/react'
import { AlertTriangle, Check, Eye, EyeOff, GripVertical, Info, KeyRound, Lock, Plus, RefreshCw, Rocket, Save, Smartphone, Tablet, Undo2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { groupById, siteById, tenant } from '../../mock/data'
import { deriveExitPin, validExitPin } from '../../lib/exitPin'
import { fmtNum } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { POLICY_WRITE_ROLES } from '../../lib/roles'
import {
  ApiError, fetchDeviceApps, fetchDevices, fetchKioskProfiles, fetchPolicyDetail, listApkReleases, preflightKioskPolicy, publishPolicy, resolveApiBase, savePolicyDraft,
  type ApiAppRelease, type ApiDeviceApp, type ApiKioskLayout, type ApiKioskModelOverride, type ApiKioskPreflight, type ApiKioskPrerequisite, type ApiKioskProfile, type ApiPolicyDetail, type KioskCategory,
} from '../../lib/api'
import {
  catalog, categoryById, KIOSK_CATEGORIES, kioskItemKey, kioskProfiles, packageIdOf, resolveKioskTile,
  type KioskConfig, type KioskItem, type KioskProfile,
} from './kioskModel'
import { KioskPreview } from './KioskPreview'
import { formatPreflightBlocked, formatUserError, LocalValidationError } from '../../lib/errors'

const LAUNCHER_PKG = 'id.cendoryx.agent'
const PKG_RE = /^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$/
const PROTECTED_OVERRIDE_PKGS = new Set(['id.cendoryx.agent', 'android', 'com.android.systemui'])

const DEFAULT_STRIP: KioskConfig['strip'] = { operator: true, battery: true, wifi: true, clock: true, endShift: true }

type DeviceModelGroup = {
  key: string
  manufacturer: string
  model: string
  sampleDeviceId: string
  deviceCount: number
  inGroup: boolean
}

function modelKey(manufacturer: string, model: string): string {
  return `${manufacturer.trim().toLowerCase()}::${model.trim().toLowerCase()}`
}

function itemsFromApi(p: ApiKioskProfile): KioskItem[] {
  if (Array.isArray(p.items)) {
    const isSelfPin = p.items.length === 1 && p.items[0].type === 'package' && p.items[0].package === LAUNCHER_PKG
    return isSelfPin
      ? p.items
      : p.items.filter((it) => !(it.type === 'package' && it.package === LAUNCHER_PKG))
  }
  const allow = Array.isArray(p.allowlist) ? p.allowlist : []
  const filtered = allow.length === 1 && allow[0] === LAUNCHER_PKG ? allow : allow.filter((pkg) => pkg !== LAUNCHER_PKG)
  return filtered.map((pkg) => ({ type: 'package', package: pkg }))
}

function configFromApi(p: ApiKioskProfile): KioskConfig {
  const lay = p.layout ?? {}
  const allow = Array.isArray(p.allowlist) ? p.allowlist : []
  const items = itemsFromApi(p)
  const inferredMode: 'multi' | 'single' =
    lay.mode === 'single' || lay.mode === 'multi' ? lay.mode : items.length === 1 && !allow.includes(LAUNCHER_PKG) ? 'single' : 'multi'
  return {
    mode: inferredMode,
    items,
    modelOverrides: Array.isArray(p.model_overrides) ? p.model_overrides : [],
    prerequisites: Array.isArray(p.prerequisites) ? p.prerequisites : [],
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

function manualPackagesOf(items: KioskItem[]): string[] {
  return Array.from(
    new Set(
      items
        .filter((it): it is { type: 'package'; package: string } => it.type === 'package')
        .map((it) => packageIdOf(it.package)),
    ),
  )
}

function syncAllowlist(mode: 'multi' | 'single', manualPkgs: string[]): string[] {
  if (manualPkgs.length === 0) return []
  if (mode === 'single') return [manualPkgs[0]]
  if (manualPkgs.length === 1 && manualPkgs[0] === LAUNCHER_PKG) return manualPkgs
  return manualPkgs.includes(LAUNCHER_PKG) ? manualPkgs : [LAUNCHER_PKG, ...manualPkgs]
}

function buildKioskPayload(cfg: KioskConfig): Record<string, unknown> {
  const hasCategories = cfg.items.some((it) => it.type === 'category')
  const normalizedItems: KioskItem[] = cfg.items.map((it) =>
    it.type === 'category' ? it : { type: 'package', package: packageIdOf(it.package) },
  )
  const manualPkgs = manualPackagesOf(normalizedItems)
  const nextKiosk: Record<string, unknown> = {
    layout: layoutPayload(cfg),
  }
  if (cfg.mode === 'single') {
    const first = normalizedItems[0]
    if (!first) {
      nextKiosk['items'] = []
      nextKiosk['allowlist'] = []
    } else if (first.type === 'category') {
      // Stage 2: single-app category item sends items without a dummy allowlist.
      nextKiosk['items'] = [first]
    } else {
      const pkg = packageIdOf(first.package)
      nextKiosk['items'] = [{ type: 'package', package: pkg }]
      nextKiosk['allowlist'] = [pkg]
    }
  } else if (hasCategories) {
    nextKiosk['items'] = normalizedItems
    if (manualPkgs.length > 0) {
      nextKiosk['allowlist'] = syncAllowlist(cfg.mode, manualPkgs)
    }
  } else {
    nextKiosk['allowlist'] = syncAllowlist(cfg.mode, manualPkgs)
    nextKiosk['items'] = normalizedItems
  }
  if (cfg.modelOverrides.length > 0) {
    nextKiosk['model_overrides'] = cfg.modelOverrides
  }
  const activeCats = new Set(
    normalizedItems
      .filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category')
      .map((it) => it.category),
  )
  const activePkgTargets = new Set<string>([
    ...manualPkgs.filter((p) => p !== LAUNCHER_PKG),
    ...cfg.modelOverrides.filter((ov) => activeCats.has(ov.category)).map((ov) => ov.package),
  ])
  const validPrerequisites = cfg.prerequisites.filter((pr) =>
    pr.for_type === 'package'
      ? Boolean(pr.package && activePkgTargets.has(pr.package))
      : Boolean(pr.category && activeCats.has(pr.category)),
  )
  if (validPrerequisites.length > 0) {
    nextKiosk['prerequisites'] = validPrerequisites
  }
  return nextKiosk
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
  const [preflight, setPreflight] = useState<ApiKioskPreflight | null>(null)
  const [preflightLoading, setPreflightLoading] = useState(false)
  const [preflightError, setPreflightError] = useState('')
  const [groupModels, setGroupModels] = useState<DeviceModelGroup[]>([])
  const [appsByDevice, setAppsByDevice] = useState<Record<string, ApiDeviceApp[]>>({})
  const [approvedReleases, setApprovedReleases] = useState<ApiAppRelease[]>([])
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
    void listApkReleases(base, { signal: c.signal, credentials: 'include' })
      .then((res) => {
        if (!c.signal.aborted) {
          setApprovedReleases(
            res.releases.filter((r) => r.approved_for_kiosk === true && !PROTECTED_OVERRIDE_PKGS.has(r.package)),
          )
        }
      })
      .catch(() => {
        if (!c.signal.aborted) setApprovedReleases([])
      })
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

  useEffect(() => {
    if (!active?.group_id) { setGroupModels([]); return }
    const c = new AbortController()
    void (async () => {
      try {
        const models = new Map<string, DeviceModelGroup>()
        const seenTokens = new Set<string>()
        let pageToken = ''
        do {
          if (seenTokens.has(pageToken)) break
          seenTokens.add(pageToken)
          const page = await fetchDevices(base, {
            groupId: active.group_id,
            pageSize: 100,
            pageToken: pageToken || undefined,
            signal: c.signal,
            credentials: 'include',
          })
          for (const d of page.devices) {
            if (d.platform !== 'android') continue
            const mfr = d.manufacturer?.trim()
            const mdl = d.model?.trim()
            if (!mfr || !mdl) continue
            const key = modelKey(mfr, mdl)
            const prev = models.get(key)
            if (!prev) {
              models.set(key, { key, manufacturer: mfr, model: mdl, sampleDeviceId: d.id, deviceCount: 1, inGroup: true })
            } else {
              prev.deviceCount++
              if (d.connection_state === 'online') prev.sampleDeviceId = d.id
            }
          }
          pageToken = page.next_page_token
        } while (pageToken)
        if (!c.signal.aborted) {
          setGroupModels(Array.from(models.values()).sort((a, b) => a.manufacturer.localeCompare(b.manufacturer) || a.model.localeCompare(b.model)))
        }
      } catch {
        if (!c.signal.aborted) setGroupModels([])
      }
    })()
    return () => c.abort()
  }, [base, active?.group_id])

  const loadSampleApps = useCallback(async (deviceId: string) => {
    if (!deviceId || appsByDevice[deviceId]) return
    try {
      const resp = await fetchDeviceApps(base, deviceId, { credentials: 'include' })
      setAppsByDevice((prev) => ({
        ...prev,
        [deviceId]: resp.apps.filter((a) => a.launchable !== false),
      }))
    } catch {
      /* manual package entry remains available if device apps fail */
    }
  }, [appsByDevice, base])

  const selectGroup = (groupId: string) => {
    setSelectedGroupId(groupId)
    setReviewOpen(false)
    setPreflight(null)
    setPreflightError('')
    setNewPin('')
    setError('')
    const found = profiles.find((p) => p.group_id === groupId)
    if (found) {
      const cfg = configFromApi(found)
      setBaseline(cfg)
      setDraft(cfg)
    }
  }

  const set = <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => {
    setPreflight(null)
    setDraft((d) => {
      if (!d) return d
      if (k === 'mode' && v === 'single' && d.items.length > 1) {
        return { ...d, mode: 'single', items: d.items.slice(0, 1) }
      }
      return { ...d, [k]: v }
    })
  }
  const setStrip = (k: keyof KioskConfig['strip'], v: boolean) =>
    setDraft((d) => (d ? { ...d, strip: { ...d.strip, [k]: v } } : d))

  const dirty = Boolean(draft && baseline && (JSON.stringify(draft) !== JSON.stringify(baseline) || newPin !== ''))

  const buildUpdatedRules = async (opts: { skipPinValidation?: boolean } = {}): Promise<{ revision: number; rules: Record<string, unknown> }> => {
    if (!active || !draft) throw new Error('missing profile')
    if (!opts.skipPinValidation && newPin && !validExitPin(newPin)) throw new LocalValidationError('pol.live.rule.exitPinInvalid')
    const latest = await fetchPolicyDetail(base, active.policy_id, { credentials: 'include' })
    const rules = currentRules(latest)
    const priorKiosk = (rules['kiosk'] as Record<string, unknown> | undefined) ?? {}
    const nextKiosk = buildKioskPayload(draft)
    if (newPin && validExitPin(newPin)) {
      nextKiosk['exit_pin'] = await deriveExitPin(newPin)
    } else if (priorKiosk['exit_pin']) {
      nextKiosk['exit_pin'] = priorKiosk['exit_pin']
    }
    return { revision: latest.revision, rules: { ...rules, kiosk: nextKiosk } }
  }

  const runPreflight = async () => {
    if (!active || !draft) return
    setPreflightLoading(true)
    setPreflightError('')
    try {
      const { rules } = await buildUpdatedRules({ skipPinValidation: true })
      const report = await preflightKioskPolicy(base, active.policy_id, rules, 'include')
      setPreflight(report)
    } catch (e) {
      setPreflight(null)
      setPreflightError(formatUserError(e, t, 'kiosk.preflightError'))
    } finally {
      setPreflightLoading(false)
    }
  }

  const openReview = () => {
    setReviewOpen(true)
    void runPreflight()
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
      setError(e instanceof ApiError && e.status === 409 ? t('kiosk.conflictError') : formatUserError(e, t, 'kiosk.liveError'))
    } finally {
      setBusy(false)
    }
  }

  const confirmPublish = async () => {
    if (!active || !draft || !canWrite || busy) return
    setBusy(true)
    setError('')
    try {
      let latest
      if (dirty || !active.has_draft) {
        const { revision, rules } = await buildUpdatedRules()
        latest = await savePolicyDraft(base, active.policy_id, revision, rules, 'include')
      } else {
        latest = detail ?? await fetchPolicyDetail(base, active.policy_id, { credentials: 'include' })
      }
      const published = await publishPolicy(base, active.policy_id, latest.revision, 'include')
      setReviewOpen(false)
      setPreflight(null)
      setNewPin('')
      toast({ tone: 'ok', title: t('kiosk.publishedToast', { v: published.published_version ?? '?', n: fmtNum(active.device_count) }) })
      await loadProfiles(undefined, active.group_id)
    } catch (e) {
      if (e instanceof ApiError && e.status === 422 && e.preflight) {
        setPreflight(e.preflight)
        setError(formatPreflightBlocked(e.preflight.publish_blocked_reason, t).text)
      } else if (e instanceof ApiError && e.status === 409) {
        setError(t('kiosk.conflictError'))
      } else {
        setError(formatUserError(e, t, 'kiosk.liveError'))
      }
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

  const previewAllow = (() => {
    const manual = manualPackagesOf(draft.items)
    const cats = draft.items.filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category').map((it) => `category:${it.category}`)
    const pkgs = syncAllowlist(draft.mode, manual)
    return [...cats, ...pkgs]
  })()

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
              <Button disabled={!dirty || busy} onClick={() => { if (baseline) { setDraft(baseline); setNewPin(''); setPreflight(null) } }}>
                <Undo2 className="size-4" />{t('kiosk.discard')}
              </Button>
              <Button disabled={!dirty || busy} onClick={() => void saveDraft()}>
                <Save className="size-4" />{t('kiosk.saveDraft')}
              </Button>
              <Button variant="primary" disabled={busy || (!dirty && !active.has_draft)} onClick={openReview}>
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
            <Button size="sm" className="ml-auto" disabled={preflightLoading || busy} onClick={() => void runPreflight()}>
              <RefreshCw className={cx('size-3.5', preflightLoading && 'animate-spin')} />{t('kiosk.preflightRecheck')}
            </Button>
          </div>
          <p className="mt-1 text-[13px] text-ink-2">{t('kiosk.reviewScope', { group: active.group_name, n: fmtNum(active.device_count) })}</p>
          <div className="mt-3 rounded-ctl border border-line bg-sunken p-3 font-mono text-[12px] text-ink-2 space-y-1">
            <div>items: {previewAllow.join(', ') || '[] (kiosk off)'}</div>
            <div>layout: mode={draft.mode}, columns={draft.columns}, tile={draft.tile}, wallpaper={draft.wallpaper}, title=&quot;{draft.headerTitle || '—'}&quot;, logo={String(draft.showLogo)}</div>
          </div>

          {preflightLoading && (
            <p className="mt-3 text-[13px] text-ink-3">{t('kiosk.preflightChecking')}</p>
          )}
          {!preflightLoading && preflightError && (
            <p role="alert" className="mt-3 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[13px] text-danger">{preflightError}</p>
          )}
          {!preflightLoading && preflight && (
            <div className="mt-3 space-y-2.5">
              {preflight.publish_blocked_reason === 'no_capable_target_devices' && (
                <div role="note" className="flex items-start gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2.5 text-[13px] text-safety-ink">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                  <span>{t('kiosk.preflightNoCapableDevices')}</span>
                </div>
              )}
              {preflight.publish_blocked_reason === 'agent_upgrade_required' && (
                <div role="alert" className="flex items-start gap-2 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2.5 text-[13px] text-danger">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                  <span>{t('kiosk.preflightAgentUpgradeRequired')}</span>
                </div>
              )}
              {preflight.publish_blocked_reason === 'kiosk_items_allowlist_mismatch' && (
                <div role="alert" className="flex items-start gap-2 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2.5 text-[13px] text-danger">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                  <span>{t('kiosk.preflightItemsMismatch')}</span>
                </div>
              )}
              {(preflight.publish_blocked_reason === 'release_not_approved' || preflight.publish_blocked_reason === 'release_not_launchable') && (() => {
                const blocked = formatPreflightBlocked(preflight.publish_blocked_reason, t)
                return (
                  <div role="alert" className="flex flex-wrap items-center gap-2 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2.5 text-[13px] text-danger">
                    <AlertTriangle className="size-4 shrink-0" />
                    <span>{blocked.text}</span>
                    {blocked.linkTo && blocked.linkLabel && (
                      <Link to={blocked.linkTo} className="ml-auto font-semibold underline underline-offset-2">{blocked.linkLabel} →</Link>
                    )}
                  </div>
                )
              })()}
              <div className="flex flex-wrap items-center gap-2 text-[13px]">
                <Badge tone={preflight.ready ? 'ok' : 'warn'}>
                  {t('kiosk.preflightSummary', { ready: preflight.satisfied_count, total: preflight.target_device_count })}
                </Badge>
                {preflight.ready && <span className="text-ok">{t('kiosk.preflightReady')}</span>}
                {(preflight.pending_install_count ?? 0) > 0 && (
                  <Badge tone="info">{t('kiosk.preflightPendingInstalls', { n: preflight.pending_install_count })}</Badge>
                )}
                {preflight.offline_cached_count > 0 && (
                  <span className="text-[12px] text-ink-3">{t('kiosk.preflightOfflineCached', { n: preflight.offline_cached_count })}</span>
                )}
              </div>
              {preflight.planned_installs && preflight.planned_installs.length > 0 && (
                <div className="rounded-ctl border border-line bg-surface p-2.5">
                  <MechLabel>{t('kiosk.plannedInstallsTitle')}</MechLabel>
                  <ul className="mt-1.5 space-y-1 text-[12px]" aria-label={t('kiosk.plannedInstallsTitle')}>
                    {preflight.planned_installs.map((pi, idx) => (
                      <li key={`${pi.device_id}:${pi.release_id}:${idx}`} className="flex flex-wrap items-center gap-2 font-mono text-[11px]">
                        <span className="font-sans font-medium text-ink">{pi.device_name}</span>
                        <span>{pi.package}</span>
                        <span className="text-ink-3">{pi.version_name || '—'} ({pi.version_code})</span>
                        <span className="text-ink-3">{(pi.size_bytes / 1_000_000).toFixed(1)} MB</span>
                        <span className="text-ink-3">sha256:{pi.sha256.slice(0, 12)}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
              {preflight.unmet_devices.length > 0 && (
                <ul className="divide-y divide-line rounded-ctl border border-line bg-sunken">
                  {preflight.unmet_devices.map((dev) => (
                    <li key={dev.device_id} className="space-y-1 px-3 py-2.5 text-[12px]">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-semibold text-ink">{dev.device_name}</span>
                        {(dev.manufacturer || dev.model) && (
                          <span className="text-ink-3">{[dev.manufacturer, dev.model].filter(Boolean).join(' ')}</span>
                        )}
                        {(dev.agent_version || dev.agent_version_code != null) && (
                          <span className="font-mono text-[11px] text-ink-3">
                            {[dev.agent_version ? `v${dev.agent_version}` : '', dev.agent_version_code != null ? `(${dev.agent_version_code})` : ''].filter(Boolean).join(' ')}
                          </span>
                        )}
                        <Badge tone={dev.connection_state === 'online' ? 'ok' : 'neutral'}>{dev.connection_state}</Badge>
                        {dev.reason !== 'unmet_requirements' && (
                          <Badge tone="danger">{t(`kiosk.preflightReason.${dev.reason}`, { defaultValue: dev.reason })}</Badge>
                        )}
                        <span className="ml-auto font-mono text-[11px] text-ink-3">
                          {dev.inventory_reported_at
                            ? t('kiosk.preflightReportedAt', { time: new Date(dev.inventory_reported_at).toLocaleString() })
                            : t('kiosk.preflightNoInventory')}
                        </span>
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {dev.unmet_items.map((item, idx) => (
                          <span key={idx} className="inline-flex items-center gap-1 rounded-[4px] border border-danger/30 bg-danger-soft px-2 py-0.5 font-mono text-[11px] text-danger">
                            <span>{item.type === 'category' && item.category ? t(`kiosk.cat.${item.category}`) : item.package}</span>
                            {item.package && item.type === 'category' && <span>({item.package})</span>}
                            <span>· {t(`kiosk.preflightReason.${item.reason}`, { defaultValue: item.reason })}</span>
                          </span>
                        ))}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          <div className="mt-4 flex flex-wrap gap-2">
            <Button variant="primary" disabled={busy || preflightLoading || !preflight || !preflight.ready} onClick={() => void confirmPublish()}>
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
        approvedReleases={approvedReleases}
        modelOverridesSlot={
          <ModelOverridesSection
            draft={draft}
            setOverrides={(next) => set('modelOverrides', next)}
            groupModels={groupModels}
            appsByDevice={appsByDevice}
            onLoadApps={loadSampleApps}
            readOnly={!canWrite}
          />
        }
        exitSlot={
          <div className="space-y-2">
            <p className="font-mono text-[12px] text-ink-3">{pinConfigured ? t('kiosk.pinConfigured') : t('kiosk.pinNotSet')}</p>
            {canWrite && (
              <Field label={t('kiosk.setPinLabel')}>
                <input aria-label={t('kiosk.setPinLabel')} type="password" inputMode="numeric" autoComplete="new-password"
                  value={newPin} onChange={(e) => setNewPin(e.target.value)}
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
  const set = <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => setDraft((d) => {
    if (k === 'mode' && v === 'single' && d.items.length > 1) {
      return { ...d, mode: 'single', items: d.items.slice(0, 1) }
    }
    return { ...d, [k]: v }
  })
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
  draft, set, setStrip, readOnly, tablet, setTablet, lang, setLang, tenantShort, allowCustomPkg, approvedReleases = [], modelOverridesSlot, exitSlot,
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
  approvedReleases?: ApiAppRelease[]
  modelOverridesSlot?: ReactNode
  exitSlot: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <motion.div layout layoutRoot className="grid gap-4 px-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]">
      <div className="space-y-4">
        <AppsEditor
          draft={draft}
          setItems={(items) => set('items', items)}
          setPrerequisites={(next) => set('prerequisites', next)}
          approvedReleases={approvedReleases}
          readOnly={readOnly}
          allowCustomPkg={allowCustomPkg}
        />
        {modelOverridesSlot}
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
    </motion.div>
  )
}

function AppsEditor({ draft, setItems, setPrerequisites, approvedReleases, readOnly, allowCustomPkg }: {
  draft: KioskConfig
  setItems: (a: KioskItem[]) => void
  setPrerequisites: (p: ApiKioskPrerequisite[]) => void
  approvedReleases: ApiAppRelease[]
  readOnly: boolean
  allowCustomPkg: boolean
}) {
  const { t, i18n } = useTranslation()
  const [pkgInput, setPkgInput] = useState('')
  const [pkgError, setPkgError] = useState('')
  const activeCats = new Set(
    draft.items.filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category').map((it) => it.category),
  )
  const activePkgs = new Set(manualPackagesOf(draft.items))
  const availableCategories = KIOSK_CATEGORIES.filter((c) => !activeCats.has(c.id))
  const availableCatalog = catalog.filter((a) => !draft.items.some((it) => it.type === 'package' && (it.package === a.id || it.package === a.pkg)) && !activePkgs.has(a.pkg))

  const overrideCounts = useMemo(() => {
    const counts: Partial<Record<KioskCategory, number>> = {}
    for (const ov of draft.modelOverrides) {
      counts[ov.category] = (counts[ov.category] ?? 0) + 1
    }
    return counts
  }, [draft.modelOverrides])

  const setItemPrerequisite = (item: KioskItem, releaseId: string) => {
    const isCat = item.type === 'category'
    const pkg = isCat ? '' : packageIdOf(item.package)
    const rest = draft.prerequisites.filter((pr) =>
      isCat ? !(pr.for_type === 'category' && pr.category === item.category) : !(pr.for_type === 'package' && pr.package === pkg),
    )
    if (!releaseId) {
      setPrerequisites(rest)
      return
    }
    setPrerequisites([
      ...rest,
      isCat
        ? { for_type: 'category', category: item.category, release_id: releaseId }
        : { for_type: 'package', package: pkg, release_id: releaseId },
    ])
  }

  const singleAtLimit = draft.mode === 'single' && draft.items.length >= 1
  const addCustomPkg = () => {
    if (readOnly || singleAtLimit) return
    const p = pkgInput.trim()
    if (!PKG_RE.test(p)) { setPkgError(t('kiosk.addPkgInvalid')); return }
    if (!activePkgs.has(p)) setItems([...draft.items, { type: 'package', package: p }])
    setPkgInput('')
    setPkgError('')
  }
  const addFromRelease = (rel: ApiAppRelease) => {
    if (readOnly) return
    if (!activePkgs.has(rel.package)) {
      if (singleAtLimit) return
      setItems([...draft.items, { type: 'package', package: rel.package }])
    }
    const rest = draft.prerequisites.filter((pr) => !(pr.for_type === 'package' && pr.package === rel.package))
    setPrerequisites([...rest, { for_type: 'package', package: rel.package, release_id: rel.id }])
  }

  return (
    <>
      <Section title={t('kiosk.apps')} aside={<span className="font-mono text-[12px] text-ink-3">{draft.items.length}</span>}>
        <p className="-mt-1 text-[12px] text-ink-3">{t('kiosk.appsHint')}</p>
        {draft.items.length === 0 ? (
          <div className="rounded-ctl border-2 border-dashed border-line-strong px-4 py-6 text-center text-[13px] text-ink-3">{t('kiosk.empty')}</div>
        ) : (
          <Reorder.Group axis="y" values={draft.items} onReorder={(v) => { if (!readOnly) setItems(v) }} className="space-y-1.5">
            {draft.items.map((item, i) => {
              const key = kioskItemKey(item)
              const overrides = item.type === 'category' ? (overrideCounts[item.category] ?? 0) : 0
              const bound = draft.prerequisites.find((pr) =>
                item.type === 'category'
                  ? pr.for_type === 'category' && pr.category === item.category
                  : pr.for_type === 'package' && pr.package === packageIdOf(item.package),
              )
              const matchingReleases = item.type === 'category'
                ? approvedReleases
                : approvedReleases.filter((r) => r.package === packageIdOf(item.package))
              return (
                <AppRow
                  key={key}
                  item={item}
                  index={i}
                  single={draft.mode === 'single'}
                  readOnly={readOnly}
                  overrideCount={overrides}
                  boundReleaseId={bound?.release_id ?? ''}
                  matchingReleases={matchingReleases}
                  onBindRelease={(releaseId) => setItemPrerequisite(item, releaseId)}
                  onRemove={() => {
                    if (readOnly) return
                    setItems(draft.items.filter((x) => kioskItemKey(x) !== key))
                    setItemPrerequisite(item, '')
                  }}
                />
              )
            })}
          </Reorder.Group>
        )}
        {allowCustomPkg && !readOnly && (
          <div className="pt-2">
            <div className="flex gap-2">
              <input disabled={singleAtLimit} value={pkgInput} onChange={(e) => { setPkgInput(e.target.value); setPkgError('') }} placeholder={t('kiosk.addPkgPlaceholder')}
                className="h-9 flex-1 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink disabled:opacity-50" />
              <Button size="sm" disabled={singleAtLimit} onClick={addCustomPkg}><Plus className="size-4" />{t('kiosk.add')}</Button>
            </div>
            {pkgError && <p className="mt-1 text-[12px] text-danger">{pkgError}</p>}
          </div>
        )}
      </Section>

      <Section title={t('kiosk.available')} aside={<span className="font-mono text-[12px] text-ink-3">{availableCategories.length + availableCatalog.length}</span>}>
        <div className="space-y-3">
          <div>
            <MechLabel>{t('kiosk.categoriesTitle')}</MechLabel>
            <p className="mt-0.5 mb-2 text-[12px] text-ink-3">{t('kiosk.categoriesHint')}</p>
            <div className="grid grid-cols-2 gap-1.5">
              <AnimatePresence initial={false}>
                {availableCategories.map((c) => (
                  <motion.button layout key={`cat:${c.id}`} disabled={readOnly || singleAtLimit} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
                    onClick={() => setItems([...draft.items, { type: 'category', category: c.id }])}
                    className="group flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50">
                    <span className="flex size-7 items-center justify-center rounded-[6px] text-white" style={{ background: c.tone }}><c.icon className="size-3.5" /></span>
                    <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{i18n.language === 'id' ? c.nameId : c.name}</span>
                    <Plus className="size-4 text-ink-3 group-hover:text-ink" />
                  </motion.button>
                ))}
              </AnimatePresence>
            </div>
          </div>

          {allowCustomPkg && (
            <div className="border-t border-line pt-3">
              <MechLabel>{t('kiosk.approvedReleasesTitle')}</MechLabel>
              <p className="mt-0.5 mb-2 text-[12px] text-ink-3">{t('kiosk.approvedReleasesHint')}</p>
              {approvedReleases.length === 0 ? (
                <p className="text-[12px] text-ink-3">{t('kiosk.approvedReleasesEmpty')}</p>
              ) : (
                <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                  {approvedReleases.map((rel) => {
                    const bound = draft.prerequisites.some((pr) => pr.release_id === rel.id)
                    return (
                      <button
                        key={rel.id}
                        type="button"
                        disabled={readOnly || (!activePkgs.has(rel.package) && singleAtLimit)}
                        onClick={() => addFromRelease(rel)}
                        className="group flex items-center gap-2 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50"
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block truncate font-mono text-[12px] font-medium text-ink">{rel.package}</span>
                          <span className="block truncate font-mono text-[11px] text-ink-3">
                            {rel.version_name || '—'} ({rel.version_code}){rel.min_sdk != null ? ` · SDK ${rel.min_sdk}+` : ''}
                          </span>
                        </span>
                        {bound ? <Badge tone="ok">{t('kiosk.prereqBoundBadge')}</Badge> : <Plus className="size-4 text-ink-3 group-hover:text-ink" />}
                      </button>
                    )
                  })}
                </div>
              )}
            </div>
          )}

          <div className="border-t border-line pt-3">
            <MechLabel>{t('kiosk.catalogTitle')}</MechLabel>
            <div className="mt-2 grid grid-cols-2 gap-1.5">
              <AnimatePresence initial={false}>
                {availableCatalog.map((a) => (
                  <motion.button layout key={a.id} disabled={readOnly || singleAtLimit} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
                    onClick={() => setItems([...draft.items, { type: 'package', package: allowCustomPkg ? a.pkg : a.id }])}
                    className="group flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50">
                    <span className="flex size-7 items-center justify-center rounded-[6px] text-white" style={{ background: a.tone }}><a.icon className="size-3.5" /></span>
                    <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{i18n.language === 'id' ? a.nameId : a.name}</span>
                    <Plus className="size-4 text-ink-3 group-hover:text-ink" />
                  </motion.button>
                ))}
              </AnimatePresence>
            </div>
          </div>
        </div>
      </Section>
    </>
  )
}

function ModelOverridesSection({
  draft, setOverrides, groupModels, appsByDevice, onLoadApps, readOnly,
}: {
  draft: KioskConfig
  setOverrides: (next: ApiKioskModelOverride[]) => void
  groupModels: DeviceModelGroup[]
  appsByDevice: Record<string, ApiDeviceApp[]>
  onLoadApps: (deviceId: string) => Promise<void>
  readOnly: boolean
}) {
  const { t, i18n } = useTranslation()
  const [customDraft, setCustomDraft] = useState<Record<string, string>>({})
  const [customError, setCustomError] = useState<Record<string, string>>({})

  const activeCategories = draft.items
    .filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category')
    .map((it) => it.category)

  const allModels = useMemo(() => {
    const map = new Map<string, DeviceModelGroup>()
    for (const gm of groupModels) map.set(gm.key, gm)
    for (const ov of draft.modelOverrides) {
      const k = modelKey(ov.manufacturer, ov.model)
      if (!map.has(k)) {
        map.set(k, { key: k, manufacturer: ov.manufacturer, model: ov.model, sampleDeviceId: '', deviceCount: 0, inGroup: false })
      }
    }
    return Array.from(map.values())
  }, [groupModels, draft.modelOverrides])

  useEffect(() => {
    if (activeCategories.length === 0) return
    for (const m of groupModels) {
      if (m.sampleDeviceId && !appsByDevice[m.sampleDeviceId]) {
        void onLoadApps(m.sampleDeviceId)
      }
    }
  }, [activeCategories.length, appsByDevice, groupModels, onLoadApps])

  if (activeCategories.length === 0 && draft.modelOverrides.length === 0) {
    return null
  }

  const upsertOverride = (mfr: string, model: string, category: KioskCategory, pkg: string) => {
    const targetKey = modelKey(mfr, model)
    const filtered = draft.modelOverrides.filter(
      (ov) => !(modelKey(ov.manufacturer, ov.model) === targetKey && ov.category === category),
    )
    if (!pkg) {
      setOverrides(filtered)
      return
    }
    setOverrides([...filtered, { manufacturer: mfr, model, category, package: pkg }])
  }

  return (
    <Section title={t('kiosk.overridesTitle')} aside={<span className="font-mono text-[12px] text-ink-3">{draft.modelOverrides.length}</span>}>
      <p className="-mt-1 text-[12px] text-ink-3">{t('kiosk.overridesHint')}</p>
      {allModels.length === 0 ? (
        <p className="text-[12px] text-ink-3">{t('kiosk.overridesNoModels')}</p>
      ) : (
        <div className="space-y-3">
          {allModels.map((m) => {
            const catsForModel = Array.from(new Set([
              ...activeCategories,
              ...draft.modelOverrides.filter((ov) => modelKey(ov.manufacturer, ov.model) === m.key).map((ov) => ov.category),
            ]))
            const suggestions = m.sampleDeviceId ? (appsByDevice[m.sampleDeviceId] ?? []) : []
            return (
              <div key={m.key} className="rounded-ctl border border-line bg-sunken p-3 space-y-2">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[13px] font-semibold text-ink">{m.manufacturer} {m.model}</span>
                  {m.inGroup ? (
                    <Badge>{t('kiosk.devicesN', { n: fmtNum(m.deviceCount) })}</Badge>
                  ) : (
                    <Badge tone="warn">{t('kiosk.overrideUnknownModel')}</Badge>
                  )}
                </div>
                {catsForModel.map((cat) => {
                  const existing = draft.modelOverrides.find(
                    (ov) => modelKey(ov.manufacturer, ov.model) === m.key && ov.category === cat,
                  )
                  const cellKey = `${m.key}::${cat}`
                  const isCustomMode = customDraft[cellKey] !== undefined
                  const currentPkg = existing?.package ?? ''
                  const sortedApps = [...suggestions].sort((a, b) => {
                    const aHit = a.categories?.includes(cat) ? 0 : 1
                    const bHit = b.categories?.includes(cat) ? 0 : 1
                    return aHit - bHit || (a.label || a.package).localeCompare(b.label || b.package)
                  })
                  const currentInSuggestions = currentPkg !== '' && sortedApps.some((a) => a.package === currentPkg)
                  const selectVal = isCustomMode ? '__custom__' : currentPkg

                  return (
                    <div key={cat} className="flex flex-wrap items-center gap-2 text-[12px]">
                      <span className="w-24 shrink-0 font-medium text-ink-2">
                        {i18n.language === 'id' ? categoryById[cat].nameId : categoryById[cat].name}
                      </span>
                      <select
                        aria-label={`${m.manufacturer} ${m.model} ${cat}`}
                        disabled={readOnly}
                        value={selectVal}
                        onChange={(e) => {
                          const v = e.target.value
                          setCustomError((p) => ({ ...p, [cellKey]: '' }))
                          if (v === '__custom__') {
                            setCustomDraft((p) => ({ ...p, [cellKey]: currentPkg }))
                            return
                          }
                          setCustomDraft((p) => {
                            const next = { ...p }
                            delete next[cellKey]
                            return next
                          })
                          upsertOverride(m.manufacturer, m.model, cat, v)
                        }}
                        className="h-8 min-w-[200px] flex-1 rounded-ctl border border-line-strong bg-surface px-2 font-mono text-[12px]"
                      >
                        <option value="">{t('kiosk.overrideUseDefault')}</option>
                        {currentPkg && !currentInSuggestions && (
                          <option value={currentPkg}>{currentPkg}</option>
                        )}
                        {sortedApps.map((app) => (
                          <option key={app.package} value={app.package}>
                            {app.label ? `${app.label} (${app.package})` : app.package}
                          </option>
                        ))}
                        <option value="__custom__">{t('kiosk.overrideCustomOption')}</option>
                      </select>
                      {isCustomMode && !readOnly && (
                        <div className="flex w-full items-center gap-1.5 pl-26">
                          <input
                            aria-label={`${m.manufacturer} ${m.model} ${cat} package`}
                            value={customDraft[cellKey] ?? ''}
                            onChange={(e) => {
                              setCustomDraft((p) => ({ ...p, [cellKey]: e.target.value }))
                              setCustomError((p) => ({ ...p, [cellKey]: '' }))
                            }}
                            placeholder={t('kiosk.addPkgPlaceholder')}
                            className="h-8 flex-1 rounded-ctl border border-line-strong bg-surface px-2 font-mono text-[12px]"
                          />
                          <Button
                            size="sm"
                            onClick={() => {
                              const pkg = (customDraft[cellKey] ?? '').trim()
                              if (!PKG_RE.test(pkg) || PROTECTED_OVERRIDE_PKGS.has(pkg)) {
                                setCustomError((p) => ({ ...p, [cellKey]: t('kiosk.overridePkgInvalid') }))
                                return
                              }
                              upsertOverride(m.manufacturer, m.model, cat, pkg)
                              setCustomDraft((p) => {
                                const next = { ...p }
                                delete next[cellKey]
                                return next
                              })
                            }}
                          >
                            {t('kiosk.add')}
                          </Button>
                        </div>
                      )}
                      {customError[cellKey] && <p className="w-full pl-26 text-[11px] text-danger">{customError[cellKey]}</p>}
                    </div>
                  )
                })}
              </div>
            )
          })}
        </div>
      )}
    </Section>
  )
}

function AppRow({
  item, index, single, readOnly, overrideCount, boundReleaseId, matchingReleases, onBindRelease, onRemove,
}: {
  item: KioskItem
  index: number
  single: boolean
  readOnly: boolean
  overrideCount: number
  boundReleaseId: string
  matchingReleases: ApiAppRelease[]
  onBindRelease: (releaseId: string) => void
  onRemove: () => void
}) {
  const { t, i18n } = useTranslation()
  const controls = useDragControls()
  const tile = resolveKioskTile(item)
  const name = i18n.language === 'id' ? tile.nameId : tile.name
  const dim = single && index > 0
  return (
    <Reorder.Item value={item} dragListener={false} dragControls={controls} transition={{ duration: dur.base, ease: snap }}
      whileDrag={{ scale: 1.015, boxShadow: '0 10px 24px rgba(0,0,0,.14)' }}
      className={cx('relative flex flex-wrap items-center gap-2.5 rounded-ctl border border-line bg-surface py-1.5 pr-2 pl-1 select-none', dim && 'opacity-45')}>
      <button aria-label="Drag to reorder" disabled={readOnly} onPointerDown={(e) => { if (!readOnly) controls.start(e) }}
        className="flex h-8 w-6 cursor-grab touch-none items-center justify-center text-ink-3 hover:text-ink active:cursor-grabbing disabled:opacity-40"><GripVertical className="size-4" /></button>
      <span className="w-4 text-right font-mono text-[11px] text-ink-3">{index + 1}</span>
      <span className="flex size-8 items-center justify-center rounded-[7px] text-white" style={{ background: tile.tone }}><tile.icon className="size-4" /></span>
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-1.5">
          <span className="truncate text-[14px] font-medium">{name}</span>
          {tile.isCategory && <Badge tone="info">{t('kiosk.categoryBadge')}</Badge>}
          {overrideCount > 0 && <Badge tone="warn">{t('kiosk.overrideCount', { n: overrideCount })}</Badge>}
          {boundReleaseId && <Badge tone="ok">{t('kiosk.prereqBoundBadge')}</Badge>}
        </span>
        <span className="block truncate font-mono text-[11px] text-ink-3">{tile.subtitle}</span>
      </span>
      {single && index === 0 && <Badge tone="info"><Lock className="size-3" />{t('kiosk.single')}</Badge>}
      {!readOnly && <button aria-label={t('kiosk.remove')} onClick={onRemove} className="flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-danger"><X className="size-4" /></button>}
      {!readOnly && (matchingReleases.length > 0 || boundReleaseId !== '') && (
        <div className="flex w-full items-center gap-2 pl-9 pr-2 pb-1">
          <span className="text-[11px] text-ink-3">{t('kiosk.prereqLabel')}:</span>
          <select
            aria-label={t('kiosk.prereqSelectFor', { target: tile.subtitle })}
            value={boundReleaseId}
            onChange={(e) => onBindRelease(e.target.value)}
            className="h-7 flex-1 rounded-ctl border border-line-strong bg-sunken px-2 font-mono text-[11px] text-ink outline-none focus:border-ink"
          >
            <option value="">{t('kiosk.prereqNone')}</option>
            {matchingReleases.map((r) => (
              <option key={r.id} value={r.id}>
                {r.package} · {r.version_name || '—'} ({r.version_code})
              </option>
            ))}
          </select>
        </div>
      )}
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
  const firstTile = cfg.items[0] ? resolveKioskTile(cfg.items[0]) : null
  const first = firstTile ? (lang === 'id' ? firstTile.nameId : firstTile.name) : '—'
  const items = useMemo(() => [
    cfg.mode === 'single' ? t('kiosk.summarySingle', { app: first }) : t('kiosk.summaryApps', { n: cfg.items.length }),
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
