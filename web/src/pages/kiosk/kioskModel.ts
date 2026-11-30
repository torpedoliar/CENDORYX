import {
  ArrowLeftRight, Boxes, Calculator, Camera, ClipboardCheck, Factory, FileText, Globe, HardHat, MessageSquare, Package, PackageSearch, Printer, ScanBarcode, Wrench,
  type LucideIcon,
} from 'lucide-react'

export type KioskApp = { id: string; name: string; nameId: string; pkg: string; icon: LucideIcon; tone: string }

/** Approved apps in the tenant's App Catalog that can be placed on a kiosk. */
export const catalog: KioskApp[] = [
  { id: 'wms', name: 'WMS Scanner', nameId: 'WMS Scanner', pkg: 'com.sli.wms', icon: ScanBarcode, tone: '#1F2328' },
  { id: 'putaway', name: 'Put-away', nameId: 'Penyimpanan', pkg: 'com.sli.wms.putaway', icon: PackageSearch, tone: '#1565C0' },
  { id: 'cycle', name: 'Cycle Count', nameId: 'Stock Opname', pkg: 'com.sli.wms.count', icon: Calculator, tone: '#2E7D32' },
  { id: 'transfer', name: 'Transfer', nameId: 'Transfer Stok', pkg: 'com.sli.wms.transfer', icon: ArrowLeftRight, tone: '#6A4C93' },
  { id: 'print', name: 'Label Print', nameId: 'Cetak Label', pkg: 'com.sli.print', icon: Printer, tone: '#8A5A00' },
  { id: 'mes', name: 'MES Operator', nameId: 'MES Operator', pkg: 'com.sli.mes', icon: Factory, tone: '#C62828' },
  { id: 'qc', name: 'QC Inspect', nameId: 'Inspeksi QC', pkg: 'com.sli.qc', icon: ClipboardCheck, tone: '#00796B' },
  { id: 'maint', name: 'Maintenance', nameId: 'Perawatan', pkg: 'com.sli.cmms', icon: Wrench, tone: '#4D5156' },
  { id: 'safety', name: 'Safety Report', nameId: 'Lapor K3', pkg: 'com.sli.k3', icon: HardHat, tone: '#E0A800' },
  { id: 'sop', name: 'SOP Viewer', nameId: 'Lihat SOP', pkg: 'com.sli.sop', icon: FileText, tone: '#37474F' },
  { id: 'camera', name: 'Camera', nameId: 'Kamera', pkg: 'com.android.camera2', icon: Camera, tone: '#455A64' },
  { id: 'chrome', name: 'Chrome', nameId: 'Chrome', pkg: 'com.android.chrome', icon: Globe, tone: '#1565C0' },
  { id: 'teams', name: 'Teams', nameId: 'Teams', pkg: 'com.microsoft.teams', icon: MessageSquare, tone: '#5059C9' },
  { id: 'stock', name: 'Stock Lookup', nameId: 'Cek Stok', pkg: 'com.sli.wms.lookup', icon: Boxes, tone: '#1F2328' },
]
export const appById = Object.fromEntries(catalog.map((a) => [a.id, a])) as Record<string, KioskApp>
const appByPkg = Object.fromEntries(catalog.map((a) => [a.pkg, a])) as Record<string, KioskApp>

/** Resolves either a demo catalog id ('wms') or a live Android package ID ('com.android.chrome'). */
export function resolveKioskApp(idOrPkg: string): KioskApp {
  const byId = appById[idOrPkg]
  if (byId) return byId
  const byPkg = appByPkg[idOrPkg]
  if (byPkg) return byPkg
  const short = idOrPkg.split('.').slice(-1)[0] || idOrPkg
  return { id: idOrPkg, name: short, nameId: short, pkg: idOrPkg, icon: Package, tone: '#37474F' }
}

export function packageIdOf(idOrPkg: string): string {
  return appById[idOrPkg]?.pkg ?? idOrPkg
}

export type Wallpaper = 'paper' | 'graphite' | 'blueprint'
export type KioskConfig = {
  mode: 'multi' | 'single'
  apps: string[]
  columns: 2 | 3 | 4
  tile: 'm' | 'l'
  showLogo: boolean
  headerTitle: string
  wallpaper: Wallpaper
  strip: { operator: boolean; battery: boolean; wifi: boolean; clock: boolean; endShift: boolean }
}

export type KioskProfile = { id: string; name: string; groupIds: string[]; version: number; config: KioskConfig }

export const kioskProfiles: KioskProfile[] = [
  {
    id: 'k-wh', name: 'Warehouse Launcher', groupIds: ['g-wh-ckr', 'g-rcv-ckr', 'g-pick-sby', 'g-ship-sby'], version: 7,
    config: { mode: 'multi', apps: ['wms', 'putaway', 'cycle', 'transfer', 'print', 'stock', 'safety'], columns: 2, tile: 'm', showLogo: true, headerTitle: 'Warehouse', wallpaper: 'paper', strip: { operator: true, battery: true, wifi: true, clock: true, endShift: true } },
  },
  {
    id: 'k-line', name: 'Production Line', groupIds: ['g-l1-ckr', 'g-l3-krw'], version: 4,
    config: { mode: 'single', apps: ['mes', 'safety'], columns: 2, tile: 'l', showLogo: true, headerTitle: 'Line', wallpaper: 'graphite', strip: { operator: true, battery: true, wifi: true, clock: true, endShift: true } },
  },
  {
    id: 'k-qc', name: 'QC Tablet', groupIds: ['g-qc-krw'], version: 3,
    config: { mode: 'multi', apps: ['qc', 'camera', 'sop', 'chrome', 'safety', 'teams'], columns: 3, tile: 'l', showLogo: true, headerTitle: 'Quality Control', wallpaper: 'blueprint', strip: { operator: false, battery: true, wifi: true, clock: true, endShift: false } },
  },
]

