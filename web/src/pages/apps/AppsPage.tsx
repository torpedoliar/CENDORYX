import { useMemo } from 'react'
import { Link } from '@tanstack/react-router'
import { Package } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { PageHeader } from '../../components/ui2'
import { Badge, Button, Card, MechLabel, IconTile } from '../../components/ui'
import { apps } from '../../mock/data'
import { useSession } from '../../app/AuthSession'
import { GroupsTabs } from '../../app/AppTabs'
import { resolveApiBase } from '../../lib/api'
import { LiveAppsPanel } from '../releases/LiveAppsPanel'

const DEMO_MANAGED = [
  { name: 'Cendoryx Agent', pkg: 'id.cendoryx.agent', assignment: 'All managed Android devices', stable: 'v0.2.1' },
  { name: 'SLI WMS', pkg: 'com.sli.wms', assignment: 'Warehouse Scanners · Picking · Shipping', stable: 'v4.2.0' },
  { name: 'SLI MES', pkg: 'com.sli.mes', assignment: 'Line 1 Packing · Line 3 Assembly', stable: 'v2.9.1' },
]

export function AppsPage() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && admin != null && Boolean(base)

  if (mode === 'api' || live) {
    return (
      <div className="pb-10">
        <PageHeader title={t('appCatalog.title')} subtitle={t('appCatalog.subtitle')} />
        <div className="mb-4"><GroupsTabs /></div>
        {base
          ? <LiveAppsPanel />
          : <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">{t('live.unavailable')}</div>}
      </div>
    )
  }

  return (
    <div className="pb-10">
      <PageHeader title={t('appCatalog.title')} subtitle={t('appCatalog.subtitle')} />
      <div className="mb-4"><GroupsTabs /></div>
      <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink" role="note">
        {t('releases.localOnly')}
      </div>
      <div className="px-6">
        <Card className="overflow-hidden">
          <div className="card-head"><IconTile size="sm"><Package className="size-4" /></IconTile><h2 className="font-semibold">{t('appCatalog.managed')}</h2></div>
          <div className="divide-y divide-line">
            {DEMO_MANAGED.map((item) => (
              <div key={item.pkg} className="grid gap-4 px-5 py-4 xl:grid-cols-[minmax(220px,1fr)_minmax(190px,1fr)_auto] xl:items-center">
                <div className="flex items-center gap-3">
                  <span className="flex size-10 shrink-0 items-center justify-center rounded-ctl bg-sunken"><Package className="size-5" /></span>
                  <div>
                    <div className="font-semibold">{item.name}</div>
                    <div className="font-mono text-[12px] text-ink-3">{item.pkg}</div>
                  </div>
                </div>
                <div>
                  <MechLabel>{t('appCatalog.release')}</MechLabel>
                  <div className="mt-1 flex flex-wrap items-center gap-2">
                    <span className="font-mono">{item.stable}</span>
                    <Badge tone="ok">{t('releases.stable')}</Badge>
                  </div>
                  <p className="mt-1 text-[12px] text-ink-3">{item.assignment}</p>
                </div>
                <Link to="/releases"><Button>{t('appCatalog.history')}</Button></Link>
              </div>
            ))}
          </div>
        </Card>
        <p className="mt-3 text-[13px] text-ink-3">{t('appCatalog.other', { n: apps.length - DEMO_MANAGED.length })}</p>
      </div>
    </div>
  )
}
