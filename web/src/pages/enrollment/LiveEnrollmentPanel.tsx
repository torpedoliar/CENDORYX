import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, Ban, CheckCircle2, Copy, Loader2, Plus, RefreshCw, RotateCcw, ServerCog } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { QrCode } from '../../components/QrCode'
import { createPortal } from 'react-dom'
import { BatchProgress } from './BatchProgress'
import {
  ApiError, fetchEnrollmentTokens, fetchGroups, issueEnrollmentToken, revokeEnrollmentToken, shortId,
  type ApiEnrollmentToken, type ApiGroup, type ApiIssuedEnrollmentToken,
} from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { canProvisionBlankDevice, provisioningPayload } from '../../lib/enrollmentQr'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'

type Load<T> = { k: 'loading' } | { k: 'error'; message: string } | { k: 'ready'; data: T }

const failureMessage = (e: unknown): string =>
  e instanceof ApiError ? e.message : e instanceof Error ? e.message : ''

const statusTone = (status: string): 'ok' | 'warn' | 'danger' | 'neutral' =>
  status === 'active' ? 'ok' : status === 'exhausted' ? 'warn' : status === 'revoked' ? 'danger' : 'neutral'

const TTL_OPTIONS = [
  { seconds: 3600, key: 'ttl1h' },
  { seconds: 86400, key: 'ttl24h' },
  { seconds: 604800, key: 'ttl7d' },
] as const

const USE_OPTIONS = [1, 10, 50, 100] as const

type WifiSecurity = 'WPA' | 'WEP' | 'NONE'

const inputCls = 'h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60'

/**
 * Issues and lists real enrollment tokens (ADR 0029). The raw bearer token is returned by
 * POST /v1/enrollment-tokens exactly once; the list endpoint only ever carries its id and
 * derived status. The QR therefore exists only for the response that created the token.
 */
export function LiveEnrollmentPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode } = useSession()
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'

  const [groups, setGroups] = useState<Load<ApiGroup[]>>({ k: 'loading' })
  const [tokens, setTokens] = useState<Load<ApiEnrollmentToken[]>>({ k: 'loading' })
  const [moreTokens, setMoreTokens] = useState(false)
  const [groupId, setGroupId] = useState('')
  const [ttlSeconds, setTtlSeconds] = useState<number>(86400)
  const [maxUses, setMaxUses] = useState<number>(1)
  const [issuing, setIssuing] = useState(false)
  const [issueError, setIssueError] = useState<string | null>(null)
  const [issued, setIssued] = useState<ApiIssuedEnrollmentToken | null>(null)
  const [batchId, setBatchId] = useState<string | null>(null)
  const canPrint = issued != null && issued.status === 'active' &&
    (!issued.expires_at || Date.parse(issued.expires_at) > Date.now()) && canProvisionBlankDevice(issued)
  const [revoking, setRevoking] = useState<string | null>(null)
  const [wifi, setWifi] = useState<{ ssid: string; password: string; security: WifiSecurity; hidden: boolean }>({ ssid: '', password: '', security: 'WPA', hidden: false })

  const loadGroups = useCallback(async () => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    setGroups({ k: 'loading' })
    try {
      const page = await fetchGroups(base, controller.signal, credentials)
      setGroups({ k: 'ready', data: page.groups })
    } catch (e) {
      setGroups({ k: 'error', message: failureMessage(e) })
    } finally {
      clearTimeout(timer)
    }
  }, [base, credentials])

  const loadTokens = useCallback(async () => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    setTokens({ k: 'loading' })
    try {
      const page = await fetchEnrollmentTokens(base, { credentials, signal: controller.signal })
      setTokens({ k: 'ready', data: page.tokens })
      setMoreTokens(Boolean(page.next_page_token))
    } catch (e) {
      setTokens({ k: 'error', message: failureMessage(e) })
    } finally {
      clearTimeout(timer)
    }
  }, [base, credentials])

  useEffect(() => { void loadGroups() }, [loadGroups])
  useEffect(() => { void loadTokens() }, [loadTokens])

  useEffect(() => {
    if (groups.k === 'ready' && !groupId && groups.data.length > 0) setGroupId(groups.data[0].id)
  }, [groups, groupId])

  const groupName = (id: string): string =>
    groups.k === 'ready' ? groups.data.find((g) => g.id === id)?.name ?? shortId(id) : shortId(id)

  const issue = async () => {
    if (!groupId || issuing || groups.k !== 'ready') return
    setIssuing(true)
    setIssueError(null)
    try {
      const ssid = wifi.ssid.trim()
      const token = await issueEnrollmentToken(base, {
        group_id: groupId, ttl_seconds: ttlSeconds, max_uses: maxUses,
        ...(ssid ? {
          wifi_ssid: ssid, wifi_security: wifi.security, wifi_hidden: wifi.hidden,
          ...(wifi.security !== 'NONE' && wifi.password ? { wifi_password: wifi.password } : {}),
        } : {}),
      }, { credentials })
      setIssued(token)
      toast({ tone: 'ok', title: t('enrollLive.issued') })
      await loadTokens()
    } catch (e) {
      setIssueError(failureMessage(e))
    } finally {
      setIssuing(false)
    }
  }

  // Destructive action pattern (DESIGN.md): revoke lives in a hazard zone, needs the token's
  // short id typed back, then waits 5 seconds with Undo before anything reaches the server.
  const [armed, setArmed] = useState<{ id: string; typed: string; countdown: number | null } | null>(null)
  const revokeRef = useRef<(id: string) => Promise<void>>(async () => {})
  useEffect(() => {
    if (!armed || armed.countdown === null) return
    if (armed.countdown <= 0) {
      const id = armed.id
      setArmed(null)
      void revokeRef.current(id)
      return
    }
    const timer = setTimeout(() => setArmed((a) => (a && a.countdown !== null ? { ...a, countdown: a.countdown - 1 } : a)), 1000)
    return () => clearTimeout(timer)
  }, [armed])

  const revoke = async (id: string) => {
    setRevoking(id)
    try {
      const updated = await revokeEnrollmentToken(base, id, { credentials })
      // Keep the one-time QR card in step with the server: the raw token stays visible
      // (it is already on screen), but its badge and warning must say it is revoked.
      setIssued((prev) => prev && prev.id === id ? { ...prev, ...updated } : prev)
      toast({ tone: 'ok', title: t('enrollLive.revoked') })
      await loadTokens()
    } catch (e) {
      toast({ tone: 'info', title: failureMessage(e) })
    } finally {
      setRevoking(null)
    }
  }

  revokeRef.current = revoke

  const qrValue = useMemo(
    () => issued ? JSON.stringify(provisioningPayload(issued)) : '',
    [issued],
  )
  const prettyPayload = useMemo(
    () => issued ? JSON.stringify(provisioningPayload(issued), null, 2) : '',
    [issued],
  )

  const copy = (value: string) => {
    void navigator.clipboard?.writeText(value)
    toast({ tone: 'ok', title: t('common.copied') })
  }

  return (
    <div className="mx-6 mb-6 grid gap-4 xl:grid-cols-[minmax(0,1fr)_480px]">
      <Card className="h-fit overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line bg-sunken px-5 py-2.5">
          <ServerCog className="size-4 text-ink-3" aria-hidden />
          <MechLabel>{t('enrollLive.listTitle')}</MechLabel>
          {mode === 'api' && <Badge tone="ok">{t('live.authenticated')}</Badge>}
          <span className="font-mono text-[12px] text-ink-3">{base}</span>
          <div className="ml-auto">
            <Button size="sm" onClick={() => void loadTokens()} aria-label={t('live.reload')}><RefreshCw className="size-3.5" /></Button>
          </div>
        </div>
        <p className="border-b border-line px-5 py-2 text-[12px] text-ink-3">{t('enrollLive.note')}</p>
        {tokens.k === 'loading' && (
          <div className="space-y-2 p-5" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}</div>
        )}
        {tokens.k === 'error' && (
          <div className="flex items-start gap-2 p-5 text-[13px] text-danger" role="alert">
            <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
            <span>{t('enrollLive.loadError')} <span className="font-mono">{tokens.message}</span></span>
          </div>
        )}
        {tokens.k === 'ready' && tokens.data.length === 0 && (
          <div className="p-10 text-center text-[13px] text-ink-3">{t('enrollLive.empty')}</div>
        )}
        {tokens.k === 'ready' && tokens.data.length > 0 && (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[680px] text-left text-[14px]">
              <thead className="bg-surface">
                <tr className="h-9 border-b border-line">
                  {(['token', 'group', 'uses', 'expires', 'status'] as const).map((k) => (
                    <th key={k} className="px-5 font-normal whitespace-nowrap"><MechLabel>{t('enrollLive.col.' + k)}</MechLabel></th>
                  ))}
                  <th className="px-5" />
                </tr>
              </thead>
              <tbody>
                {tokens.data.map((tok) => (
                  <Fragment key={tok.id}>
                  <tr className="border-b border-line last:border-0">
                    <td className="px-5 py-2.5">
                      <div className="font-mono text-[12px]" title={tok.id}>{shortId(tok.id)}</div>
                      <div className="text-[11px] text-ink-3">{fmtDateTime(Date.parse(tok.created_at))}</div>
                      <div className="text-[11px] text-ink-3">{t('enrollLive.secretOnce')}</div>
                    </td>
                    <td className="px-5 py-2.5">
                      <div className="text-[13px]">{groupName(tok.group_id)}</div>
                      <div className="font-mono text-[11px] text-ink-3" title={tok.group_id}>{shortId(tok.group_id)}</div>
                    </td>
                    <td className="px-5 py-2.5 font-mono text-[12px]">{tok.uses_count} / {tok.max_uses ?? '—'}</td>
                    <td className="px-5 py-2.5 font-mono text-[12px]">{tok.expires_at ? fmtDateTime(Date.parse(tok.expires_at)) : t('enrollLive.noExpiry')}</td>
                    <td className="px-5 py-2.5">
                      <Badge tone={statusTone(tok.status)}>{t('enroll.status.' + tok.status, { defaultValue: tok.status })}</Badge>
                    </td>
                    <td className="px-5 py-2.5 text-right">
                      <Button size="sm" variant="ghost" onClick={() => setBatchId(tok.id)}>{t('enrollLive.batchProgress')}</Button>
                      {tok.status !== 'revoked' && armed?.id !== tok.id && (
                        <Button size="sm" variant="ghost" className="text-danger" disabled={revoking === tok.id || armed != null} onClick={() => setArmed({ id: tok.id, typed: '', countdown: null })}>
                          <Ban className="size-3.5" />{t('enrollLive.revoke')}
                        </Button>
                      )}
                    </td>
                  </tr>
                  {armed?.id === tok.id && (
                    <tr className="border-b border-line">
                      <td colSpan={6} className="px-5 py-3">
                        <div className="overflow-hidden rounded-ctl border border-danger/30 bg-danger-soft">
                          <div className="hazard h-1.5" aria-hidden />
                          <div className="px-3 py-2.5">
                            <div className="flex items-start gap-1.5 text-[12px] font-semibold text-danger">
                              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden />{t('enrollLive.revokeConfirm')}
                            </div>
                            {armed.countdown === null ? (
                              <div className="mt-2 flex flex-wrap items-end gap-2">
                                <label className="flex min-w-[220px] flex-1 flex-col gap-1.5">
                                  <span className="label-mech text-danger">{t('enrollLive.revokeType', { id: shortId(tok.id) })}</span>
                                  <input
                                    value={armed.typed} autoFocus spellCheck={false} autoComplete="off"
                                    onChange={(e) => setArmed({ ...armed, typed: e.target.value })}
                                    className="h-9 w-full rounded-ctl border border-danger/40 bg-surface px-3 font-mono text-[13px] outline-none focus:border-danger"
                                  />
                                </label>
                                <Button size="sm" variant="danger" disabled={armed.typed.trim().toLowerCase() !== shortId(tok.id).toLowerCase()} onClick={() => setArmed({ ...armed, countdown: 5 })}>
                                  <Ban className="size-3.5" />{t('enrollLive.revoke')}
                                </Button>
                                <Button size="sm" variant="ghost" onClick={() => setArmed(null)}>{t('enrollLive.revokeCancel')}</Button>
                              </div>
                            ) : (
                              <div className="mt-2" role="alert">
                                <div className="flex items-center justify-between gap-2">
                                  <span className="text-[13px] font-semibold text-danger">{t('enrollLive.revokeIn', { s: armed.countdown })}</span>
                                  <Button size="sm" variant="primary" onClick={() => setArmed(null)}><RotateCcw className="size-3.5" />{t('device.undo')}</Button>
                                </div>
                                <progress className="mt-2 h-1.5 w-full accent-[var(--danger)]" max={5} value={armed.countdown} />
                              </div>
                            )}
                          </div>
                        </div>
                      </td>
                    </tr>
                  )}
                  </Fragment>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {tokens.k === 'ready' && moreTokens && (
          <p className="border-t border-line px-5 py-2.5 text-[12px] text-ink-3">{t('enrollLive.moreTokens')}</p>
        )}
      </Card>

      <div className="space-y-4">
        <Card className="overflow-hidden">
          <div className="border-b border-line bg-sunken px-5 py-2.5"><MechLabel>{t('enrollLive.issueTitle')}</MechLabel></div>
          <div className="space-y-3 p-5">
            {groups.k === 'error' && <p className="text-[12px] text-danger">{t('enrollLive.groupsError')}</p>}
            <label className="flex flex-col gap-1.5">
              <span className="label-mech">{t('enrollLive.group')}</span>
              <select
                value={groupId} disabled={groups.k !== 'ready' || issuing}
                onChange={(e) => setGroupId(e.target.value)}
                className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60"
              >
                {groups.k === 'loading' && <option value="">{t('enrollLive.loadingGroups')}</option>}
                {groups.k === 'ready' && groups.data.length === 0 && <option value="">{t('enrollLive.noGroups')}</option>}
                {groups.k === 'ready' && groups.data.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
              </select>
            </label>
            <div className="grid grid-cols-2 gap-3">
              <label className="flex flex-col gap-1.5">
                <span className="label-mech">{t('enrollLive.ttl')}</span>
                <select value={ttlSeconds} disabled={issuing} onChange={(e) => setTtlSeconds(Number(e.target.value))}
                  className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
                  {TTL_OPTIONS.map((o) => <option key={o.seconds} value={o.seconds}>{t('enrollLive.' + o.key)}</option>)}
                </select>
              </label>
              <label className="flex flex-col gap-1.5">
                <span className="label-mech">{t('enrollLive.maxUses')}</span>
                <select value={maxUses} disabled={issuing} onChange={(e) => setMaxUses(Number(e.target.value))}
                  className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
                  {USE_OPTIONS.map((n) => <option key={n} value={n}>{n}</option>)}
                </select>
              </label>
            </div>
            <p className="text-[11px] text-ink-3">{t('enrollLive.ttlNote')}</p>
            <details className="rounded-ctl border border-line px-3 py-2" open={wifi.ssid !== ''}>
              <summary className="cursor-pointer text-[12px] font-semibold text-ink-2">{t('enrollLive.wifi.title')}</summary>
              <div className="mt-2 space-y-2">
                <label className="flex flex-col gap-1.5">
                  <span className="label-mech">{t('enrollLive.wifi.ssid')}</span>
                  <input className={inputCls} value={wifi.ssid} maxLength={32} disabled={issuing} aria-label={t('enrollLive.wifi.ssid')}
                    onChange={(e) => setWifi({ ...wifi, ssid: e.target.value })} />
                </label>
                <div className="grid grid-cols-2 gap-3">
                  <label className="flex flex-col gap-1.5">
                    <span className="label-mech">{t('enrollLive.wifi.security')}</span>
                    <select value={wifi.security} disabled={issuing || !wifi.ssid} onChange={(e) => setWifi({ ...wifi, security: e.target.value as WifiSecurity })}
                      aria-label={t('enrollLive.wifi.security')} className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
                      <option value="WPA">WPA/WPA2</option>
                      <option value="WEP">WEP</option>
                      <option value="NONE">{t('enrollLive.wifi.open')}</option>
                    </select>
                  </label>
                  <label className="flex flex-col gap-1.5">
                    <span className="label-mech">{t('enrollLive.wifi.password')}</span>
                    <input className={inputCls} type="password" autoComplete="new-password" value={wifi.password} aria-label={t('enrollLive.wifi.password')}
                      disabled={issuing || !wifi.ssid || wifi.security === 'NONE'} onChange={(e) => setWifi({ ...wifi, password: e.target.value })} />
                  </label>
                </div>
                <label className="flex items-center gap-2 text-[12px] text-ink-2">
                  <input type="checkbox" checked={wifi.hidden} disabled={issuing || !wifi.ssid} onChange={(e) => setWifi({ ...wifi, hidden: e.target.checked })} />
                  {t('enrollLive.wifi.hidden')}
                </label>
                <p className="text-[11px] text-ink-3">{t('enrollLive.wifi.note')}</p>
              </div>
            </details>
            <Button variant="primary" className="w-full" disabled={!groupId || issuing || groups.k !== 'ready'} onClick={() => void issue()}>
              {issuing ? <Loader2 className="size-4 animate-spin" /> : <Plus className="size-4" />}
              {issuing ? t('enrollLive.issuing') : t('enrollLive.issue')}
            </Button>
            {issueError && (
              <p role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
                {t('enrollLive.issueError', { message: issueError })}
              </p>
            )}
          </div>
        </Card>

        {batchId && <BatchProgress key={batchId} base={base} id={batchId} close={() => setBatchId(null)} />}
        {canPrint && createPortal(
          <section id="enrollment-print-sheet" hidden>
            <style>{`@media print { body.print-enrollment > :not(#enrollment-print-sheet) { display: none !important; } body.print-enrollment > #enrollment-print-sheet[hidden] { display: block !important; color: black; background: white; text-align: center; } }`}</style>
            <h1>{t('enrollLive.printBatch')}</h1>
            <p>{groupName(issued.group_id)} · {t('enrollLive.maxUses')}: {issued.max_uses ?? '—'}</p>
            <p>{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</p>
            <QrCode value={qrValue} size={360} />
            <p>{t('enrollLive.printWarning')}</p>
          </section>, document.body)}
        {issued && (
          <Card className="overflow-hidden">
            <div className="flex items-center gap-2 border-b border-line px-5 py-3">
              <MechLabel>{t('enrollLive.qrTitle')}</MechLabel>
              <span className="ml-auto"><Badge tone={statusTone(issued.status)}>{t('enroll.status.' + issued.status, { defaultValue: issued.status })}</Badge></span>
            </div>
            <div className="p-5">
              {canProvisionBlankDevice(issued) ? (
                <p className="mb-3 flex items-start gap-1.5 rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2">
                  <CheckCircle2 className="mt-[1px] size-3.5 shrink-0" aria-hidden />{t('enrollLive.blankReady')}
                </p>
              ) : (
                <p className="mb-3 flex items-start gap-1.5 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink">
                  <AlertTriangle className="mt-[1px] size-3.5 shrink-0" aria-hidden />{t('enrollLive.provisional')}
                </p>
              )}
              <div className="flex flex-wrap gap-5">
                <div className={issued.status === 'active' ? 'shrink-0 rounded-[6px] border border-line bg-white p-1.5' : 'shrink-0 rounded-[6px] border border-line bg-white p-1.5 opacity-30 grayscale'}>
                  <QrCode value={qrValue} size={208} />
                </div>
                <dl className="min-w-0 flex-1 space-y-2.5 text-[13px]">
                  <div>
                    <dt className="label-mech">{t('enrollLive.tokenLabel')}</dt>
                    <dd className="break-all font-mono text-[12px]">{issued.token}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.server')}</dt>
                    <dd className="break-all font-mono text-[12px]">{issued.server_address}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.group')}</dt>
                    <dd>{groupName(issued.group_id)}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.col.expires')}</dt>
                    <dd className="font-mono text-[12px]">{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.maxUses')}</dt>
                    <dd className="font-mono text-[12px]">{issued.uses_count} / {issued.max_uses ?? '—'}</dd>
                  </div>
                  {issued.wifi_ssid && (
                    <div>
                      <dt className="label-mech">{t('enrollLive.wifi.title')}</dt>
                      <dd className="text-[12px]">{issued.wifi_ssid} · {issued.wifi_security === 'NONE' ? t('enrollLive.wifi.open') : issued.wifi_security}{issued.wifi_hidden ? ` · ${t('enrollLive.wifi.hiddenShort')}` : ''}</dd>
                    </div>
                  )}
                </dl>
              </div>
              {issued.status === 'active'
                ? <p className="mt-3 text-[12px] font-medium text-safety-ink">{t('enrollLive.rawTokenHint')}</p>
                : <p className="mt-3 text-[12px] font-medium text-danger">{t('enrollLive.notActive')}</p>}
              <div className="mt-3 flex flex-wrap gap-2">
                <Button variant="primary" onClick={() => copy(qrValue)}><Copy className="size-4" />{t('enrollLive.copyPayload')}</Button>
                <Button onClick={() => copy(issued.token)}><Copy className="size-4" />{t('enrollLive.copyToken')}</Button>
                {canPrint && <Button onClick={() => {
                  if ((issued.expires_at && Date.parse(issued.expires_at) <= Date.now()) || !window.confirm(t('enrollLive.printWarning'))) return
                  document.body.classList.add('print-enrollment')
                  try { window.print() } finally { document.body.classList.remove('print-enrollment') }
                }}>{t('enrollLive.printBatch')}</Button>}
                <Button onClick={() => { setIssued(null); setWifi(v => ({ ...v, password: '' })) }}>{t('common.close')}</Button>
              </div>
              <details className="mt-3">
                <summary className="cursor-pointer text-[12px] font-semibold text-ink-2">{t('enrollLive.payloadLabel')}</summary>
                <pre className="mt-2 max-h-56 overflow-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[11px] leading-relaxed text-ink-2">{prettyPayload}</pre>
              </details>
            </div>
          </Card>
        )}
      </div>
    </div>
  )
}
