import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'
import { MotionConfig } from 'motion/react'

export type Theme = 'light' | 'dark'
export type Density = 'comfortable' | 'compact'
export type MotionPref = 'full' | 'reduced'

type Prefs = { theme: Theme; density: Density; motion: MotionPref }
type PrefsCtx = Prefs & { set: (patch: Partial<Prefs>) => void }

const KEY = 'cendoryx.prefs'
const DEFAULTS: Prefs = { theme: 'light', density: 'comfortable', motion: 'full' }
const Ctx = createContext<PrefsCtx | null>(null)

function load(): Prefs {
  try {
    return { ...DEFAULTS, ...JSON.parse(localStorage.getItem(KEY) ?? '{}') }
  } catch {
    return DEFAULTS
  }
}

export function PrefsProvider({ children }: { children: ReactNode }) {
  const [prefs, setPrefs] = useState<Prefs>(load)

  useEffect(() => {
    const el = document.documentElement
    el.dataset.theme = prefs.theme
    el.dataset.motion = prefs.motion
    el.dataset.density = prefs.density
    localStorage.setItem(KEY, JSON.stringify(prefs))
  }, [prefs])

  return (
    <Ctx.Provider value={{ ...prefs, set: (patch) => setPrefs((s) => ({ ...s, ...patch })) }}>
      <MotionConfig reducedMotion={prefs.motion === 'reduced' ? 'always' : 'user'}>{children}</MotionConfig>
    </Ctx.Provider>
  )
}

export function usePrefs() {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('usePrefs must be used inside <PrefsProvider>')
  return ctx
}
