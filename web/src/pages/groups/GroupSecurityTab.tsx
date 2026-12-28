import { useCallback, useEffect, useState } from 'react'
import { KeyRound, ShieldCheck, Sliders } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented } from '../../components/ui'
import { PKG_RE } from '../kiosk/KioskBuilderShared'
import {
  ExitPinControl, FLAG_FIELD, KNOWN_RULES, LocationEditor, PasswordEditor, RuleRow, triOf, without, type Tri,
} from '../policies/RuleEditor'
import { GroupPolicyActionBar, type TabDirtyControls } from './GroupPolicyControls'
import type { GroupPolicyHandle } from './useGroupPolicy'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

const HUB_KNOWN = new Set<string>([...KNOWN_RULES, 'managed_config', 'oem_config'])

const SECURITY_FLAG_KEYS = [
  'screen_capture',
  'status_bar',
  'usb',
  'camera',
  'bluetooth',
  'developer_options',
  'factory_reset',
  'install',
  'auto_time',
] as const

type OemDraft = {
  enabled: boolean
  pkg: string
  restrictionsText: string
}

function oemDraftFromRules(rules: Record<string, unknown>): OemDraft {
  const oem = rules['oem_config'] as { package?: unknown; restrictions?: unknown } | undefined
  if (!oem || typeof oem !== 'object') {
    return { enabled: false, pkg: '', restrictionsText: '{}' }
  }
  return {
    enabled: true,
    pkg: typeof oem.package === 'string' ? oem.package : '',
    restrictionsText: oem.restrictions && typeof oem.restrictions === 'object'
      ? JSON.stringify(oem.restrictions, null, 2)
      : '{}',
  }
}

export function parseOemRestrictions(text: string): Record<string, string | number | boolean> | null {
  try {
    const parsed = JSON.parse(text) as unknown
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null
    const entries: [string, string | number | boolean][] = []
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (!k || k.length > 200) return null
      if (typeof v !== 'string' && typeof v !== 'number' && typeof v !== 'boolean') return null
      entries.push([k, v])
    }
    if (entries.length > 100) return null
    // Use Object.fromEntries so special keys like __proto__ stay own data properties.
    return Object.fromEntries(entries)
  } catch {
    return null
  }
}

export function normalizeOemConfig(raw: unknown): string {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return 'none'
  const obj = raw as { package?: unknown; restrictions?: unknown }
  const pkg = typeof obj.package === 'string' ? obj.package.trim() : ''
  const rawRestr = obj.restrictions
  const sortedEntries: [string, unknown][] =
    rawRestr && typeof rawRestr === 'object' && !Array.isArray(rawRestr)
      ? Object.entries(rawRestr as Record<string, unknown>).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      : []
  const sortedRestr = Object.fromEntries(sortedEntries)
  return JSON.stringify({ package: pkg, restrictions: sortedRestr })
}

export function GroupSecurityTab({
  groupName,
  deviceCount,
  canWrite,
  policy,
  onDirtyChange,
}: {
  groupName: string
  deviceCount: number
  canWrite: boolean
  policy: GroupPolicyHandle
  onDirtyChange?: (controls: TabDirtyControls) => void
}) {
  const { t } = useTranslation()
  const detail = policy.detail

  const [localRules, setLocalRules] = useState<Record<string, unknown>>(policy.rules)
  const [oem, setOem] = useState<OemDraft>(() => oemDraftFromRules(policy.rules))
  const [oemError, setOemError] = useState('')
  const oemLocked = useLocked('oem_config')
  const [rawJsonText, setRawJsonText] = useState(() => JSON.stringify(policy.rules, null, 2))
  const [rawJsonError, setRawJsonError] = useState('')

  useEffect(() => {
    setLocalRules(policy.rules)
    setOem(oemDraftFromRules(policy.rules))
    setOemError('')
    setRawJsonText(JSON.stringify(policy.rules, null, 2))
    setRawJsonError('')
  }, [detail?.id, detail?.revision])

  const updateRules = useCallback((next: Record<string, unknown>) => {
    setLocalRules(next)
    setRawJsonText(JSON.stringify(next, null, 2))
    setRawJsonError('')
  }, [])

  const setFlag = (key: string, field: string, v: Tri) => {
    if (!canWrite) return
    if (v === 'absent') updateRules(without(localRules, key))
    else updateRules({ ...localRules, [key]: { [field]: v === 'yes' } })
  }

  const buildNextRules = useCallback((): Record<string, unknown> | null => {
    const next = { ...localRules }
    if (oem.enabled) {
      const pkg = oem.pkg.trim()
      if (!PKG_RE.test(pkg)) {
        setOemError(t('groupHub.security.oemPkgInvalid'))
        return null
      }
      const restrictions = parseOemRestrictions(oem.restrictionsText)
      if (!restrictions) {
        setOemError(t('groupHub.security.oemJsonInvalid'))
        return null
      }
      next['oem_config'] = { package: pkg, restrictions }
    } else {
      delete next['oem_config']
    }
    setOemError('')
    return next
  }, [localRules, oem, t])

  const currentOemSerialized = oem.enabled
    ? (() => {
        const r = parseOemRestrictions(oem.restrictionsText)
        return r ? normalizeOemConfig({ package: oem.pkg.trim(), restrictions: r }) : 'invalid'
      })()
    : 'none'
  const savedOemSerialized = normalizeOemConfig(policy.rules['oem_config'])

  const dirty =
    Boolean(detail) &&
    (JSON.stringify(localRules) !== JSON.stringify(policy.rules) ||
      currentOemSerialized !== savedOemSerialized)

  const saveDraft = useCallback(async () => {
    if (!canWrite || policy.busy) return false
    const next = buildNextRules()
    if (!next) return false
    const saved = await policy.saveRulesPatch(() => next)
    return Boolean(saved)
  }, [buildNextRules, canWrite, policy])

  const discard = useCallback(() => {
    updateRules(policy.rules)
    setOem(oemDraftFromRules(policy.rules))
    setOemError('')
  }, [policy.rules, updateRules])

  useEffect(() => {
    onDirtyChange?.({ dirty, canSave: true, saveDraft, discard })
  }, [dirty, discard, onDirtyChange, saveDraft])

  if (policy.loading && !detail) {
    return <p className="text-[13px] text-ink-3">{t('groupHub.policyLoading')}</p>
  }
  if (!detail) {
    return <p className="text-[13px] text-ink-3">{policy.error || t('groupHub.policyMissing')}</p>
  }

  const saveAndPublish = async (): Promise<boolean> => {
    if (!canWrite || policy.busy) return false
    if (dirty) {
      const next = buildNextRules()
      if (!next) return false
      return Boolean(await policy.saveAndPublish(() => next))
    }
    return Boolean(await policy.publish())
  }

  const kioskObj = (localRules['kiosk'] as Record<string, unknown> | undefined) ?? undefined
  const exitPinSet = Boolean(kioskObj?.['exit_pin'])
  const unknownKeys = Object.keys(localRules).filter((k) => !HUB_KNOWN.has(k))

  return (
    <div className="space-y-4">
      <GroupPolicyActionBar
        section="security"
        canWrite={canWrite}
        dirty={dirty}
        policy={policy}
        groupName={groupName}
        deviceCount={deviceCount}
        onDiscard={discard}
        onSaveDraft={saveDraft}
        buildCandidateRules={buildNextRules}
        onConfirmPublish={saveAndPublish}
      />

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        <Card className="p-4 sm:p-5">
          <div className="flex items-center gap-2">
            <ShieldCheck className="size-4 text-ink-3" aria-hidden />
            <h2 className="title-card">{t('groupHub.security.restrictionsTitle')}</h2>
          </div>
          <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.security.restrictionsHint')}</p>

          <div className="mt-3 divide-y divide-line">
            <RuleRow label={t('pol.live.rule.r_password')}>
              <PasswordEditor readOnly={!canWrite} rules={localRules} onChange={(next) => { if (canWrite) updateRules(next) }} />
            </RuleRow>

            {SECURITY_FLAG_KEYS.map((key) => {
              const field = FLAG_FIELD[key]!
              return (
                <RuleRow key={key} label={t(`pol.live.rule.r_${key}`)}>
                  <Segmented
                    disabled={!canWrite}
                    label={t(`pol.live.rule.r_${key}`)}
                    value={triOf(localRules, key, field)}
                    onChange={(v) => setFlag(key, field, v as Tri)}
                    options={[
                      { value: 'absent', label: t('pol.live.rule.default') },
                      { value: 'yes', label: t(`pol.live.rule.r_${key}_yes`) },
                      { value: 'no', label: t(`pol.live.rule.r_${key}_no`) },
                    ]}
                  />
                </RuleRow>
              )
            })}

            <RuleRow label={t('pol.live.rule.r_location')}>
              <LocationEditor readOnly={!canWrite} rules={localRules} onChange={(next) => { if (canWrite) updateRules(next) }} />
            </RuleRow>
          </div>
        </Card>

        <div className="space-y-4">
          <Card className="p-4 sm:p-5">
            <div className="flex items-center gap-2">
              <KeyRound className="size-4 text-ink-3" aria-hidden />
              <h2 className="title-card">{t('groupHub.security.exitPinTitle')}</h2>
            </div>
            <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.security.exitPinDesc')}</p>
            <div className="mt-2">
              <ExitPinControl
                readOnly={!canWrite}
                set={exitPinSet}
                onSet={(verifier) => {
                  if (!canWrite) return
                  const nextKiosk: Record<string, unknown> = { ...(kioskObj ?? {}), exit_pin: verifier }
                  if (!Array.isArray(nextKiosk['allowlist']) && !Array.isArray(nextKiosk['items'])) {
                    nextKiosk['allowlist'] = []
                  }
                  updateRules({ ...localRules, kiosk: nextKiosk })
                }}
                onClear={() => {
                  if (!canWrite || !kioskObj) return
                  const nextKiosk = { ...kioskObj }
                  delete nextKiosk['exit_pin']
                  updateRules({ ...localRules, kiosk: nextKiosk })
                }}
              />
            </div>
          </Card>

          <Card className="p-4 sm:p-5">
            <div className="flex flex-wrap items-center gap-2">
              <Sliders className="size-4 text-ink-3" aria-hidden />
              <h2 className="title-card">{t('groupHub.security.oemTitle')}</h2>
              {canWrite && (
                <Button
                  size="sm"
                  className="ml-auto"
                  disabled={oemLocked && !oem.enabled}
                  onClick={() => {
                    setOem((prev) => ({ ...prev, enabled: !prev.enabled }))
                    setOemError('')
                  }}
                >
                  {oem.enabled ? t('groupHub.security.oemDisable') : t('groupHub.security.oemEnable')}
                </Button>
              )}
            </div>
            <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.security.oemHint')}</p>
            <EditionNotice feature="oem_config" className="mt-2" />

            {oem.enabled && (
              <div className="mt-3 space-y-3 border-t border-line pt-3">
                <label className="block">
                  <span className="label-mech block">{t('groupHub.security.oemPackage')}</span>
                  <input
                    aria-label={t('groupHub.security.oemPackage')}
                    readOnly={!canWrite || oemLocked}
                    value={oem.pkg}
                    onChange={(e) => { setOem({ ...oem, pkg: e.target.value }); setOemError('') }}
                    placeholder="com.zebra.oemconfig.common"
                    className="mt-1.5 h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] outline-none focus:border-ink"
                  />
                </label>
                <label className="block">
                  <span className="label-mech block">{t('groupHub.security.oemRestrictions')}</span>
                  <textarea
                    aria-label={t('groupHub.security.oemRestrictions')}
                    rows={4}
                    spellCheck={false}
                    readOnly={!canWrite || oemLocked}
                    value={oem.restrictionsText}
                    onChange={(e) => { setOem({ ...oem, restrictionsText: e.target.value }); setOemError('') }}
                    className="mt-1.5 w-full rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[12px] outline-none focus:border-ink"
                  />
                </label>
                {oemError && <p role="alert" className="text-[13px] text-danger">{oemError}</p>}
              </div>
            )}
          </Card>

          <Card className="p-4 sm:p-5">
            <details data-testid="security-advanced-mode">
              <summary className="cursor-pointer text-[14px] font-semibold text-ink select-none">
                {t('groupHub.advancedMode')}
                {unknownKeys.length > 0 && <span className="ml-2"><Badge tone="warn">{String(unknownKeys.length)}</Badge></span>}
              </summary>
              <div className="mt-3 space-y-3 border-t border-line pt-3">
                <p className="text-[13px] text-ink-3">{t('groupHub.security.advancedHint')}</p>
                {unknownKeys.length === 0 ? (
                  <p className="text-[13px] text-ink-3">{t('groupHub.security.noUnknownKeys')}</p>
                ) : (
                  <p className="text-[13px] text-safety-ink">{t('pol.live.rawPreserved', { keys: unknownKeys.join(', ') })}</p>
                )}
                <div>
                  <MechLabel>{t('groupHub.security.rawJsonLabel')}</MechLabel>
                  <textarea
                    aria-label={t('groupHub.security.rawJsonLabel')}
                    rows={6}
                    spellCheck={false}
                    readOnly={!canWrite}
                    value={rawJsonText}
                    onChange={(e) => { setRawJsonText(e.target.value); setRawJsonError('') }}
                    className="mt-1.5 w-full rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[12px] outline-none focus:border-ink"
                  />
                  {rawJsonError && <p role="alert" className="mt-1 text-[13px] text-danger">{rawJsonError}</p>}
                  {canWrite && (
                    <Button
                      size="sm"
                      className="mt-2"
                      onClick={() => {
                        try {
                          const parsed = JSON.parse(rawJsonText) as unknown
                          if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
                            setRawJsonError(t('groupHub.security.rawJsonInvalid'))
                            return
                          }
                          const obj = parsed as Record<string, unknown>
                          setLocalRules(obj)
                          setOem(oemDraftFromRules(obj))
                          setRawJsonError('')
                        } catch {
                          setRawJsonError(t('groupHub.security.rawJsonInvalid'))
                        }
                      }}
                    >
                      {t('groupHub.security.applyRawJson')}
                    </Button>
                  )}
                </div>
              </div>
            </details>
          </Card>
        </div>
      </div>
    </div>
  )
}
