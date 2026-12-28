import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Check, Info, RefreshCw, Rocket, Save, Undo2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import {
  ApiError, fetchDeviceApps, fetchDevices, listApkReleases, preflightKioskPolicy,
  type ApiAppRelease, type ApiDeviceApp, type ApiKioskPreflight,
} from '../../lib/api'
import { deriveExitPin, validExitPin } from '../../lib/exitPin'
import { formatPreflightBlocked, formatUserError, LocalValidationError } from '../../lib/errors'
import { tenant } from '../../mock/data'
import { type KioskConfig } from '../kiosk/kioskModel'
import {
  buildKioskPayload, BuilderWorkspace, configFromPolicyKioskRule, Field, KioskReviewPanel,
  modelKey, ModelOverridesSection, PKG_RE, PROTECTED_OVERRIDE_PKGS, type DeviceModelGroup,
} from '../kiosk/KioskBuilderShared'
import { OtherDraftBadge, PublishConfirmModal, type TabDirtyControls } from './GroupPolicyControls'
import type { GroupPolicyHandle, PolicySection } from './useGroupPolicy'
import type { GroupHandoff } from '../policies/inventoryAppChange'

function allowTextFromKioskRule(kioskRule: Record<string, unknown> | undefined): string {
  const allow = Array.isArray(kioskRule?.['allowlist'])
    ? (kioskRule['allowlist'] as unknown[]).filter((x): x is string => typeof x === 'string')
    : []
  return allow.join('\n')
}

export function GroupKioskTab({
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
  const { t, i18n } = useTranslation()
  const detail = policy.detail
  const kioskRule = policy.rules['kiosk'] as Record<string, unknown> | undefined

  const [baseline, setBaseline] = useState<KioskConfig>(() => configFromPolicyKioskRule(kioskRule, groupName))
  const [draft, setDraft] = useState<KioskConfig>(() => configFromPolicyKioskRule(kioskRule, groupName))
  const [newPin, setNewPin] = useState('')
  const [localError, setLocalError] = useState('')
  const [reviewOpen, setReviewOpen] = useState(false)
  const [preflight, setPreflight] = useState<ApiKioskPreflight | null>(null)
  const [preflightLoading, setPreflightLoading] = useState(false)
  const [preflightError, setPreflightError] = useState('')
  const [groupModels, setGroupModels] = useState<DeviceModelGroup[]>([])
  const [appsByDevice, setAppsByDevice] = useState<Record<string, ApiDeviceApp[]>>({})
  const [approvedReleases, setApprovedReleases] = useState<ApiAppRelease[]>([])
  const [tablet, setTablet] = useState(false)
  const [lang, setLang] = useState<'en' | 'id'>((i18n.language as 'en' | 'id') ?? 'en')
  const [rawAllowText, setRawAllowText] = useState(() => allowTextFromKioskRule(kioskRule))
  const [publishConfirmSections, setPublishConfirmSections] = useState<PolicySection[] | null>(null)

  useEffect(() => {
    const cfg = configFromPolicyKioskRule(kioskRule, groupName)
    setBaseline(cfg)
    setDraft(cfg)
    setNewPin('')
    setRawAllowText(allowTextFromKioskRule(kioskRule))
  }, [detail?.id, detail?.revision, groupId, groupName])

  // Only clear errors/preflight when switching group or policy record, never on own save revision bump.
  useEffect(() => {
    setLocalError('')
    setPreflight(null)
    setPreflightError('')
    setReviewOpen(false)
    setPublishConfirmSections(null)
  }, [detail?.id, groupId])

  useEffect(() => {
    const c = new AbortController()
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

  useEffect(() => {
    if (!groupId) { setGroupModels([]); return }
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
            groupId,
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
  }, [base, groupId])

  const loadSampleApps = useCallback(async (deviceId: string) => {
    if (!deviceId || appsByDevice[deviceId]) return
    try {
      const resp = await fetchDeviceApps(base, deviceId, { credentials: 'include' })
      setAppsByDevice((prev) => ({
        ...prev,
        [deviceId]: resp.apps.filter((a) => a.launchable !== false),
      }))
    } catch {
      /* manual package entry remains available */
    }
  }, [appsByDevice, base])

  // The handoff names a device: show its readable name, not a bare id.
  const [handoffDeviceName, setHandoffDeviceName] = useState('')
  useEffect(() => {
    if (!handoff?.deviceId) { setHandoffDeviceName(''); return }
    const c = new AbortController()
    fetchDevices(base, { groupId, pageSize: 50, signal: c.signal, credentials: 'include' })
      .then((res) => { if (!c.signal.aborted) setHandoffDeviceName(res.devices.find((d) => d.id === handoff.deviceId)?.name ?? '') })
      .catch(() => { /* the id stays as the fallback label */ })
    return () => c.abort()
  }, [base, groupId, handoff?.deviceId])

  const set = <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => {
    setPreflight(null)
    setLocalError('')
    setDraft((d) => {
      if (k === 'mode' && v === 'single' && d.items.length > 1) {
        return { ...d, mode: 'single', items: d.items.slice(0, 1) }
      }
      return { ...d, [k]: v }
    })
  }
  const setStrip = (k: keyof KioskConfig['strip'], v: boolean) => {
    setPreflight(null)
    setLocalError('')
    setDraft((d) => ({ ...d, strip: { ...d.strip, [k]: v } }))
  }

  const dirty = Boolean(detail) && (JSON.stringify(draft) !== JSON.stringify(baseline) || newPin !== '')

  const buildPatch = useCallback(async (opts: { skipPinValidation?: boolean } = {}) => {
    if (!opts.skipPinValidation && newPin && !validExitPin(newPin)) {
      throw new LocalValidationError('pol.live.rule.exitPinInvalid')
    }
    const nextKiosk = buildKioskPayload(draft)
    const pinVerifier = newPin && validExitPin(newPin) ? await deriveExitPin(newPin) : null
    return (rules: Record<string, unknown>) => {
      const priorKiosk = (rules['kiosk'] as Record<string, unknown> | undefined) ?? {}
      const mergedKiosk = { ...nextKiosk }
      if (pinVerifier) {
        mergedKiosk['exit_pin'] = pinVerifier
      } else if (priorKiosk['exit_pin']) {
        mergedKiosk['exit_pin'] = priorKiosk['exit_pin']
      }
      return { ...rules, kiosk: mergedKiosk }
    }
  }, [draft, newPin])

  const runPreflight = async () => {
    if (!detail) return
    setPreflightLoading(true)
    setPreflightError('')
    try {
      const patchFn = await buildPatch({ skipPinValidation: true })
      const candidateRules = patchFn(policy.rules)
      const report = await preflightKioskPolicy(base, detail.id, candidateRules, 'include')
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

  const saveDraft = useCallback(async (): Promise<boolean> => {
    if (!detail || !canWrite || policy.busy) return false
    setLocalError('')
    try {
      const patchFn = await buildPatch()
      const saved = await policy.saveRulesPatch(patchFn)
      if (saved) {
        setNewPin('')
        return true
      }
      return false
    } catch (e) {
      setLocalError(formatUserError(e, t, 'kiosk.liveError'))
      return false
    }
  }, [buildPatch, canWrite, detail, policy, t])

  const discard = useCallback(() => {
    setDraft(baseline)
    setNewPin('')
    setRawAllowText(allowTextFromKioskRule(kioskRule))
    setPreflight(null)
    setLocalError('')
  }, [baseline, kioskRule])

  useEffect(() => {
    onDirtyChange?.({ dirty, canSave: true, saveDraft, discard })
  }, [dirty, discard, onDirtyChange, saveDraft])

  const openPublishDialog = async () => {
    if (!detail || !canWrite || policy.busy) return
    setLocalError('')
    try {
      const needSave = dirty || !detail.has_draft
      const patchFn = needSave ? await buildPatch() : undefined
      const candidate = patchFn ? patchFn(policy.rules) : policy.rules
      setPublishConfirmSections(policy.diffAgainstPublished(candidate))
    } catch (e) {
      setLocalError(formatUserError(e, t, 'kiosk.liveError'))
    }
  }

  const confirmPublish = async () => {
    if (!detail || !canWrite || policy.busy) return
    setLocalError('')
    try {
      const needSave = dirty || !detail.has_draft
      const patchFn = needSave ? await buildPatch() : undefined
      const published = await policy.saveAndPublish(patchFn, { rethrowPreflight: true })
      if (published) {
        setReviewOpen(false)
        setPreflight(null)
        setLocalError('')
        setNewPin('')
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 422 && e.preflight) {
        setPreflight(e.preflight)
        setLocalError(formatPreflightBlocked(e.preflight.publish_blocked_reason, t).text)
      } else {
        setLocalError(formatUserError(e, t, 'kiosk.liveError'))
      }
    } finally {
      setPublishConfirmSections(null)
    }
  }

  const pinConfigured = Boolean(kioskRule?.['exit_pin'])
  const computedKioskPreview = buildKioskPayload(draft)

  if (policy.loading && !detail) {
    return <p className="text-[13px] text-ink-3">{t('groupHub.policyLoading')}</p>
  }
  if (!detail) {
    return <p className="text-[13px] text-ink-3">{policy.error || t('groupHub.policyMissing')}</p>
  }

  return (
    <div className="space-y-4">
      {!canWrite && (
        <div className="flex items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2">
          <Info className="size-4 shrink-0 text-ink-3" />{t('kiosk.readOnlyNotice')}
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-4 py-3 sm:px-5">
        <div className="flex flex-wrap items-center gap-2">
          {dirty ? (
            <span className="flex items-center gap-2 text-[13px] font-medium text-safety-ink">
              <span className="size-2 rounded-full bg-safety" />{t('kiosk.draft')}
            </span>
          ) : detail.has_draft ? (
            <Badge tone="warn">{t('groupHub.draftSavedBadge')}</Badge>
          ) : detail.published_version != null ? (
            <span className="flex items-center gap-1.5 font-mono text-[13px] text-ink-3">
              <Check className="size-3.5 text-ok" />{t('kiosk.published', { v: detail.published_version })}
            </span>
          ) : (
            <span className="font-mono text-[13px] text-ink-3">{t('kiosk.neverPublished')}</span>
          )}
          <OtherDraftBadge storedDraftSections={policy.storedDraftSections} currentSection="kiosk" />
        </div>
        {canWrite && (
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={!dirty || policy.busy} onClick={discard}>
              <Undo2 className="size-4" />{t('kiosk.discard')}
            </Button>
            <Button size="sm" disabled={!dirty || policy.busy} onClick={() => void saveDraft()}>
              <Save className="size-4" />{t('kiosk.saveDraft')}
            </Button>
            <Button size="sm" variant="primary" disabled={policy.busy || (!dirty && !detail.has_draft)} onClick={openReview}>
              <Rocket className="size-4" />{t('kiosk.reviewOpen')}
            </Button>
          </div>
        )}
      </div>

      {(localError || policy.error) && (
        <p role="alert" className="flex items-start gap-2 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{localError || policy.error}</span>
          {policy.conflict && (
            <Button size="sm" className="ml-auto" onClick={() => void policy.reload()}>
              <RefreshCw className="size-3.5" />{t('live.reload')}
            </Button>
          )}
        </p>
      )}

      {reviewOpen && (
        <KioskReviewPanel
          groupName={groupName}
          deviceCount={deviceCount}
          draft={draft}
          exitPinSet={pinConfigured || newPin.trim() !== ''}
          busy={policy.busy}
          preflight={preflight}
          preflightLoading={preflightLoading}
          preflightError={preflightError}
          onRecheck={() => void runPreflight()}
          onConfirm={() => void openPublishDialog()}
          onCancel={() => setReviewOpen(false)}
        />
      )}

      <PublishConfirmModal
        open={publishConfirmSections !== null}
        onClose={() => setPublishConfirmSections(null)}
        onConfirm={() => void confirmPublish()}
        busy={policy.busy}
        sections={publishConfirmSections ?? []}
        groupName={groupName}
        deviceCount={deviceCount}
      />

      {handoff && (
        <div role="note" data-testid="kiosk-handoff" className="mb-4 flex flex-wrap items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2">
          <Info className="size-4 shrink-0 text-ink-3" />
          <span>{t('groupHub.kiosk.handoff', {
            app: handoff.packageId,
            device: handoffDeviceName || handoff.deviceId,
          })}</span>
          {canWrite && (() => {
            const inKiosk = draft.items.some((it) => it.type === 'package' && it.package === handoff.packageId)
            return (
              <Button
                size="sm"
                className="ml-auto"
                data-testid="kiosk-handoff-toggle"
                onClick={() => {
                  setPreflight(null)
                  setLocalError('')
                  setDraft((d) => ({
                    ...d,
                    items: inKiosk
                      ? d.items.filter((it) => !(it.type === 'package' && it.package === handoff.packageId))
                      : [...d.items, { type: 'package' as const, package: handoff.packageId }],
                  }))
                }}
              >
                {inKiosk ? t('groupHub.kiosk.handoffRemove') : t('groupHub.kiosk.handoffAdd')}
              </Button>
            )
          })()}
          {!canWrite && <span className="ml-auto">{t('groupHub.kiosk.handoffReadOnly')}</span>}
        </div>
      )}

      <BuilderWorkspace
        containerClassName="px-0"
        draft={draft}
        set={set}
        setStrip={setStrip}
        readOnly={!canWrite}
        tablet={tablet}
        setTablet={setTablet}
        lang={lang}
        setLang={setLang}
        tenantShort={groupName.slice(0, 3).toUpperCase() || tenant.short}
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
            <p className="font-mono text-[13px] text-ink-3">{pinConfigured ? t('kiosk.pinConfigured') : t('kiosk.pinNotSet')}</p>
            {canWrite && (
              <Field label={t('kiosk.setPinLabel')}>
                <input aria-label={t('kiosk.setPinLabel')} type="password" inputMode="numeric" autoComplete="new-password"
                  value={newPin} onChange={(e) => { setNewPin(e.target.value); setPreflight(null); setLocalError('') }}
                  placeholder="••••••" className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[14px] outline-none focus:border-ink" />
              </Field>
            )}
          </div>
        }
        advancedSlot={
          <Card className="p-4 sm:p-5">
            <details data-testid="kiosk-advanced-mode">
              <summary className="cursor-pointer text-[14px] font-semibold text-ink select-none">
                {t('groupHub.advancedMode')}
              </summary>
              <div className="mt-3 space-y-3 border-t border-line pt-3">
                <p className="text-[13px] text-ink-3">{t('groupHub.advancedKioskHint')}</p>
                <div>
                  <MechLabel>{t('groupHub.advancedKioskAllowlist')}</MechLabel>
                  <textarea
                    aria-label={t('groupHub.advancedKioskAllowlist')}
                    rows={3}
                    spellCheck={false}
                    readOnly={!canWrite}
                    value={rawAllowText}
                    onChange={(e) => {
                      const text = e.target.value
                      setRawAllowText(text)
                      const pkgs = text.split('\n').map((s) => s.trim()).filter((s) => PKG_RE.test(s) && s !== 'id.cendoryx.agent')
                      const cats = draft.items.filter((it) => it.type === 'category')
                      set('items', [...cats, ...pkgs.map((p) => ({ type: 'package' as const, package: p }))])
                    }}
                    className="mt-1.5 w-full rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[12px] outline-none focus:border-ink"
                  />
                </div>
                <div>
                  <MechLabel>{t('groupHub.advancedKioskJson')}</MechLabel>
                  <pre className="mt-1.5 max-h-56 overflow-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[12px] text-ink-2">
                    {JSON.stringify(computedKioskPreview, null, 2)}
                  </pre>
                </div>
              </div>
            </details>
          </Card>
        }
      />
    </div>
  )
}
