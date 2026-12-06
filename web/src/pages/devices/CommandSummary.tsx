import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { fetchCommandSummary, type ApiCommandSummary } from '../../lib/api'
import { useSession } from '../../app/AuthSession'

/** Tenant-wide counts, intentionally scoped/labeled separately from per-device command history. */
export function CommandSummary({ base, refreshKey }: { base: string; refreshKey: number }) {
  const { t } = useTranslation()
  const { mode } = useSession()
  const [summary, setSummary] = useState<ApiCommandSummary | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'
    void fetchCommandSummary(base, { credentials, signal: controller.signal })
      .then(setSummary)
      .catch(() => { if (!controller.signal.aborted) setSummary(null) })
    return () => controller.abort()
  }, [base, mode, refreshKey])

  if (!summary) return null
  return (
    <div className="mx-4 mb-4 sm:mx-6">
      <p className="mb-2 px-1 text-[11px] font-semibold uppercase tracking-wide text-ink-3">{t('commands.summaryScope')}</p>
      <div className="grid grid-cols-4 gap-2 sm:grid-cols-8">
        {(['queued','sent','acknowledged','succeeded','failed','cancelled','expired','total'] as const).map((key) => (
          <div key={key} className="rounded-ctl border border-line bg-surface px-2.5 py-2 text-center">
            <div className="font-display text-[18px] font-semibold tnum">{summary[key]}</div>
            <div className="truncate text-[10px] text-ink-3">{t('commands.summary.' + key)}</div>
          </div>
        ))}
      </div>
    </div>
  )
}
