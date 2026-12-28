import { useMemo } from 'react'
import { FileArchive, History } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Card, IconTile } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { useSession } from '../../app/AuthSession'
import { resolveApiBase } from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { PRODUCTS, useReleases } from '../../app/releases'
import { LiveAppsPanel } from './LiveAppsPanel'

const size = (n: number) => (n / 1_000_000).toFixed(1) + ' MB'

export function ReleasesPage() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && admin != null && Boolean(base)
  const store = useReleases()

  if (live) {
    return (
      <div className="pb-10">
        <PageHeader title={t('releases.title')} subtitle={t('releases.subtitle')} />
        <LiveAppsPanel />
      </div>
    )
  }

  return (
    <div className="pb-10">
      <PageHeader title={t('releases.title')} subtitle={t('releases.subtitle')} />
      <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink" role="note">
        {t('releases.localOnly')}
      </div>
      <div className="px-6">
        <Card className="overflow-hidden">
          <div className="card-head"><IconTile size="sm"><History className="size-4" /></IconTile><h2 className="text-[16px] font-semibold">{t('releases.history')}</h2></div>
          <div className="divide-y divide-line">
            {store.releases.map((r) => (
              <div key={r.id} className="flex items-start gap-4 px-5 py-3">
                <span className="flex size-9 shrink-0 items-center justify-center rounded-ctl bg-sunken"><FileArchive className="size-4" /></span>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold">{PRODUCTS[r.product]}</span>
                    <strong className="font-mono text-[14px]">v{r.version}</strong>
                    <Badge tone={r.channel === 'stable' ? 'ok' : 'info'}>{t('releases.' + r.channel)}</Badge>
                    {r.state === 'paused' && <Badge tone="warn">{t('releases.paused')}</Badge>}
                  </div>
                  <p className="text-[12px] text-ink-3">{r.notes || t('releases.noNotes')}</p>
                  <p className="tnum text-[11px] text-ink-3">{fmtDateTime(r.created)} · {size(r.size)} · code {r.code}</p>
                </div>
              </div>
            ))}
          </div>
        </Card>
      </div>
    </div>
  )
}
