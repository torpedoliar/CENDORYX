import { useEffect, useMemo, useState } from 'react'
import { AlertTriangle, Globe, RefreshCw, Rocket, Save, Undo2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented } from '../../components/ui'
import type { GroupPolicyHandle } from './useGroupPolicy'

type WebFilterMode = 'off' | 'blocklist' | 'allowlist'

function validDomain(d: string): boolean {
  if (!d || d.length > 253) return false
  const labels = d.split('.')
  if (labels.length < 2) return false
  return labels.every((l) => l.length >= 1 && l.length <= 63 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(l))
}

function readWebFilter(rules: Record<string, unknown>): { mode: WebFilterMode; domains: string[] } {
  const wf = rules['web_filter'] as { mode?: unknown; domains?: unknown } | undefined
  if (!wf || typeof wf !== 'object') return { mode: 'off', domains: [] }
  const mode: WebFilterMode = wf.mode === 'blocklist' || wf.mode === 'allowlist' ? wf.mode : 'off'
  const domains = Array.isArray(wf.domains)
    ? wf.domains.filter((x): x is string => typeof x === 'string')
    : []
  return { mode, domains }
}

export function GroupWebTab({
  canWrite,
  policy,
}: {
  canWrite: boolean
  policy: GroupPolicyHandle
}) {
  const { t } = useTranslation()
  const detail = policy.detail
  const saved = useMemo(() => readWebFilter(policy.rules), [policy.rules])

  const [mode, setMode] = useState<WebFilterMode>(saved.mode)
  const [rawText, setRawText] = useState(saved.domains.join('\n'))

  useEffect(() => {
    setMode(saved.mode)
    setRawText(saved.domains.join('\n'))
  }, [detail?.id, detail?.revision, saved.mode, saved.domains.join('\n')])

  const parsed = useMemo(() => {
    const lines = rawText.split('\n')
    const domains: string[] = []
    const lineErrors: { line: number; value: string }[] = []
    lines.forEach((line, idx) => {
      const trimmed = line.trim().toLowerCase()
      if (!trimmed) return
      if (!validDomain(trimmed)) {
        lineErrors.push({ line: idx + 1, value: line.trim() })
      } else {
        domains.push(trimmed)
      }
    })
    return { domains, lineErrors }
  }, [rawText])

  if (policy.loading && !detail) {
    return <p className="text-[13px] text-ink-3">{t('groupHub.policyLoading')}</p>
  }
  if (!detail) {
    return <p className="text-[13px] text-ink-3">{policy.error || t('groupHub.policyMissing')}</p>
  }

  const effectiveDomains = mode === 'off' ? [] : parsed.domains
  const tooMany = mode !== 'off' && effectiveDomains.length > 100
  const hasErrors = mode !== 'off' && (parsed.lineErrors.length > 0 || tooMany)

  const dirty =
    mode !== saved.mode ||
    (mode !== 'off' && JSON.stringify(effectiveDomains) !== JSON.stringify(saved.domains))

  const patchFn = (rules: Record<string, unknown>) => ({
    ...rules,
    web_filter: { mode, domains: effectiveDomains },
  })

  return (
    <div className="space-y-4">
      {canWrite && (
        <div className="flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-4 py-3 sm:px-5">
          <span className="text-[13px] text-ink-2">
            {dirty ? t('kiosk.draft') : detail.has_draft ? t('pol.live.draftBadge') : detail.published_version != null ? t('kiosk.published', { v: detail.published_version }) : t('kiosk.neverPublished')}
          </span>
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button size="sm" disabled={!dirty || policy.busy} onClick={() => { setMode(saved.mode); setRawText(saved.domains.join('\n')) }}>
              <Undo2 className="size-4" />{t('groupHub.discard')}
            </Button>
            <Button size="sm" disabled={!dirty || policy.busy || hasErrors} onClick={() => void policy.saveRulesPatch(patchFn)}>
              <Save className="size-4" />{t('groupHub.saveDraft')}
            </Button>
            <Button size="sm" variant="primary" disabled={policy.busy || hasErrors || (!dirty && !detail.has_draft)} onClick={() => void policy.saveAndPublish(dirty ? patchFn : undefined)}>
              <Rocket className="size-4" />{t('groupHub.publish')}
            </Button>
          </div>
        </div>
      )}

      {policy.error && (
        <div role="alert" className="flex flex-wrap items-center gap-2 rounded-card border border-danger/40 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
          <AlertTriangle className="size-4 shrink-0" />
          <span>{policy.error}</span>
          {policy.conflict && (
            <Button size="sm" className="ml-auto" onClick={() => void policy.reload()}>
              <RefreshCw className="size-3.5" />{t('live.reload')}
            </Button>
          )}
        </div>
      )}

      <Card className="p-4 sm:p-5">
        <div className="flex flex-wrap items-center gap-2">
          <Globe className="size-4 text-ink-3" aria-hidden />
          <MechLabel>{t('groupHub.web.title')}</MechLabel>
          <Badge tone={mode === 'off' ? 'neutral' : mode === 'blocklist' ? 'warn' : 'ok'}>
            {mode === 'off' ? t('groupHub.web.modeOff') : mode === 'blocklist' ? t('groupHub.web.modeBlocklist') : t('groupHub.web.modeAllowlist')}
          </Badge>
        </div>
        <p className="mt-1 text-[13px] text-ink-3">{t('groupHub.web.hint')}</p>

        <div className="mt-4 space-y-4">
          <div className="overflow-x-auto">
            <div className="mb-1.5"><MechLabel>{t('groupHub.web.modeLabel')}</MechLabel></div>
            <Segmented
              label={t('groupHub.web.modeLabel')}
              value={mode}
              onChange={(v) => { if (canWrite) setMode(v) }}
              options={[
                { value: 'off', label: t('groupHub.web.modeOff') },
                { value: 'blocklist', label: t('groupHub.web.modeBlocklist') },
                { value: 'allowlist', label: t('groupHub.web.modeAllowlist') },
              ]}
            />
          </div>

          {mode === 'off' ? (
            <p className="rounded-ctl border border-line bg-sunken px-3.5 py-2.5 text-[13px] text-ink-2">
              {t('groupHub.web.offNote')}
            </p>
          ) : (
            <div className="space-y-2">
              <label className="block">
                <span className="label-mech block">{t('groupHub.web.domainsLabel')}</span>
                <textarea
                  aria-label={t('groupHub.web.domainsLabel')}
                  rows={8}
                  spellCheck={false}
                  readOnly={!canWrite}
                  value={rawText}
                  onChange={(e) => setRawText(e.target.value)}
                  placeholder={'example.com\nsub.example.com'}
                  className="mt-1.5 w-full rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[13px] outline-none focus:border-ink"
                />
              </label>
              <p className="text-[13px] text-ink-3">{t('groupHub.web.domainsHint')}</p>

              {hasErrors && (
                <div role="alert" className="space-y-1 rounded-ctl border border-danger/40 bg-danger-soft px-3.5 py-2.5 text-[13px] text-danger">
                  <p className="font-semibold">{t('groupHub.web.fixErrors')}</p>
                  {tooMany && <p>{t('groupHub.web.tooManyDomains')}</p>}
                  <ul className="list-disc space-y-0.5 pl-5">
                    {parsed.lineErrors.map((err) => (
                      <li key={`${err.line}:${err.value}`}>
                        {t('groupHub.web.invalidLine', { line: err.line, value: err.value })}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          )}
        </div>
      </Card>
    </div>
  )
}
