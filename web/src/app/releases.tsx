import { createContext, useContext, useMemo, useState, type ReactNode } from 'react'
import { devices } from '../mock/data'

export type Channel = 'stable' | 'pilot'
export type Release = {
  id: string; product: 'agent' | 'wms' | 'mes'; version: string; code: number; notes: string;
  channel: Channel; required: boolean; created: number; size: number; sha256: string | null;
  file: File | null; downloads: number; state: 'published' | 'paused';
}
const seed: Release[] = [
  { id: 'agent-142', product: 'agent', version: '1.4.2', code: 42, notes: 'Improved shift login and offline policy sync.', channel: 'stable', required: false, created: Date.now() - 86400000 * 8, size: 18_400_000, sha256: null, file: null, downloads: 0, state: 'published' },
  { id: 'agent-141', product: 'agent', version: '1.4.1', code: 41, notes: 'Scanner compatibility adjustments.', channel: 'stable', required: false, created: Date.now() - 86400000 * 24, size: 18_100_000, sha256: null, file: null, downloads: 0, state: 'published' },
  { id: 'wms-420', product: 'wms', version: '4.2.0', code: 420, notes: 'Warehouse scanner workflows.', channel: 'stable', required: false, created: Date.now() - 86400000 * 12, size: 48_600_000, sha256: null, file: null, downloads: 0, state: 'published' },
]
export const PRODUCTS = { agent: 'Cendoryx Agent', wms: 'WMS Scanner', mes: 'MES Operator' } as const
export type Rollout = { releaseId: string; target: number; completed: number; failed: number; paused: boolean }
export type AutoUpdate = Record<Release['product'], boolean>
type Store = {
  releases: Release[]; rollout: Rollout | null; autoUpdate: AutoUpdate; setAutoUpdate: (product: Release['product'], enabled: boolean) => void;
  add: (r: Release) => void; toggle: (id: string) => void;
  download: (id: string) => boolean; start: (releaseId: string, target: number) => void;
  advance: () => void; toggleRollout: () => void;
}
const Context = createContext<Store | null>(null)
export function ReleaseProvider({ children }: { children: ReactNode }) {
  const [releases, setReleases] = useState(seed)
  const [rollout, setRollout] = useState<Rollout | null>(null)
  const [autoUpdate, updateAuto] = useState<AutoUpdate>({ agent: true, wms: true, mes: false })
  const value = useMemo<Store>(() => ({
    releases, rollout, autoUpdate, setAutoUpdate: (product, enabled) => updateAuto((prev) => ({...prev, [product]: enabled})),
    add: (r) => setReleases((prev) => [r, ...prev]),
    toggle: (id) => setReleases((prev) => prev.map((r) => r.id === id ? { ...r, state: r.state === 'paused' ? 'published' : 'paused' } : r)),
    download: (id) => {
      const r = releases.find((x) => x.id === id)
      if (!r?.file) return false
      const url = URL.createObjectURL(r.file)
      const a = document.createElement('a'); a.href = url; a.download = r.file.name; document.body.append(a); a.click(); a.remove()
      setTimeout(() => URL.revokeObjectURL(url), 60_000)
      setReleases((prev) => prev.map((x) => x.id === id ? { ...x, downloads: x.downloads + 1 } : x))
      return true
    },
    start: (releaseId, target) => setRollout({ releaseId, target: Math.min(target, devices.length), completed: 0, failed: 0, paused: false }),
    advance: () => setRollout((r) => r && !r.paused ? { ...r, completed: Math.min(r.target, r.completed + Math.max(1, Math.ceil(r.target / 12))) } : r),
    toggleRollout: () => setRollout((r) => r && { ...r, paused: !r.paused }),
  }), [releases, rollout, autoUpdate])
  return <Context.Provider value={value}>{children}</Context.Provider>
}
export function useReleases() { const ctx = useContext(Context); if (!ctx) throw new Error('ReleaseProvider missing'); return ctx }
export function latestAgent(store: Release[]) { return store.find((r) => r.product === 'agent' && r.channel === 'stable' && r.state === 'published') }
