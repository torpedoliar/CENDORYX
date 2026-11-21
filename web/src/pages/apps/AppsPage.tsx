import { Link } from '@tanstack/react-router'
import { Download, Package, UploadCloud } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { PageHeader } from '../../components/ui2'
import { Button, Card, Badge, MechLabel } from '../../components/ui'
import { apps } from '../../mock/data'
import { PRODUCTS, useReleases, type Release } from '../../app/releases'
import { LiveAppsPanel } from '../releases/LiveAppsPanel'

const managed: { product: Release['product']; pkg: string; assignment: string }[] = [
  { product: 'agent', pkg: 'io.cendoryx.agent', assignment: 'All managed Android devices' },
  { product: 'wms', pkg: 'com.sli.wms', assignment: 'Warehouse Scanners · Picking · Shipping' },
  { product: 'mes', pkg: 'com.sli.mes', assignment: 'Line 1 Packing · Line 3 Assembly' },
]
export function AppsPage() {
  const { t } = useTranslation()
  const store = useReleases()
  return <div className="pb-10"><PageHeader title={t('appCatalog.title')} subtitle={t('appCatalog.subtitle')} actions={<Link to="/releases"><Button variant="primary"><UploadCloud className="size-4" />{t('appCatalog.upload')}</Button></Link>} />
    {/* The real catalog (API mode only; renders nothing in demo). The card below is sample data. */}
    <LiveAppsPanel />
    <div className="px-6"><Card className="overflow-hidden"><div className="border-b border-line px-5 py-3"><h2 className="font-semibold">{t('appCatalog.managed')}</h2></div>
      <div className="divide-y divide-line">{managed.map((item) => {
        const releases = store.releases.filter((r) => r.product === item.product && r.state === 'published')
        const stable = releases.find((r) => r.channel === 'stable')
        const pilot = releases.find((r) => r.channel === 'pilot')
        return <div key={item.product} className="grid gap-4 px-5 py-4 xl:grid-cols-[minmax(220px,1fr)_minmax(190px,1fr)_minmax(230px,1.1fr)_auto] xl:items-center">
          <div className="flex items-center gap-3"><span className="flex size-10 shrink-0 items-center justify-center rounded-ctl bg-sunken"><Package className="size-5" /></span><div><div className="font-semibold">{PRODUCTS[item.product]}</div><div className="font-mono text-[12px] text-ink-3">{item.pkg}</div></div></div>
          <div><MechLabel>{t('appCatalog.release')}</MechLabel><div className="mt-1 flex flex-wrap items-center gap-2">{stable ? <><span className="font-mono">v{stable.version}</span><Badge tone="ok">{t('releases.stable')}</Badge></> : <span className="text-[13px] text-ink-3">{t('appCatalog.noStable')}</span>}{pilot && <Badge tone="info">{t('releases.pilot')} v{pilot.version}</Badge>}</div><p className="mt-1 text-[12px] text-ink-3">{item.assignment}</p></div>
          <div><label className="flex items-center gap-2 text-[14px] font-medium"><input type="checkbox" checked={store.autoUpdate[item.product]} onChange={(e) => store.setAutoUpdate(item.product,e.target.checked)} />{t('appCatalog.auto')}</label><p className="mt-1 text-[12px] text-ink-3">{t('appCatalog.autoHint')}</p></div>
          <div className="flex gap-2"><Button disabled={!stable?.file} onClick={() => stable && store.download(stable.id)}><Download className="size-4" />{t('appCatalog.download')}</Button><Link to="/releases"><Button>{t('appCatalog.history')}</Button></Link></div>
          {!stable?.file && <div className="text-[12px] text-safety-ink xl:col-span-4">{t('releases.sampleUnavailable')}</div>}
        </div>
      })}</div></Card><p className="mt-3 text-[13px] text-ink-3">{t('appCatalog.other', { n: apps.length - managed.length })}</p><p className="mt-1 text-[12px] text-safety-ink">{t('releases.localOnly')}</p></div>
  </div>
}
