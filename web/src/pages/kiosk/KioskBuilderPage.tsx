import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Check, Info, Rocket, Save, Undo2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, MechLabel, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { groupById, siteById, tenant } from '../../mock/data'
import { deriveExitPin, validExitPin } from '../../lib/exitPin'
import { fmtNum } from '../../lib/format'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { POLICY_WRITE_ROLES } from '../../lib/roles'
import {
  ApiError, fetchDeviceApps, fetchDevices, fetchKioskProfiles, fetchPolicyDetail, listApkReleases, preflightKioskPolicy, publishPolicy, resolveApiBase, savePolicyDraft,
  type ApiAppRelease, type ApiDeviceApp, type ApiKioskPreflight, type ApiKioskProfile, type ApiPolicyDetail,
} from '../../lib/api'
import { kioskProfiles, type KioskConfig, type KioskProfile } from './kioskModel'
import { formatPreflightBlocked, formatUserError, LocalValidationError } from '../../lib/errors'
import {
  buildKioskPayload, BuilderWorkspace, configFromApi, Field, KioskReviewPanel,
  modelKey, ModelOverridesSection, PinRow, PROTECTED_OVERRIDE_PKGS, type DeviceModelGroup,
} from './KioskBuilderShared'
import { EmptyState } from '../../components/EmptyState'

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
    } catch (e) {
      if (!signal?.aborted) setError(formatUserError(e, t, 'kiosk.loadError'))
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
  }, [base])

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
        <p className="px-4 text-[13px] text-ink-3 sm:px-6">{t('kiosk.loading')}</p>
      </div>
    )
  }

  if (!active || !draft) {
    return (
      <div className="pb-8">
        <PageHeader title={t('kiosk.title')} subtitle={t('kiosk.subtitle')} />
        {error && <p role="alert" className="px-4 text-[13px] text-danger sm:px-6">{error}</p>}
        {!error && <EmptyState kind="kiosk" to="/groups" />}
      </div>
    )
  }

  return (
    <div className="pb-8" data-testid="kiosk-live-root">
      <PageHeader
        title={t('kiosk.title')}
        subtitle={t('kiosk.subtitle')}
        actions={
          <div className="flex flex-wrap items-center gap-2">
              <select aria-label={t('kiosk.groupLabel')} value={active.group_id} onChange={(e) => selectGroup(e.target.value)}
              className="h-9 min-w-[200px] rounded-ctl border border-line-strong bg-surface px-3 text-[13px] font-medium">
              {profiles.map((p) => (
                <option key={p.group_id} value={p.group_id}>{p.group_name}</option>
              ))}
            </select>
          </div>
        }
      />

      <div data-testid="legacy-route-banner" className="mx-4 mb-4 flex flex-wrap items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2 sm:mx-6">
        <Info className="size-4 shrink-0 text-ink-3" />
        <span>{t('groupHub.legacyBanner')}</span>
        <Link to="/groups/$groupId" params={{ groupId: active.group_id }} search={{ tab: 'kiosk' }} className="ml-auto font-semibold text-ink underline underline-offset-2" data-testid="legacy-route-open">
          {t('groupHub.legacyOpenGroup')} →
        </Link>
      </div>

      {!canWrite && (
        <div className="mx-4 mb-4 flex items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2 sm:mx-6">
          <Info className="size-4 shrink-0 text-ink-3" />{t('kiosk.readOnlyNotice')}
        </div>
      )}

      {/* profile & publish bar */}
      <div className="mx-4 mb-4 flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-4 py-3 sm:mx-6 sm:px-5">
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

      {error && <p role="alert" className="mx-4 mb-4 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger sm:mx-6">{error}</p>}

      {reviewOpen && (
        <KioskReviewPanel
          className="mx-4 mb-4 sm:mx-6"
          groupName={active.group_name}
          deviceCount={active.device_count}
          draft={draft}
          exitPinSet={pinConfigured || newPin.trim() !== ''}
          busy={busy}
          preflight={preflight}
          preflightLoading={preflightLoading}
          preflightError={preflightError}
          onRecheck={() => void runPreflight()}
          onConfirm={() => void confirmPublish()}
          onCancel={() => setReviewOpen(false)}
        />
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
          <div className="flex max-w-full overflow-x-auto rounded-ctl border border-line bg-sunken p-[2px]">
            {profiles.map((p) => (
              <button key={p.id} onClick={() => switchProfile(p.id)} aria-pressed={p.id === activeId}
                className={cx('h-8 shrink-0 rounded-[4px] px-3 text-[13px] font-medium transition-colors', p.id === activeId ? 'border border-line-strong bg-surface text-ink' : 'text-ink-3 hover:text-ink')}>
                {p.name}
              </button>
            ))}
          </div>
        }
      />

      <div className="mx-4 mb-4 flex items-center gap-2 rounded-card border border-safety/50 bg-safety-soft px-4 py-2.5 text-[13px] text-safety-ink sm:mx-6" role="note">
        <Info className="size-4 shrink-0" />{t('kiosk.demoBanner')}
      </div>

      <div className="mx-4 mb-4 flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-4 py-3 sm:mx-6 sm:px-5">
        <div>
          <MechLabel>{t('kiosk.assignedTo')}</MechLabel>
          <div className="mt-0.5 flex flex-wrap gap-1.5">
            {active.groupIds.map((g) => <Badge key={g}>{groupById[g].name} · {siteById[groupById[g].siteId].name.split(' ')[0]}</Badge>)}
            <span className="font-mono text-[12px] text-ink-3">{t('kiosk.devicesN', { n: fmtNum(deviceCount) })}</span>
          </div>
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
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
