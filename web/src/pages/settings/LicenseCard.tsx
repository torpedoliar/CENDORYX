import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { KeyRound } from 'lucide-react'
import { Badge, Card, MechLabel } from '../../components/ui'
import { fetchLicense, resolveApiBase, type ApiLicense } from '../../lib/api'
import { useSession } from '../../app/AuthSession'

/**
 * The live license card (roadmap Fase 3, ADR 0008): what the tenant is entitled to and
 * how much of it is used. Shown only for authenticated API sessions; the sample settings
 * form below keeps its clear local-only label. "Unlicensed" is an honest state, not an
 * error — dev and pilot installs run without a license.
 */
export function LicenseCard() {
  const { t } = useTranslation()
  const { mode } = useSession()
  const base = useMemo(resolveApiBase, [])
  const [license, setLicense] = useState<ApiLicense | null>(null)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    if (!base || mode !== 'api') return
    const c = new AbortController()
    fetchLicense(base, { credentials: 'include', signal: c.signal })
      .then((v) => { if (!c.signal.aborted) setLicense(v) })
      .catch(() => { if (!c.signal.aborted) setFailed(true) })
    return () => c.abort()
  }, [base, mode])

  if (!base || mode !== 'api' || failed) return null
  const tone = license?.state === 'valid' ? 'ok' : license?.state === 'grace' ? 'warn' : 'neutral'
  return (
    <div className="mx-auto max-w-[1180px] px-6 pt-5">
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
          <KeyRound className="size-4 text-ink-2" />
          <MechLabel>{t('settings.license.title')}</MechLabel>
          {license && <Badge tone={tone}>{t('settings.license.state.' + license.state, { defaultValue: license.state })}</Badge>}
        </div>
        {!license
          ? <p className="px-5 py-3 text-[13px] text-ink-3">{t('settings.license.unavailable')}</p>
          : <div className="grid gap-x-6 gap-y-2 px-5 py-3 text-[13px] sm:grid-cols-2 lg:grid-cols-3">
              <span>{t('settings.license.seats')}: <span className="font-mono">{license.devices_used}/{license.seats ?? '—'}</span></span>
              <span>{t('settings.license.edition')}: <span className="font-mono">{license.edition ?? t('settings.license.none')}</span></span>
              <span>{t('settings.license.term')}: <span className="font-mono">{license.term ?? t('settings.license.none')}</span></span>
              {license.expires_at && <span>{t('settings.license.expires')}: <span className="font-mono">{license.expires_at.slice(0, 10)}</span></span>}
              {license.maintenance_until && <span>{t('settings.license.maintenance')}: <span className="font-mono">{license.maintenance_until.slice(0, 10)}</span></span>}
            </div>}
      </Card>
    </div>
  )
}
