import { createContext, createElement, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { fetchNotifications, markNotificationsRead, resolveApiBase, type ApiNotificationGroup, type ApiNotifications } from '../lib/api'
import { sampleNotifications } from '../mock/notifications'
import { useSession } from './AuthSession'

const EVERY = 30_000
const SLOWEST = 300_000

/**
 * The data behind the bell and the home page rows: active groups refreshed every 30 s (up to
 * 5 min while failing, not at all while the tab is hidden), the resolved list only when asked.
 */
function useNotificationData() {
  const { mode } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && base != null
  const [sample] = useState(() => (live ? null : sampleNotifications(Date.now())))
  const [active, setActive] = useState<ApiNotifications | null>(sample?.active ?? null)
  const [resolved, setResolved] = useState<ApiNotifications | null>(sample?.resolved ?? null)
  const [failed, setFailed] = useState(false)
  const [error, setError] = useState<unknown>()
  const [resolvedFailed, setResolvedFailed] = useState(false)
  const refresh = useRef<() => void>(() => {})

  useEffect(() => {
    if (!live || !base) return
    let timer = 0
    let fails = 0
    let request: AbortController | null = null
    let stopped = false
    const load = async () => {
      window.clearTimeout(timer)
      if (stopped || document.hidden) return
      // A reload cancels the request it replaces, so a slow old one cannot undo "read".
      request?.abort()
      const mine = (request = new AbortController())
      const deadline = window.setTimeout(() => mine.abort(), 10_000)
      try {
        const data = await fetchNotifications(base, 'active', mine.signal)
        if (stopped || mine !== request) return
        fails = 0
        setActive(data)
        setFailed(false)
      } catch (e) {
        if (stopped || mine !== request) return
        fails++
        setFailed(true)
        setError(e)
      } finally {
        window.clearTimeout(deadline)
      }
      timer = window.setTimeout(load, Math.min(EVERY * 2 ** fails, SLOWEST))
    }
    refresh.current = () => void load()
    const onVisibility = () => {
      if (document.hidden) window.clearTimeout(timer)
      else void load()
    }
    document.addEventListener('visibilitychange', onVisibility)
    void load()
    return () => {
      stopped = true
      request?.abort()
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [live, base])

  const loadResolved = useCallback(() => {
    if (!live || !base) return
    setResolvedFailed(false)
    fetchNotifications(base, 'resolved', AbortSignal.timeout(10_000)).then(setResolved, () => setResolvedFailed(true))
  }, [live, base])
  const send = useCallback((body: Parameters<typeof markNotificationsRead>[1]) => {
    if (!live || !base) return
    // Either way the next read tells the truth; a failed write simply shows as unread again.
    void markNotificationsRead(base, body).catch(() => {}).finally(() => refresh.current())
  }, [live, base])

  const markRead = useCallback((g: ApiNotificationGroup) => {
    if (!g.unread) return
    setActive((a) => a && { ...a, unread: Math.max(0, a.unread - 1), groups: a.groups.map((x) => (x.key === g.key ? { ...x, unread: false } : x)) })
    send({ groups: [{ key: g.key, up_to: g.latest_at }] })
  }, [send])

  const markAllRead = useCallback(() => {
    if (!active) return
    setActive({ ...active, unread: 0, groups: active.groups.map((x) => ({ ...x, unread: false })) })
    // Up to what is on screen: anything newer stays unread.
    send({ all_up_to: active.generated_at })
  }, [active, send])

  return {
    sample: !live,
    active,
    failed,
    error,
    resolved,
    resolvedFailed,
    reload: () => refresh.current(),
    loadResolved,
    markRead,
    markAllRead,
  }
}

const Ctx = createContext<ReturnType<typeof useNotificationData> | null>(null)

/** One poll for the whole shell, so the bell and the home page never disagree. */
export function NotificationsProvider({ children }: { children: ReactNode }) {
  return createElement(Ctx.Provider, { value: useNotificationData() }, children)
}
export const useNotifications = () => useContext(Ctx)!
