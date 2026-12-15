import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from '@tanstack/react-router'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { fetchGroups, fetchPolicies, fetchPolicyDetail, resolveApiBase } from '../../lib/api'
import { useSession } from '../../app/AuthSession'

type LiveRule = { domain: string; mode: 'blocklist' | 'allowlist'; policy: string; group: string }

/**
 * The live half of screen §12 #7: which published policies carry a `web_filter` rule and
 * what they tell the agent's DNS VPN to block or allow. Authoring stays in the policy
 * editor; this panel only mirrors what devices actually receive. Demo mode fetches
 * nothing and the sample tables below keep their own labelled data.
 */
export function LiveWebFilterPanel() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const signedIn = mode === 'api' && admin != null
  const [rules, setRules] = useState<LiveRule[] | null>(null)
  const [failure, setFailure] = useState(false)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    setBusy(true)
    setFailure(false)
    try {
      const { policies } = await fetchPolicies(base, { signal, credentials: 'include' })
      // Rules live on versions, so every policy needs its detail; a policy that fails to
      // expand is skipped rather than failing the whole panel.
      const details = await Promise.all(
        policies.map((p) => fetchPolicyDetail(base, p.id, { signal, credentials: 'include' }).catch(() => null)),
      )
      const groups = await fetchGroups(base, signal, 'include')
      const groupName = new Map(groups.groups.map((g) => [g.id, g.name]))
      const out: LiveRule[] = []
      for (const d of details) {
        if (!d || signal?.aborted) continue
        const published = d.versions.find((v) => v.state === 'published')
          ?? (d.published_version != null ? d.versions.find((v) => v.version_number === d.published_version) : undefined)
        const wf = published?.rules?.web_filter as { mode?: unknown; domains?: unknown } | undefined
        if (!wf || typeof wf !== 'object') continue
        if (wf.mode !== 'blocklist' && wf.mode !== 'allowlist') continue
        if (!Array.isArray(wf.domains)) continue
        for (const domain of wf.domains) {
          if (typeof domain === 'string' && domain) {
            out.push({ domain, mode: wf.mode, policy: d.name, group: groupName.get(d.group_id) ?? d.group_id })
          }
        }
      }
      if (!signal?.aborted) setRules(out)
    } catch {
      if (!signal?.aborted) setFailure(true)
    } finally {
      if (!signal?.aborted) setBusy(false)
    }
  }, [base])

  useEffect(() => {
    if (!base || !signedIn) return
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load, base, signedIn])

  if (!base || !signedIn) return null

  const blocked = rules?.filter((r) => r.mode === 'blocklist').length ?? 0
  const allowed = rules?.filter((r) => r.mode === 'allowlist').length ?? 0
  const policies = new Set(rules?.map((r) => r.policy)).size

  return (
    <div className="px-6 pt-5">
      <Card className="p-5">
        <div className="flex flex-wrap items-center gap-2">
          <MechLabel>{t('webFilter.live.title')}</MechLabel>
          <Badge tone="ok">{t('shell.live')}</Badge>
          <span className="text-[12px] text-ink-3">{t('webFilter.live.hint')}</span>
          <Button size="sm" className="ml-auto" onClick={() => void load()} disabled={busy}>{t('live.reload')}</Button>
        </div>
        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{t('webFilter.live.error')}</p>}
        {!failure && rules == null && <p className="mt-3 text-[13px] text-ink-3">{t('webFilter.live.loading')}</p>}
        {!failure && rules != null &&
          <>
            <div className="mt-4 grid grid-cols-3 gap-3">
              <div className="rounded-lg border border-line bg-sunken px-4 py-3">
                <div className="label-mech">{t('webFilter.kpi.blocked')}</div>
                <div className="mt-1 font-display text-[24px] leading-none font-semibold tnum">{blocked}</div>
              </div>
              <div className="rounded-lg border border-line bg-sunken px-4 py-3">
                <div className="label-mech">{t('webFilter.kpi.allowed')}</div>
                <div className="mt-1 font-display text-[24px] leading-none font-semibold tnum">{allowed}</div>
              </div>
              <div className="rounded-lg border border-line bg-sunken px-4 py-3">
                <div className="label-mech">{t('webFilter.live.policies')}</div>
                <div className="mt-1 font-display text-[24px] leading-none font-semibold tnum">{policies}</div>
              </div>
            </div>
            {rules.length === 0
              ? <p className="mt-4 text-[13px] text-ink-3">
                  {t('webFilter.live.empty')}{' '}
                  <Link to="/groups" className="underline" data-testid="webfilter-empty-cta">{t('webFilter.live.emptyCta')}</Link>
                </p>
              : <div className="mt-4 overflow-x-auto">
                  <table className="w-full text-[13px]">
                    <thead>
                      <tr className="border-b border-line text-left">
                        <th className="py-2 pr-3 font-medium text-ink-2">{t('webFilter.col.domain')}</th>
                        <th className="py-2 pr-3 font-medium text-ink-2">{t('webFilter.live.colAction')}</th>
                        <th className="py-2 pr-3 font-medium text-ink-2">{t('webFilter.col.scope')}</th>
                        <th className="py-2 font-medium text-ink-2">{t('webFilter.live.colPolicy')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {rules.map((r) => (
                        <tr key={r.policy + '\u0000' + r.domain} className="border-b border-line/60 last:border-0">
                          <td className="py-2 pr-3 font-mono text-[12.5px]">{r.domain}</td>
                          <td className="py-2 pr-3">
                            <Badge tone={r.mode === 'blocklist' ? 'danger' : 'ok'}>
                              {r.mode === 'blocklist' ? t('webFilter.blockedOn') : t('webFilter.blockedOff')}
                            </Badge>
                          </td>
                          <td className="py-2 pr-3 text-ink-2">{r.group}</td>
                          <td className="py-2 text-ink-3">{r.policy}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>}
          </>}
      </Card>
    </div>
  )
}
