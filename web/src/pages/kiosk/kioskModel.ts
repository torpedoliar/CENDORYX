import {
  ArrowLeftRight, Boxes, Calculator, Camera, ClipboardCheck, Clock, Factory, FileText, Folder, Globe, HardHat, Images, MessageSquare, Package, PackageSearch, Printer, ScanBarcode, StickyNote, Wrench,
  type LucideIcon,
} from 'lucide-react'
import type { ApiKioskItem, ApiKioskModelOverride, ApiKioskPrerequisite, KioskCategory } from '../../lib/api'

export type KioskApp = { id: string; name: string; nameId: string; pkg: string; icon: LucideIcon; tone: string }
export type KioskCategoryDef = { id: KioskCategory; name: string; nameId: string; icon: LucideIcon; tone: string }
export type KioskItem = ApiKioskItem
export type KioskTile = {
  key: string
  name: string
  nameId: string
  icon: LucideIcon
  tone: string
  subtitle: string
  isCategory: boolean
}

export const KIOSK_CATEGORIES: KioskCategoryDef[] = [
  { id: 'camera', name: 'Camera', nameId: 'Kamera', icon: Camera, tone: '#455A64' },
  { id: 'gallery', name: 'Gallery', nameId: 'Galeri', icon: Images, tone: '#00796B' },
  { id: 'notes', name: 'Notes', nameId: 'Catatan', icon: StickyNote, tone: '#8A5A00' },
  { id: 'calculator', name: 'Calculator', nameId: 'Kalkulator', icon: Calculator, tone: '#2E7D32' },
  { id: 'clock', name: 'Clock', nameId: 'Jam', icon: Clock, tone: '#37474F' },
  { id: 'browser', name: 'Browser', nameId: 'Peramban', icon: Globe, tone: '#1565C0' },
  { id: 'files', name: 'Files', nameId: 'Berkas', icon: Folder, tone: '#4D5156' },
]

export const categoryById = Object.fromEntries(KIOSK_CATEGORIES.map((c) => [c.id, c])) as Record<KioskCategory, KioskCategoryDef>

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

export function kioskItemKey(item: KioskItem): string {
  return item.type === 'category' ? `cat:${item.category}` : `pkg:${packageIdOf(item.package)}`
}

export function resolveKioskTile(item: KioskItem): KioskTile {
  if (item.type === 'category') {
    const cat = categoryById[item.category]
    return {
      key: kioskItemKey(item),
      name: cat.name,
      nameId: cat.nameId,
      icon: cat.icon,
      tone: cat.tone,
      subtitle: item.category,
      isCategory: true,
    }
  }
  const app = resolveKioskApp(item.package)
  return {
    key: kioskItemKey(item),
    name: app.name,
    nameId: app.nameId,
    icon: app.icon,
    tone: app.tone,
    subtitle: app.pkg,
    isCategory: false,
  }
}

export type Wallpaper = 'paper' | 'graphite' | 'blueprint'
export type KioskConfig = {
  mode: 'multi' | 'single'
  items: KioskItem[]
  modelOverrides: ApiKioskModelOverride[]
  prerequisites: ApiKioskPrerequisite[]
  columns: 2 | 3 | 4
  tile: 'm' | 'l'
  showLogo: boolean
  headerTitle: string
  wallpaper: Wallpaper
  strip: { operator: boolean; battery: boolean; wifi: boolean; clock: boolean; endShift: boolean }
}

export type KioskProfile = { id: string; name: string; groupIds: string[]; version: number; config: KioskConfig }

const pkgItems = (ids: string[]): KioskItem[] => ids.map((id) => ({ type: 'package', package: id }))

export const kioskProfiles: KioskProfile[] = [
  {
    id: 'k-wh', name: 'Warehouse Launcher', groupIds: ['g-wh-ckr', 'g-rcv-ckr', 'g-pick-sby', 'g-ship-sby'], version: 7,
    config: { mode: 'multi', items: pkgItems(['wms', 'putaway', 'cycle', 'transfer', 'print', 'stock', 'safety']), modelOverrides: [], prerequisites: [], columns: 2, tile: 'm', showLogo: true, headerTitle: 'Warehouse', wallpaper: 'paper', strip: { operator: true, battery: true, wifi: true, clock: true, endShift: true } },
  },
  {
    id: 'k-line', name: 'Production Line', groupIds: ['g-l1-ckr', 'g-l3-krw'], version: 4,
    config: { mode: 'single', items: pkgItems(['mes']), modelOverrides: [], prerequisites: [], columns: 2, tile: 'l', showLogo: true, headerTitle: 'Line', wallpaper: 'graphite', strip: { operator: true, battery: true, wifi: true, clock: true, endShift: true } },
  },
  {
    id: 'k-qc', name: 'QC Tablet', groupIds: ['g-qc-krw'], version: 3,
    config: { mode: 'multi', items: [{ type: 'package', package: 'qc' }, { type: 'category', category: 'camera' }, ...pkgItems(['sop', 'chrome', 'safety', 'teams'])], modelOverrides: [], prerequisites: [], columns: 3, tile: 'l', showLogo: true, headerTitle: 'Quality Control', wallpaper: 'blueprint', strip: { operator: false, battery: true, wifi: true, clock: true, endShift: false } },
  },
]
