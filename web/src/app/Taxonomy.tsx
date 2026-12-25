import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { fetchGroups, fetchLicense, fetchSites, fetchTenant, resolveApiBase, shortId, type ApiGroup, type ApiSite, type ApiTenant } from '../lib/api'
import { useSession } from './AuthSession'

/**
 * Names behind the opaque ids the device endpoints return. Absent in demo mode (the
 * sample data already carries names) and until the first load finishes, in which case
 * every lookup falls back to the short id — the id is the truth, the name is decoration.
 *
 * Only the first page is read (100 rows). A larger tenant keeps short ids for the rows
 * beyond it instead of firing more requests than the screen needs.
 */
type Taxonomy = {
  tenant: ApiTenant | null
  sites: ApiSite[]
  groups: ApiGroup[]
  /** Features the license edition leaves out (GET /v1/license locked_features). */
  locked: string[]
  /** License state behind `locked`; empty until the license is read. */
  licenseState: string
  siteName: (id: string) => string
  groupName: (id: string) => string
  /** Re-read the names after a site or group was created, renamed or deleted. */
  reload: () => void
}

const fallback: Taxonomy = {
  tenant: null,
  sites: [],
  groups: [],
  locked: [],
  licenseState: '',
  siteName: (id) => shortId(id),
  groupName: (id) => shortId(id),
  reload: () => {},
}

const Ctx = createContext<Taxonomy>(fallback)

export function TaxonomyProvider({ children }: { children: ReactNode }) {
  const { mode } = useSession()
  const base = useMemo(resolveApiBase, [])
  const [names, setNames] = useState<{ tenant: ApiTenant | null; sites: ApiSite[]; groups: ApiGroup[] }>({
    tenant: null, sites: [], groups: [],
  })
  const [version, setVersion] = useState(0)
  const [license, setLicense] = useState<{ locked: string[]; licenseState: string }>({ locked: [], licenseState: '' })

  useEffect(() => {
    if (mode !== 'api' || !base) return
    const controller = new AbortController()
    // The server enforces the edition; without an answer the screens simply stay unlocked.
    fetchLicense(base, { signal: controller.signal, credentials: 'include' })
      .then((l) => setLicense({ locked: l.locked_features ?? [], licenseState: l.state }))
      .catch(() => {})
    return () => controller.abort()
  }, [mode, base, version])

  useEffect(() => {
    if (mode !== 'api' || !base) return
    let cancelled = false
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    Promise.all([fetchTenant(base, controller.signal), fetchSites(base, controller.signal), fetchGroups(base, controller.signal)])
      .then(([tenant, sites, groups]) => {
        if (!cancelled) setNames({ tenant, sites: sites.sites, groups: groups.groups })
      })
      .catch(() => {
        // Names are decoration: keep the short-id fallback rather than failing the screen.
      })
      .finally(() => clearTimeout(timer))
    return () => { cancelled = true; clearTimeout(timer); controller.abort() }
  }, [mode, base, version])

  const value = useMemo<Taxonomy>(() => {
    const siteById = new Map(names.sites.map((s) => [s.id, s.name]))
    const groupById = new Map(names.groups.map((g) => [g.id, g.name]))
    return {
      ...names,
      ...license,
      siteName: (id) => siteById.get(id) ?? shortId(id),
      groupName: (id) => groupById.get(id) ?? shortId(id),
      reload: () => setVersion((v) => v + 1),
    }
  }, [names, license])

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useTaxonomy() {
  return useContext(Ctx)
}
