import { useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, BellRing, Eraser, FileUp, KeyRound, Loader2, Lock, MessageSquare, RefreshCw, RotateCcw, ScanBarcode, Send, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, cx } from '../../components/ui'
import { ApiError, MAX_PUSH_FILE_BYTES, cancelDeviceCommand, dispatchDeviceCommand, fetchDeviceApps, fetchDeviceCommands, shortId, uploadPushFile, type ApiCommand, type ApiCommandInput, type ApiCommandType, type ApiDeviceApp } from '../../lib/api'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { EditionNotice, useLocked } from '../../components/EditionNotice'
import { formatCommandFailureReason, formatUserError } from '../../lib/errors'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { fmtDateTime } from '../../lib/format'

const PAGE = 20

type Failure =
  | { kind: 'api'; status: number; err: ApiError }
  | { kind: 'network' }
  | { kind: 'timeout' }
  | { kind: 'other'; err: unknown }

type ListState =
  | { k: 'loading' }
  | { k: 'error'; failure: Failure }
  | { k: 'ready'; commands: ApiCommand[]; next: string; loadingMore: boolean }

type Outcome = { replayed: boolean; command: ApiCommand }

function toFailure(e: unknown): Failure {
  if (e instanceof ApiError) return { kind: 'api', status: e.status, err: e }
  if (e instanceof DOMException && e.name === 'AbortError') return { kind: 'timeout' }
  if (e instanceof TypeError) return { kind: 'network' }
  return { kind: 'other', err: e }
}

/**
 * UUID v4 for the Idempotency-Key. crypto.randomUUID needs a secure context (HTTPS or
 * localhost); getRandomValues works everywhere, so plain-HTTP LAN access still works.
 */
export function newIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID()
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('')
  return hex.slice(0, 8) + '-' + hex.slice(8, 12) + '-' + hex.slice(12, 16) + '-' + hex.slice(16, 20) + '-' + hex.slice(20)
}

const statusTone = (status: string): 'ok' | 'warn' | 'info' | 'danger' | 'neutral' =>
  status === 'succeeded' || status === 'acknowledged' ? 'ok'
    : status === 'sent' ? 'warn'
      : status === 'queued' ? 'info'
        : status === 'failed' ? 'danger'
          : 'neutral'

const commandDetail = (command: ApiCommand): string =>
  typeof command.payload.text === 'string' ? command.payload.text
    : typeof command.payload.package === 'string' ? command.payload.package
      : typeof command.payload.name === 'string' ? command.payload.name
        : ''

/**
 * The real device command surface (ADR 0028). Reading and writing both go to the API;
 * nothing is simulated. A command that is queued stays queued until an agent pulls it,
 * so this panel shows the server's state rather than pretending delivery is live.
 */
export function LiveCommandsPanel({
  base,
  deviceId,
  refreshKey = 0,
  onChanged,
  onCommandsLoaded,
  platform,
  readOnly = false,
}: {
  base: string
  deviceId: string
  platform?: string
  /** The role lacks devices.command: history only, no form and no cancel. */
  readOnly?: boolean
  refreshKey?: number
  onChanged?: () => void
  onCommandsLoaded?: (commands: ApiCommand[]) => void
}) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode } = useSession()
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'

  const [state, setState] = useState<ListState>({ k: 'loading' })
  const [type, setType] = useState<ApiCommandType>('lock')
  const [text, setText] = useState('')
  const [password, setPassword] = useState('')
  const [pkg, setPkg] = useState('')
  const [apps, setApps] = useState<ApiDeviceApp[] | { error: unknown } | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const [zebraConfirm, setZebraConfirm] = useState(false)
  const [file, setFile] = useState<File | null>(null)
  const [uploading, setUploading] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  const fileLocked = useLocked('file_push')
  const [pendingKey, setPendingKey] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [cancelling, setCancelling] = useState<string | null>(null)
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const [failure, setFailure] = useState<Failure | null>(null)

  const load = useCallback(async () => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    setState((prev) => (prev.k === 'ready' ? prev : { k: 'loading' }))
    try {
      const page = await fetchDeviceCommands(base, deviceId, { pageSize: PAGE, credentials, signal: controller.signal })
      setState({ k: 'ready', commands: page.commands, next: page.next_page_token, loadingMore: false })
      onCommandsLoaded?.(page.commands)
    } catch (e) {
      setState({ k: 'error', failure: toFailure(e) })
    } finally {
      clearTimeout(timer)
    }
  }, [base, deviceId, credentials, onCommandsLoaded])

  useEffect(() => { void load() }, [load, refreshKey])

  // The app to wipe is picked from what this phone reported, fetched only when asked for.
  const clearing = type === 'clear_app_data'
  useEffect(() => {
    if (!clearing) return
    const controller = new AbortController()
    setApps(null)
    setPkg('')
    fetchDeviceApps(base, deviceId, { credentials, signal: controller.signal }).then(
      (r) => { if (!controller.signal.aborted) setApps((r.apps ?? []).filter((a) => a.package.toLowerCase() !== 'id.cendoryx.agent')) },
      (error: unknown) => { if (!controller.signal.aborted) setApps({ error }) },
    )
    return () => controller.abort()
  }, [clearing, base, deviceId, credentials])
  const appList = Array.isArray(apps) ? [...apps].sort((a, b) => (a.label || a.package).localeCompare(b.label || b.package)) : []

  const more = async () => {
    if (state.k !== 'ready' || !state.next || state.loadingMore) return
    const current = state
    setState({ ...current, loadingMore: true })
    try {
      const page = await fetchDeviceCommands(base, deviceId, { pageSize: PAGE, pageToken: current.next, credentials })
      setState({ k: 'ready', commands: [...current.commands, ...page.commands], next: page.next_page_token, loadingMore: false })
    } catch (e) {
      setState(current)
      toast({ tone: 'info', title: failureText(toFailure(e)) })
    }
  }

  const messageChars = [...text].length
  const messageValid = type !== 'message' || (messageChars >= 1 && messageChars <= 500 && text.trim() !== '')
  const passwordValid = type !== 'reset_password' || (password.length >= 4 && password.length <= 64 && password.trim() === password)
  const pkgValid = type !== 'clear_app_data' || pkg !== ''
  const fileProblem = !file ? '' : file.size === 0 ? 'commands.form.pushFileEmpty' : file.size > MAX_PUSH_FILE_BYTES ? 'commands.form.pushFileTooBig' : ''
  const fileValid = type !== 'push_file' || (!fileLocked && file != null && !fileProblem)
  const canSend = !busy && messageValid && passwordValid && pkgValid && fileValid

  const resetAttempt = () => {
    setPendingKey(null)
    setFailure(null)
    setOutcome(null)
  }

  const execute = async () => {
    const key = pendingKey ?? newIdempotencyKey()
    if (!pendingKey) setPendingKey(key)
    setBusy(true)
    setFailure(null)
    setOutcome(null)
    const input = type === 'message' ? { type, text } : type === 'reset_password' ? { type, password } : type === 'clear_app_data' ? { type, package: pkg } : { type }
    try {
      let payload: ApiCommandInput = input
      if (type === 'push_file' && file) {
        // shortcut: a retry uploads again (storage is content-addressed, same payload); cache the answer if 100 MB retries hurt.
        setUploading(true)
        const up = await uploadPushFile(base, file, { credentials })
        setUploading(false)
        payload = { type, name: file.name, sha256: up.sha256, sizeBytes: up.size_bytes, url: up.url }
      }
      const result = await dispatchDeviceCommand(base, deviceId, payload, key, { credentials })
      setOutcome({ replayed: result.replayed, command: result.command })
      setPendingKey(null)
      if (type === 'message') setText('')
      if (type === 'reset_password') setPassword('')
      if (type === 'clear_app_data') setPkg('')
      if (type === 'push_file') { setFile(null); if (fileRef.current) fileRef.current.value = '' }
      await load()
      onChanged?.()
    } catch (e) {
      setFailure(toFailure(e))
    } finally {
      setUploading(false)
      setBusy(false)
    }
  }

  const recoverZebraScanner = async () => {
    setBusy(true)
    setFailure(null)
    setOutcome(null)
    const steps = [
      { type: 'clear_app_data' as const, package: 'com.symbol.datawedge' },
      { type: 'clear_app_data' as const, package: 'com.zebra.zvahelper' },
      { type: 'reboot' as const },
    ]
    try {
      for (const step of steps) {
        await dispatchDeviceCommand(base, deviceId, step, newIdempotencyKey(), { credentials })
      }
      setZebraConfirm(false)
      toast({ tone: 'ok', title: t('commands.form.zebraRecoverDone') })
      onChanged?.()
    } catch (e) {
      setFailure(toFailure(e))
    } finally {
      await load()
      setBusy(false)
    }
  }

  const send = async () => {
    if (!canSend) return
    // A retry of the same attempt (pendingKey kept) was already confirmed.
    if (type === 'clear_app_data' && !pendingKey) {
      const words = { app: appList.find((a) => a.package === pkg)?.label || pkg }
      const ok = await askConfirm(t('commands.form.clearConfirm', words), {
        danger: true,
        title: t('commands.form.clearConfirmTitle', words),
        confirmLabel: t('device.cmdType.clear_app_data'),
      })
      if (!ok) return
    }
    await execute()
  }

  const failureText = (f: Failure): string => {
    if (f.kind === 'api') {
      switch (f.status) {
        case 400: return t('commands.error.invalid', { reason: formatUserError(f.err, t) })
        case 401: return t('commands.error.auth')
        // A 403 is either the role or the license edition; the latter names itself.
        case 403: return /edition does not include|lisensi/i.test(f.err.reason ?? '') ? formatUserError(f.err, t) : t('commands.error.forbidden')
        case 404: return t('commands.error.notFound')
        case 409: return t('commands.error.conflict')
        default: return formatUserError(f.err, t)
      }
    }
    if (f.kind === 'network') return t('commands.error.network')
    if (f.kind === 'timeout') return t('commands.error.timeout')
    return formatUserError(f.err, t)
  }

  // A queued command (including a wipe) can be recalled until the agent claims it; once
  // sent, the server answers 409 and the list shows the real state after reload.
  const cancelQueued = async (c: ApiCommand) => {
    setCancelling(c.id)
    try {
      await cancelDeviceCommand(base, c.id, { credentials })
      toast({ tone: 'ok', title: t('commands.cancelled', { type: t('device.cmdType.' + c.type, { defaultValue: c.type }) }) })
      onChanged?.()
    } catch (e) {
      const f = toFailure(e)
      toast({ tone: 'info', title: f.kind === 'api' && f.status === 409 ? t('commands.cancelTooLate') : failureText(f) })
    } finally {
      setCancelling(null)
      await load()
    }
  }

  return (
    <div className={cx('mx-4 mb-4 grid gap-4 sm:mx-6', !readOnly && 'xl:grid-cols-[minmax(0,1fr)_380px]')}>
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-sunken px-4 py-2.5 sm:px-5">
          <h2 className="title-card">{t('commands.title')}</h2>
          <div className="ml-auto">
            <Button size="sm" onClick={() => void load()} disabled={busy} aria-label={t('commands.reload')}>
              <RefreshCw className="size-3.5" />{t('commands.reload')}
            </Button>
          </div>
        </div>
        <p className="border-b border-line px-4 py-2 text-[13px] text-ink-3 sm:px-5">{t(readOnly ? 'commands.readOnly' : 'commands.note')}</p>

        {state.k === 'loading' && (
          <div className="space-y-2 p-5" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}</div>
        )}
        {state.k === 'error' && (
          <div className="flex items-start gap-2 p-5 text-[13px] text-danger" role="alert">
            <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
            <span>{failureText(state.failure)}</span>
          </div>
        )}
        {state.k === 'ready' && state.commands.length === 0 && (
          <div className="p-10 text-center text-[13px] text-ink-3">{t('commands.empty')}</div>
        )}
        {state.k === 'ready' && state.commands.length > 0 && (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[620px] text-left text-[14px]">
              <thead className="bg-surface">
                <tr className="h-9 border-b border-line">
                  {(['type', 'status', 'created', 'by'] as const).map((k) => (
                    <th key={k} className="px-5 font-normal whitespace-nowrap"><MechLabel>{t('commands.col.' + k)}</MechLabel></th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {state.commands.map((c) => {
                  const payload = commandDetail(c)
                  // A wipe is acked before the reset (ADR 0053): neither "succeeded" nor an
                  // unconfirmed "failed" says what happened to the data.
                  const wipe = c.type !== 'wipe' ? ''
                    : c.status === 'succeeded' || c.status === 'acknowledged' ? 'received'
                      : c.failure_reason?.startsWith('not confirmed: ') ? 'unconfirmed' : ''
                  return (
                    <tr key={c.id} className="border-b border-line align-top last:border-0">
                      <td className="max-w-[320px] px-5 py-2.5">
                        <div className="font-medium">{t('device.cmdType.' + c.type, { defaultValue: c.type })}</div>
                        {payload && <div className="mt-0.5 truncate text-[12px] text-ink-3" title={payload}>{payload}</div>}
                        <div className="mt-0.5 font-mono text-[11px] text-ink-3" title={c.id}>{shortId(c.id)}</div>
                      </td>
                      <td className="px-5 py-2.5">
                        <Badge tone={wipe === 'received' ? 'info' : wipe ? 'warn' : statusTone(c.status)}>
                          {wipe ? t('commands.wipeStatus.' + wipe) : t('device.cmdStatus.' + c.status, { defaultValue: c.status })}
                        </Badge>
                        {c.failure_reason && <div className={cx('mt-1 max-w-[220px] text-[11px]', wipe ? 'text-safety-ink' : 'text-danger')}>{formatCommandFailureReason(c.failure_reason, t)}</div>}
                        {c.status === 'succeeded' && c.payload.retire_on_wipe === true && <div className="mt-1 max-w-[220px] text-[11px] text-ink-2">{t('commands.wipeStatus.receivedNote')}</div>}
                        {c.status === 'queued' && !readOnly && (
                          <div className="mt-1.5">
                            <Button size="sm" disabled={cancelling === c.id} onClick={() => void cancelQueued(c)}>
                              {cancelling === c.id ? <Loader2 className="size-3.5 animate-spin" /> : <X className="size-3.5" />}{t('commands.cancel')}
                            </Button>
                          </div>
                        )}
                      </td>
                      <td className="px-5 py-2.5 tnum text-[12px] text-ink-2" title={fmtDateTime(Date.parse(c.created_at))}>
                        {fmtDateTime(Date.parse(c.created_at))}
                      </td>
                      <td className="px-5 py-2.5 text-[12px] text-ink-2">{c.created_by || c.created_by_type}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
        {state.k === 'ready' && state.next && (
          <div className="border-t border-line px-5 py-2.5">
            <Button size="sm" disabled={state.loadingMore} onClick={() => void more()}>
              {state.loadingMore ? t('commands.loadingMore') : t('commands.loadMore')}
            </Button>
          </div>
        )}
      </Card>

      {!readOnly && <Card className="h-fit overflow-hidden">
        <div className="border-b border-line bg-sunken px-5 py-2.5"><h2 className="title-card">{t('commands.form.title')}</h2></div>
        <div className="p-5">
          <div role="group" aria-label={t('commands.form.type')} className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
            {([
              { value: 'lock', icon: <Lock className="size-3.5" />, label: t('device.cmdType.lock') },
              { value: 'reboot', icon: <RotateCcw className="size-3.5" />, label: t('device.cmdType.reboot') },
              { value: 'ring', icon: <BellRing className="size-3.5" />, label: t('device.cmdType.ring') },
              { value: 'reset_password', icon: <KeyRound className="size-3.5" />, label: t('device.cmdType.reset_password') },
              { value: 'message', icon: <MessageSquare className="size-3.5" />, label: t('device.cmdType.message') },
              { value: 'clear_app_data', icon: <Eraser className="size-3.5" />, label: t('device.cmdType.clear_app_data') },
              { value: 'push_file', icon: <FileUp className="size-3.5" />, label: t('device.cmdType.push_file') },
            ] as const).filter((option) => (option.value !== 'clear_app_data' && option.value !== 'push_file') || platform !== 'windows').map((option) => {
              const on = type === option.value
              return (
                <button
                  key={option.value} type="button" aria-pressed={on} disabled={busy}
                  onClick={() => { setType(option.value); setFile(null); resetAttempt() }}
                  className={cx(
                    'inline-flex h-9 items-center justify-center gap-1.5 rounded-ctl border text-[13px] font-medium transition-colors',
                    on ? 'border-graphite bg-graphite text-on-graphite'
                      : 'border-line-strong bg-surface text-ink-2 hover:text-ink',
                  )}
                >
                  {option.icon}{option.label}
                </button>
              )
            })}
          </div>

          {type === 'message' && (
            <label className="mt-4 flex flex-col gap-1.5">
              <span className="label-mech">{t('commands.form.messageLabel')}</span>
              <textarea
                value={text} onChange={(e) => { setText(e.target.value); resetAttempt() }} rows={4} disabled={busy}
                className="w-full resize-y rounded-ctl border border-line-strong bg-surface px-3 py-2 text-[14px] outline-none focus:border-ink"
              />
              <span className={cx('text-right font-mono text-[11px]', messageChars > 500 ? 'text-danger' : 'text-ink-3')}>
                {t('commands.form.messageCount', { n: messageChars })}
              </span>
            </label>
          )}

          {type === 'reset_password' && (
            <label className="mt-4 flex flex-col gap-1.5">
              <span className="label-mech">{t('commands.form.passwordLabel')}</span>
              <input
                type="password" autoComplete="new-password" value={password} disabled={busy}
                onChange={(e) => { setPassword(e.target.value); resetAttempt() }}
                className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] outline-none focus:border-ink"
              />
              <span className="text-[11px] text-ink-3">{t('commands.form.passwordHint')}</span>
            </label>
          )}

          {type === 'clear_app_data' && (
            <label className="mt-4 flex flex-col gap-1.5">
              <span className="label-mech">{t('commands.form.packageLabel')}</span>
              <select
                value={pkg} disabled={busy || appList.length === 0} aria-label={t('commands.form.packageLabel')}
                onChange={(e) => { setPkg(e.target.value); resetAttempt() }}
                className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-2 text-[13px] text-ink outline-none focus:border-ink"
              >
                <option value="">{t(apps === null ? 'commands.form.packagesLoading' : 'commands.form.packagePick')}</option>
                {appList.map((a) => <option key={a.package} value={a.package}>{a.label ? `${a.label} (${a.package})` : a.package}</option>)}
              </select>
              {apps && !Array.isArray(apps)
                ? <span role="alert" className="text-[13px] text-danger">{formatUserError(apps.error, t, 'inventoryPolicy.readError')}</span>
                : <span className="text-[11px] text-ink-3">{t(apps && appList.length === 0 ? 'commands.form.packagesEmpty' : 'commands.form.packageHint')}</span>}
            </label>
          )}

          {type === 'push_file' && (
            <div className="mt-4 flex flex-col gap-1.5">
              <EditionNotice feature="file_push" />
              <label className="flex flex-col gap-1.5">
                <span className="label-mech">{t('commands.form.pushFileChoose')}</span>
                <input
                  ref={fileRef} type="file" disabled={busy || fileLocked}
                  onChange={(e) => { setFile(e.target.files?.[0] ?? null); resetAttempt() }}
                  className="block w-full text-[13px] disabled:opacity-60"
                />
              </label>
              <span className="text-[11px] text-ink-3">{t('commands.form.pushFileHint')}</span>
              {fileProblem && <span role="alert" className="text-[13px] text-danger">{t(fileProblem)}</span>}
            </div>
          )}

          <Button
            variant="primary" className="mt-4 w-full"
            disabled={!canSend} onClick={() => void send()}
          >
            {busy ? <Loader2 className="size-4 animate-spin" /> : <Send className="size-4" />}
            {uploading ? t('commands.form.pushFileUploading') : busy ? t('commands.form.sending') : t('commands.form.send')}
          </Button>
          <p className="mt-2 text-[11px] text-ink-3">{t('commands.form.keyNote')}</p>

          {platform === 'android' && <div className="mt-4 border-t border-line pt-4">
            {!zebraConfirm ? (
              <Button size="sm" className="w-full" disabled={busy} onClick={() => { setZebraConfirm(true); resetAttempt() }}>
                <ScanBarcode className="size-3.5" />{t('commands.form.zebraRecoverBtn')}
              </Button>
            ) : (
              <div className="rounded-ctl border border-safety/40 bg-safety-soft p-3 text-[12px]">
                <div className="font-semibold text-safety-ink">{t('commands.form.zebraRecoverTitle')}</div>
                <p className="mt-1 text-ink-2">{t('commands.form.zebraRecoverBody')}</p>
                <div className="mt-2.5 flex gap-2">
                  <Button size="sm" variant="primary" disabled={busy} onClick={() => void recoverZebraScanner()}>
                    {busy ? <Loader2 className="size-3.5 animate-spin" /> : <ScanBarcode className="size-3.5" />}
                    {t('commands.form.zebraRecoverConfirm')}
                  </Button>
                  <Button size="sm" disabled={busy} onClick={() => setZebraConfirm(false)}>
                    {t('commands.form.zebraRecoverCancel')}
                  </Button>
                </div>
              </div>
            )}
          </div>}

          {outcome && (
            <div
              role="status"
              className={cx('mt-3 rounded-ctl border px-3 py-2.5 text-[12px]', outcome.replayed ? 'border-safety/50 bg-safety-soft text-safety-ink' : 'border-ok/30 bg-ok-soft text-ok')}
            >
              <div className="flex items-center gap-2 font-semibold">
                <Badge tone={outcome.replayed ? 'warn' : 'ok'}>{outcome.replayed ? '200' : '201'}</Badge>
                {outcome.replayed ? t('commands.outcome.replay') : t('commands.outcome.created')}
              </div>
              <div className="mt-1.5 font-mono text-[11px]">{t('commands.outcome.commandId', { id: shortId(outcome.command.id) })}</div>
              <div className="font-mono text-[11px] break-all opacity-80" title={outcome.command.idempotency_key}>
                {t('commands.outcome.keyUsed', { key: outcome.command.idempotency_key })}
              </div>
            </div>
          )}

          {failure && (
            <div role="alert" className="mt-3 rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2.5 text-[12px] text-danger">
              <div className="flex items-start gap-1.5">
                <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                <div className="min-w-0">
                  <div className="font-semibold">{t('commands.error.title')}</div>
                  <p className="mt-0.5">{failureText(failure)}</p>
                  {(failure.kind === 'network' || failure.kind === 'timeout' || failure.kind === 'other' || (failure.kind === 'api' && failure.status >= 500)) && (
                    <Button size="sm" variant="primary" className="mt-2" disabled={busy} onClick={() => void send()}>
                      <RefreshCw className="size-3.5" />{t('commands.form.retry')}
                    </Button>
                  )}
                  {failure.kind === 'api' && failure.status === 409 && (
                    <Button size="sm" className="mt-2" onClick={resetAttempt}>{t('commands.form.newKey')}</Button>
                  )}
                  {pendingKey && (failure.kind === 'network' || failure.kind === 'timeout' || failure.kind === 'other' || (failure.kind === 'api' && failure.status >= 500)) && (
                    <div className="mt-1.5 font-mono text-[10px] break-all opacity-70">{pendingKey}</div>
                  )}
                </div>
              </div>
            </div>
          )}

        </div>
      </Card>}
      {confirmDialog}
    </div>
  )
}
