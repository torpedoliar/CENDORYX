import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ApiError, approveUpdate, cancelUpdateApproval, deleteOldBackups, dropUpdateBundle, fetchInstanceUpdates,
  fetchOldBackups, fetchUpdateChecks, stageUpdateBundle,
  type ApiInstanceUpdatesResponse, type ApiOldBackups, type ApiStagedBundle, type ApiUpdateApproval, type ApiUpdateCheck,
} from '../../../lib/api'
import { updatePhase, type UpdatePhase } from '../../../lib/notifications'
import { diskPlace, type DiskPlace } from './shared'

/** What the admin is doing inside the panel; null lets the server's state decide. */
export type GuideLocal =
  | { k: 'upload' }
  | { k: 'verifying'; file: File }
  | { k: 'staged'; file: File; bundle: ApiStagedBundle }
  | { k: 'rejected'; file: File; code: string; place?: DiskPlace }
  | { k: 'check'; source: 'server' | 'file'; version: string; release_id?: string; bundle_sha256?: string; staged?: ApiStagedBundle; file?: File; from: 'new' | 'staged' }
  | { k: 'time'; source: 'server' | 'file'; version: string; release_id?: string; bundle_sha256?: string; changed?: boolean }
  | { k: 'run'; to: string }

export type WaitingState = { since: number; step: string; to: string }

export type ApproveResult = { ok: true; approval: ApiUpdateApproval } | { ok: false; kind: 'conflict'; status: string; approval?: ApiUpdateApproval; items?: ApiUpdateCheck[] } | { ok: false; kind: 'error'; error: unknown }

/** Back from the check: a file that came from the staged upload returns to that upload, the rest to the offer. */
export function backFromCheckTarget(l: GuideLocal | null): Extract<GuideLocal, { k: 'staged' }> | null {
  return l?.k === 'check' && l.from === 'staged' && l.staged && l.file ? { k: 'staged', file: l.file, bundle: l.staged } : null
}

/** Where "Periksa lagi" on a not_started result goes: the offered version's checks, or the file picker again
 * when the failed run came from an upload (the server hides the staged hash) or there is no offer. It only
 * opens a screen; nothing is approved or started. */
export function recheckFromNotStarted(
  data: Pick<ApiInstanceUpdatesResponse, 'offer' | 'history'> | null | undefined,
  result: { run_id: string } | null | undefined,
): { k: 'check'; version: string; release_id?: string } | { k: 'upload' } | null {
  if (!data || !result) return null
  const last = (data.history || []).find((r) => r.id === result.run_id)
  if (last?.trigger === 'upload' || !data.offer) return { k: 'upload' }
  return { k: 'check', version: data.offer.version, release_id: data.offer.release_id }
}

const isDown = (e: unknown): boolean => {
  if (e instanceof ApiError) return e.status === 0 || e.status === 502 || e.status === 503 || e.status === 504
  // Network failure or a timeout (AbortError) while the server restarts.
  return e instanceof TypeError || (e instanceof DOMException && e.name === 'AbortError')
}

function serverKey(u: ApiInstanceUpdatesResponse | null, dismissedRun: string | null): string {
  if (!u) return 'loading'
  const p = updatePhase(u)
  if (p.k === 'result') return p.result.run_id === dismissedRun ? 'new' : 'result'
  return p.k
}

/** Where the panel stands right now, as one of the contract's states. */
export type GuideView = UpdatePhase | { k: 'run' } | { k: 'waiting' } | { k: 'loading' }

export function useUpdateGuide(base: string) {
  const [data, setData] = useState<ApiInstanceUpdatesResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<unknown>(null)
  const [local, setLocal] = useState<GuideLocal | null>(null)
  const [dismissedRun, setDismissedRun] = useState<string | null>(null)
  const [waiting, setWaiting] = useState<WaitingState | null>(null)
  const [checks, setChecks] = useState<ApiUpdateCheck[] | null>(null)
  const [checksLoading, setChecksLoading] = useState(false)
  const [checksError, setChecksError] = useState<unknown>(null)
  const [fixed, setFixed] = useState<Record<string, boolean>>({})
  const [notice, setNotice] = useState('')
  const [resultSeen, setResultSeen] = useState(false)

  const dataRef = useRef(data); dataRef.current = data
  const localRef = useRef(local); localRef.current = local
  const waitingRef = useRef(waiting); waitingRef.current = waiting
  const dismissedRef = useRef(dismissedRun); dismissedRef.current = dismissedRun
  const checksAbort = useRef<AbortController | null>(null)
  const pollAbort = useRef(new AbortController())
  const stageToken = useRef(0)
  const uploadAbort = useRef<AbortController | null>(null)
  const fixedRef = useRef(fixed); fixedRef.current = fixed

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      const res = await fetchInstanceUpdates(base, { credentials: 'include' })
      setData(res)
    } catch (e) {
      setLoadError(e)
    } finally {
      setLoading(false)
    }
  }, [base])

  useEffect(() => {
    setData(null); setLocal(null); setWaiting(null); setDismissedRun(null); setLoading(true)
    void load()
  }, [load])

  // A server that went away mid-run: remember the last step and keep asking every 3 s.
  const enterWaiting = useCallback(() => {
    const d = dataRef.current
    const l = localRef.current
    const to = d?.run?.to_version || d?.approval?.version || (l && l.k === 'run' ? l.to : '')
    const step = d?.run?.step || (d?.approval?.status === 'starting' ? 'verify' : d?.approval?.status === 'started' ? 'install' : 'verify')
    setWaiting({ since: Date.now(), step, to })
  }, [])

  const poll = useCallback(async () => {
    try {
      const res = await fetchInstanceUpdates(base, { credentials: 'include', signal: pollAbort.current.signal })
      const wasWaiting = waitingRef.current != null
      // A run is under way on screen: the local 'run' view, the server's run, or the waiting page.
      const wasRun = localRef.current?.k === 'run' || waitingRef.current != null || serverKey(dataRef.current, dismissedRef.current) === 'run'
      // 'started' stays on the approval record after the updater ends; only a run or 'starting' means work is under way.
      const active = Boolean(res.run || res.approval?.status === 'starting')
      // Contract 1.5: after success the old web files are gone, so the page is reloaded in full.
      const succeeded = res.last_result?.kind === 'ok'
      if (wasWaiting && active) {
        // The server answered again while the updater is still at work: back to the run view.
        setWaiting(null); setData(res); setLocal(null)
        return
      }
      if (wasRun && !active && succeeded) { window.location.reload(); return }
      if (wasRun && !active) {
        setWaiting(null); setData(res); setLoadError(null); setLocal(null)
        return
      }
      setData(res)
      setLoadError(null)
    } catch (e) {
      if (waitingRef.current) return
      const l = localRef.current
      const d = dataRef.current
      const running = l?.k === 'run' || serverKey(d, dismissedRef.current) === 'run'
      if (running && isDown(e)) enterWaiting()
    }
  }, [base, enterWaiting])

  const processing = Boolean(data?.approval && data.approval.status === 'starting')
  const viewKey: GuideView['k'] = waiting ? 'waiting' : processing ? 'run' : local ? local.k : (serverKey(data, dismissedRun) as GuideView['k'])

  useEffect(() => {
    if (!base) return
    const ms = waiting ? 3000 : viewKey === 'run' ? 3000 : viewKey === 'scheduled' || (viewKey === 'result' && !resultSeen) ? 5000 : 0
    if (!ms) return
    const id = window.setInterval(() => { if (!document.hidden) void poll() }, ms)
    return () => window.clearInterval(id)
  }, [base, viewKey, waiting, poll, resultSeen])

  // Leaving the panel stops every read and upload still in flight (a fresh controller for a remount).
  useEffect(() => {
    pollAbort.current = new AbortController()
    return () => {
      checksAbort.current?.abort()
      pollAbort.current.abort()
      uploadAbort.current?.abort()
      uploadAbort.current = null
    }
  }, [])

  // One read after the result shows keeps the report status fresh; then the screen is still.
  useEffect(() => {
    if (viewKey !== 'result') { setResultSeen(false); return }
    if (resultSeen) return
    const id = window.setTimeout(() => setResultSeen(true), 6000)
    return () => window.clearTimeout(id)
  }, [viewKey, resultSeen])

  // Keep the step on screen fresh while the updater moves.
  const step = data?.run?.step || (data?.approval?.status === 'starting' ? 'verify' : data?.approval?.status === 'started' ? 'install' : waiting?.step || 'verify')
  const toVersion = data?.run?.to_version || data?.approval?.version || waiting?.to || (local?.k === 'run' ? local.to : '')
  const runInfo = viewKey === 'run' ? { to: toVersion, step, startedAt: data?.run?.started_at || data?.approval?.start_at } : null

  const runChecks = useCallback(async (source: 'server' | 'file') => {
    checksAbort.current?.abort()
    const ac = new AbortController()
    checksAbort.current = ac
    setChecks(null); setChecksError(null); setChecksLoading(true)
    setFixed({})
    try {
      const res = await fetchUpdateChecks(base, source, { signal: ac.signal, credentials: 'include' })
      if (!ac.signal.aborted) setChecks(res.items)
    } catch (e) {
      if (!ac.signal.aborted) setChecksError(e)
    } finally {
      if (!ac.signal.aborted) setChecksLoading(false)
    }
  }, [base])

  const goCheck = useCallback((source: 'server' | 'file', target: { version: string; release_id?: string; bundle_sha256?: string; staged?: ApiStagedBundle; file?: File; from: 'new' | 'staged' }) => {
    setNotice('')
    setLocal({ k: 'check', source, ...target })
    void runChecks(source)
  }, [runChecks])

  const recheck = useCallback(() => {
    const l = localRef.current
    if (l?.k === 'check') void runChecks(l.source)
  }, [runChecks])

  const markFixed = useCallback((id: string) => { setFixed((f) => ({ ...f, [id]: true })) }, [])

  const approve = useCallback(async (when: 'now' | 'window', target: { version: string; release_id?: string; bundle_sha256?: string }): Promise<ApproveResult> => {
    setNotice('')
    try {
      const res = await approveUpdate(base, {
        version: target.version, release_id: target.release_id, bundle_sha256: target.bundle_sha256, when, accept: true,
      }, 'include')
      setData((d) => (d ? { ...d, approval: res.approval } : d))
      if (when === 'now') setLocal({ k: 'run', to: target.version })
      else setLocal(null)
      return { ok: true, approval: res.approval }
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        const body = (e.data ?? {}) as { status?: string; approval?: ApiUpdateApproval; items?: ApiUpdateCheck[] }
        const status = String(body.status || e.code || '')
        if (status === 'already_approved' && body.approval) {
          setData((d) => (d ? { ...d, approval: body.approval! } : d))
          setLocal(null)
        }
        if (status === 'checks_failed' && body.items) {
          setChecks(body.items)
          setChecksLoading(false)
        }
        if (status === 'version_changed' || status === 'update_running') {
          setLocal(null)
          void load()
        }
        return { ok: false, kind: 'conflict', status, approval: body.approval, items: body.items }
      }
      return { ok: false, kind: 'error', error: e }
    }
  }, [base, load])

  const cancel = useCallback(async (): Promise<{ ok: boolean; status?: string; error?: unknown }> => {
    try {
      await cancelUpdateApproval(base, 'include')
      // A cancelled approval says nothing about the future; the next GET confirms.
      const next = await fetchInstanceUpdates(base, { credentials: 'include' })
      setData(next)
      // The schedule view is gone by now (the server says 'new'): the panel tells the admin.
      setNotice('cancelled')
      return { ok: true }
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        const body = (e.data ?? {}) as { status?: string }
        void load()
        return { ok: false, status: String(body.status || 'already_started') }
      }
      return { ok: false, error: e }
    }
  }, [base, load])

  const changeTime = useCallback(async () => {
    const d = dataRef.current
    const a = d?.approval
    if (!a) return
    const r = await cancel()
    if (!r.ok) return
    setNotice('')
    setLocal(null)
    if (a.source === 'file') {
      // The staged file hash is not repeated by the server; the file must be chosen again.
      setLocal({ k: 'upload' })
      return
    }
    const relId = (d?.offer && d.offer.version === a.version ? d.offer.release_id : d?.releases?.find((r) => r.version === a.version)?.id) || ''
    if (!relId) { void load(); return }
    setLocal({ k: 'time', source: 'server', version: a.version, release_id: relId, changed: true })
  }, [cancel, load])

  const goTime = useCallback((target: { source: 'server' | 'file'; version: string; release_id?: string; bundle_sha256?: string }) => {
    setNotice('')
    setLocal({ k: 'time', ...target })
  }, [])

  const goOffer = useCallback(() => { setNotice(''); setLocal(null) }, [])
  // Back from the check: a file that came from the staged upload returns to that upload.
  const goBackCheck = useCallback(() => { setNotice(''); setLocal(backFromCheckTarget(localRef.current)) }, [])
  const goUpload = useCallback(() => { setNotice(''); setLocal({ k: 'upload' }) }, [])

  const startUpload = useCallback(async (file: File) => {
    const token = ++stageToken.current
    uploadAbort.current?.abort()
    const ac = new AbortController()
    uploadAbort.current = ac
    setNotice('')
    setLocal({ k: 'verifying', file })
    try {
      const bundle = await stageUpdateBundle(base, file, 'include', ac.signal)
      if (stageToken.current !== token) return
      setLocal({ k: 'staged', file, bundle })
    } catch (e) {
      if (stageToken.current !== token || ac.signal.aborted) return
      if (e instanceof ApiError && e.status === 409) {
        const body = (e.data ?? {}) as { status?: string; approval?: ApiUpdateApproval }
        if (body.status === 'already_approved' && body.approval) {
          setData((d) => (d ? { ...d, approval: body.approval! } : d))
          setLocal(null)
          return
        }
        if (body.status === 'update_running' || body.status === 'upload_running') {
          setLocal({ k: 'upload' })
          setNotice(body.status === 'upload_running' ? 'upload_running' : 'update_running')
          return
        }
      }
      const code = e instanceof ApiError && e.code ? e.code : 'other'
      const place = code === 'disk_low' ? diskPlace((e as ApiError).data?.folder) ?? undefined : undefined
      setLocal({ k: 'rejected', file, code, place })
    }
  }, [base])

  // Cancel really stops the upload: the request is aborted and the server drops what it received.
  const cancelUpload = useCallback(() => {
    stageToken.current++
    uploadAbort.current?.abort()
    uploadAbort.current = null
    void dropUpdateBundle(base, 'include').catch(() => {})
    setLocal({ k: 'upload' })
  }, [base])

  const chooseOther = useCallback(() => {
    uploadAbort.current?.abort()
    uploadAbort.current = null
    void dropUpdateBundle(base, 'include').catch(() => {})
    setLocal({ k: 'upload' })
  }, [base])

  const dismissResult = useCallback(() => {
    const id = dataRef.current?.last_result?.run_id
    if (id) setDismissedRun(id)
    setLocal(null)
  }, [])

  // "Periksa lagi" on a not_started result: opens the checks or the file picker; Back returns to the result.
  const recheckFromResult = useCallback(() => {
    const d = dataRef.current
    const t = recheckFromNotStarted(d, d?.last_result)
    if (!t) return
    if (t.k === 'upload') { setNotice(''); setLocal({ k: 'upload' }); return }
    goCheck('server', { version: t.version, release_id: t.release_id, from: 'new' })
  }, [goCheck])

  const fetchOld = useCallback(async (): Promise<ApiOldBackups> => fetchOldBackups(base, { credentials: 'include' }), [base])
  const deleteOld = useCallback(async (names: string[]) => {
    await deleteOldBackups(base, names, 'include')
    const l = localRef.current
    if (l?.k === 'check') await runChecks(l.source)
  }, [base, runChecks])

  const retryNow = useCallback(() => { void poll() }, [poll])
  const reload = useCallback(() => { setLoading(true); void load() }, [load])

  const target = useMemo(() => {
    const l = local
    if (l?.k === 'check' || l?.k === 'time') {
      return { source: l.source, version: l.version, release_id: l.release_id, bundle_sha256: l.bundle_sha256, staged: l.k === 'check' ? l.staged : undefined }
    }
    return null
  }, [local])

  return {
    base, data, loading, loadError, viewKey, runInfo, local, target,
    checks, checksLoading, checksError, fixed, notice, waiting,
    setNotice, goCheck, recheck, markFixed, approve, cancel, changeTime, goTime, goOffer, goUpload,
    startUpload, cancelUpload, chooseOther, dismissResult, recheckFromResult, fetchOld, deleteOld, retryNow, reload, fixedRef, goBackCheck,
  }
}
