import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ApiError, fetchGroupPolicies, fetchPolicyDetail, publishPolicy, savePolicyDraft,
  type ApiPolicyDetail,
} from '../../lib/api'
import { formatPreflightBlocked, formatUserError } from '../../lib/errors'
import { useToast } from '../../app/toast'

export function publishedPolicyRules(detail: ApiPolicyDetail | null): Record<string, unknown> {
  if (!detail) return {}
  const versions = Array.isArray(detail.versions) ? detail.versions : []
  const published = [...versions]
    .filter((v) => v.state !== 'draft')
    .sort((a, b) => b.version_number - a.version_number)[0]
  return published?.rules ?? {}
}

export function currentPolicyRules(detail: ApiPolicyDetail | null): Record<string, unknown> {
  if (!detail) return {}
  const versions = Array.isArray(detail.versions) ? detail.versions : []
  const draft = versions.find((v) => v.state === 'draft')
  return draft?.rules ?? publishedPolicyRules(detail)
}

export const POLICY_SECTIONS = ['kiosk', 'apps', 'web', 'security'] as const
export type PolicySection = (typeof POLICY_SECTIONS)[number]

const SECURITY_KNOWN_KEYS = new Set([
  'password',
  'location',
  'oem_config',
  'screen_capture',
  'status_bar',
  'usb',
  'camera',
  'bluetooth',
  'developer_options',
  'factory_reset',
  'install',
  'auto_time',
])
const NON_SECURITY_ROOT_KEYS = new Set(['kiosk', 'apps', 'managed_config', 'web_filter'])

function stableSerialize(value: unknown): string {
  if (value === undefined) return 'undefined'
  if (value === null || typeof value !== 'object') return JSON.stringify(value)
  if (Array.isArray(value)) return '[' + value.map((v) => stableSerialize(v)).join(',') + ']'
  const obj = value as Record<string, unknown>
  const keys = Object.keys(obj).filter((k) => obj[k] !== undefined).sort()
  return '{' + keys.map((k) => JSON.stringify(k) + ':' + stableSerialize(obj[k])).join(',') + '}'
}

function kioskPartWithoutPin(rules: Record<string, unknown>): unknown {
  const k = rules['kiosk']
  if (!k || typeof k !== 'object' || Array.isArray(k)) return null
  const { exit_pin: exitPin, ...rest } = k as Record<string, unknown>
  const keys = Object.keys(rest)
  if (keys.length === 0) return null
  // GroupSecurityTab sets allowlist: [] only as a carrier when adding exit_pin to an empty kiosk rule.
  if (
    exitPin != null &&
    keys.length === 1 &&
    Array.isArray(rest['allowlist']) &&
    rest['allowlist'].length === 0
  ) {
    return null
  }
  return rest
}

function securitySlice(rules: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const key of Object.keys(rules).sort()) {
    if (SECURITY_KNOWN_KEYS.has(key) || !NON_SECURITY_ROOT_KEYS.has(key)) {
      out[key] = rules[key]
    }
  }
  const kioskObj = rules['kiosk']
  if (kioskObj && typeof kioskObj === 'object' && !Array.isArray(kioskObj)) {
    const pin = (kioskObj as Record<string, unknown>)['exit_pin']
    if (pin !== undefined) out['kiosk_exit_pin'] = pin
  }
  return out
}

function sectionSignature(rules: Record<string, unknown>, section: PolicySection): string {
  if (section === 'kiosk') return stableSerialize(kioskPartWithoutPin(rules))
  if (section === 'apps') return stableSerialize({ apps: rules['apps'] ?? null, managed_config: rules['managed_config'] ?? null })
  if (section === 'web') return stableSerialize(rules['web_filter'] ?? null)
  return stableSerialize(securitySlice(rules))
}

export function diffPolicySections(
  candidate: Record<string, unknown>,
  baseline: Record<string, unknown>,
): PolicySection[] {
  return POLICY_SECTIONS.filter((s) => sectionSignature(candidate, s) !== sectionSignature(baseline, s))
}

export type SavePatchOptions = {
  silentToast?: boolean
}

export type PublishOptions = {
  silentToast?: boolean
  rethrowPreflight?: boolean
}

export function useGroupPolicy(base: string | null, groupId: string, enabled = true) {
  const { t } = useTranslation()
  const toast = useToast()
  const [detail, setDetail] = useState<ApiPolicyDetail | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState(false)

  const reload = useCallback(async (signal?: AbortSignal) => {
    if (!base || !enabled || !groupId) {
      setLoading(false)
      return
    }
    setLoading(true)
    setError('')
    try {
      const candidates = await fetchGroupPolicies(base, groupId, signal)
      if (signal?.aborted) return
      if (candidates.length === 0) {
        setDetail(null)
        return
      }
      const full = await fetchPolicyDetail(base, candidates[0].id, { signal, credentials: 'include' })
      if (!signal?.aborted) {
        setDetail(full)
        setConflict(false)
      }
    } catch (e) {
      if (!signal?.aborted) {
        setError(formatUserError(e, t, 'groupHub.policyLoadError'))
      }
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [base, enabled, groupId, t])

  useEffect(() => {
    if (!base || !enabled || !groupId) {
      setDetail(null)
      setLoading(false)
      return
    }
    const c = new AbortController()
    void reload(c.signal)
    return () => c.abort()
  }, [base, enabled, groupId, reload])

  const handleConflict = useCallback(async (policyId: string) => {
    const msg = t('groupHub.policyConflict')
    setConflict(true)
    setError(msg)
    toast({ tone: 'info', title: msg })
    if (!base) return
    try {
      const fresh = await fetchPolicyDetail(base, policyId, { credentials: 'include' })
      setDetail(fresh)
    } catch {
      // Keep the conflict message even if reload fails.
    }
  }, [base, t, toast])

  const rules = useMemo(() => currentPolicyRules(detail), [detail])
  const publishedRules = useMemo(() => publishedPolicyRules(detail), [detail])
  const storedDraftSections = useMemo(
    () => (detail?.has_draft ? diffPolicySections(rules, publishedRules) : []),
    [detail?.has_draft, publishedRules, rules],
  )
  const diffAgainstPublished = useCallback(
    (candidateRules?: Record<string, unknown>) => diffPolicySections(candidateRules ?? rules, publishedRules),
    [publishedRules, rules],
  )

  const saveRulesPatch = useCallback(async (
    patchFn: (current: Record<string, unknown>) => Record<string, unknown>,
    opts: SavePatchOptions = {},
  ): Promise<ApiPolicyDetail | null> => {
    if (!base || !detail) return null
    setBusy(true)
    setError('')
    setConflict(false)
    try {
      const nextRules = patchFn(currentPolicyRules(detail))
      const saved = await savePolicyDraft(base, detail.id, detail.revision, nextRules, 'include')
      setDetail(saved)
      if (!opts.silentToast) {
        toast({ tone: 'ok', title: t('groupHub.policySaved') })
      }
      return saved
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        await handleConflict(detail.id)
      } else {
        setError(formatUserError(e, t, 'pol.live.error'))
      }
      return null
    } finally {
      setBusy(false)
    }
  }, [base, detail, handleConflict, t, toast])

  const publishRevision = useCallback(async (
    policyId: string,
    expectedRevision: number,
    opts: PublishOptions = {},
  ): Promise<ApiPolicyDetail | null> => {
    if (!base) return null
    const published = await publishPolicy(base, policyId, expectedRevision, 'include')
    setDetail(published)
    if (!opts.silentToast) {
      toast({ tone: 'ok', title: t('groupHub.policyPublished', { v: published.published_version ?? '?' }) })
    }
    return published
  }, [base, t, toast])

  const publish = useCallback(async (opts: PublishOptions = {}): Promise<ApiPolicyDetail | null> => {
    if (!base || !detail) return null
    setBusy(true)
    setError('')
    setConflict(false)
    try {
      return await publishRevision(detail.id, detail.revision, opts)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        await handleConflict(detail.id)
        return null
      }
      if (e instanceof ApiError && e.status === 422 && e.preflight) {
        if (opts.rethrowPreflight) throw e
        setError(formatPreflightBlocked(e.preflight.publish_blocked_reason, t).text)
        return null
      }
      setError(formatUserError(e, t, 'pol.live.error'))
      return null
    } finally {
      setBusy(false)
    }
  }, [base, detail, handleConflict, publishRevision, t])

  const saveAndPublish = useCallback(async (
    patchFn?: (current: Record<string, unknown>) => Record<string, unknown>,
    opts: PublishOptions = {},
  ): Promise<ApiPolicyDetail | null> => {
    if (!base || !detail) return null
    setBusy(true)
    setError('')
    setConflict(false)
    try {
      let target = detail
      if (patchFn) {
        const nextRules = patchFn(currentPolicyRules(detail))
        target = await savePolicyDraft(base, detail.id, detail.revision, nextRules, 'include')
        setDetail(target)
      }
      return await publishRevision(target.id, target.revision, opts)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        await handleConflict(detail.id)
        return null
      }
      if (e instanceof ApiError && e.status === 422 && e.preflight) {
        if (opts.rethrowPreflight) throw e
        setError(formatPreflightBlocked(e.preflight.publish_blocked_reason, t).text)
        return null
      }
      setError(formatUserError(e, t, 'pol.live.error'))
      return null
    } finally {
      setBusy(false)
    }
  }, [base, detail, handleConflict, publishRevision, t])

  return {
    detail,
    rules,
    publishedRules,
    storedDraftSections,
    diffAgainstPublished,
    loading,
    busy,
    error,
    setError,
    conflict,
    clearConflict: () => setConflict(false),
    reload,
    saveRulesPatch,
    publish,
    saveAndPublish,
  }
}

export type GroupPolicyHandle = ReturnType<typeof useGroupPolicy>
