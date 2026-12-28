import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, Ban, Check, Clock, Copy, KeyRound, Link2, RefreshCw } from 'lucide-react'
import { Badge, Button, Card, MechLabel, cx, IconTile } from '../../components/ui'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { LicenseReminderBanners } from '../../components/LicenseReminderBanners'
import {
  ackLicenseNotice,
  ApiError,
  checkLicenseNow,
  fetchInstanceHealth,
  fetchLicense,
  formatAuthorityFingerprint,
  resolveApiBase,
  updateLicense,
  type ApiLicense,
} from '../../lib/api'
import {
  parseConnectionCode,
  shortAuthorityFingerprint,
  type ConnectionCodeError,
  type ParsedConnectionCode,
} from '../../lib/connectionCode'
import { formatUserError } from '../../lib/errors'
import { expirySplit } from '../../lib/licenseExpiry'
import { checkInIntervalParts, daysUntil, isLegacyV2Grace, licenseView, type LicenseView } from '../../lib/licenseView'
import { useSession } from '../../app/AuthSession'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'
import { LicenseConnectDialog, type ConnectMode } from './LicenseConnectDialog'
import { LicenseOfflineDialog } from './LicenseOfflineDialog'

type Tone = 'ok' | 'danger' | 'warn' | 'info' | 'neutral'
const POLL_MS = 60_000
const RESULT_TONE: Record<string, Tone> = { ok: 'ok', pending_license: 'warn', revoked: 'danger', rejected: 'danger', unreachable: 'warn' }
const HERO_TONE: Record<LicenseView, Tone> = { active: 'ok', pending: 'warn', revoked: 'danger', expired: 'danger', invalid: 'danger', none: 'info', error: 'neutral' }
const HERO_ICON: Record<LicenseView, ReactNode> = {
  active: <Check className="size-5" />, pending: <Clock className="size-5" />, revoked: <Ban className="size-5" />,
  expired: <AlertTriangle className="size-5" />, invalid: <AlertTriangle className="size-5" />, none: <Link2 className="size-5" />,
  error: <KeyRound className="size-5" />,
}
const TILE: Record<Tone, string> = { ok: 'bg-ok-soft text-ok', warn: 'bg-safety-soft text-safety-ink', danger: 'bg-danger-soft text-danger', info: 'bg-info-soft text-info', neutral: 'bg-sunken text-ink-2' }

/**
 * The live license card (mockup M1, ADR 0008): one status hero, seat/edition/validity, what
 * to do next, and the last check with "Check now". Connection details (URL, code,
 * fingerprint) live only in the connect dialog. "Unlicensed" is an honest state, not an
 * error: dev and pilot installs run without a license.
 */
export function LicenseCard() {
  const { t, i18n } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const [license, setLicense] = useState<ApiLicense | null>(null)
  const [failed, setFailed] = useState('')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [connectOpen, setConnectOpen] = useState(false)
  const [connectMode, setConnectMode] = useState<ConnectMode>('register')
  const [offlineOpen, setOfflineOpen] = useState(false)
  // An offline-licensed install pastes a Connection Code here too.
  const [pasteOpen, setPasteOpen] = useState(false)
  const [installId, setInstallId] = useState('')
  const [copied, setCopied] = useState(false)
  const [checking, setChecking] = useState(false)
  const [checkNote, setCheckNote] = useState<{ tone: Tone; text: string } | null>(null)
  const [cooldown, setCooldown] = useState(false)
  const [connCode, setConnCode] = useState('')
  const [parsedConn, setParsedConn] = useState<ParsedConnectionCode | null>(null)
  const [connError, setConnError] = useState<ConnectionCodeError | ''>('')
  const [connConsent, setConnConsent] = useState(false)
  const [connFailure, setConnFailure] = useState('')
  const codeInput = useRef<HTMLTextAreaElement>(null)
  const [justConnected, setJustConnected] = useState(false)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  useEffect(() => () => {
    setConnCode('')
    setParsedConn(null)
    setConnConsent(false)
  }, [])

  const reload = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      const v = await fetchLicense(base, { credentials: 'include', signal })
      if (signal?.aborted) return
      setLicense(v)
      setFailed('')
    } catch (e) {
      if (!signal?.aborted) setFailed(formatUserError(e, t, 'settings.license.unavailable'))
    }
  }, [base, t])

  useEffect(() => {
    if (!base || mode !== 'api') return
    const c = new AbortController()
    void reload(c.signal)
    return () => c.abort()
  }, [base, mode, reload])

  const view = licenseView(license, failed !== '')
  const connected = Boolean(license?.server_url)

  // Light polling while waiting for the operator to issue a license.
  useEffect(() => {
    if (view !== 'pending') return
    const c = new AbortController()
    const id = setInterval(() => { void reload(c.signal) }, POLL_MS)
    return () => { clearInterval(id); c.abort() }
  }, [view, reload])

  // Connecting starts a check-in in the background, so the first answer still says "never".
  // Look again for a short while instead of leaving that on screen until a reload.
  const awaitingFirstCheckIn = connected && license?.checkin_never === true
  useEffect(() => {
    if (!awaitingFirstCheckIn) return
    const c = new AbortController()
    let left = 10
    const id = setInterval(() => { if (--left <= 0) clearInterval(id); void reload(c.signal) }, 2000)
    return () => { clearInterval(id); c.abort() }
  }, [awaitingFirstCheckIn, reload])

  // The installation ID is what the operator needs; the license record only has it once issued.
  const licenseInstanceId = license?.instance_id ?? ''
  useEffect(() => {
    if (!base || mode !== 'api' || !license?.managed) return
    if (licenseInstanceId) { setInstallId(licenseInstanceId); return }
    const c = new AbortController()
    fetchInstanceHealth(base, { credentials: 'include', signal: c.signal })
      .then((h) => { if (!c.signal.aborted) setInstallId(h.identity?.instance_id ?? '') })
      .catch(() => { /* the ID is a convenience; the card works without it */ })
    return () => c.abort()
  }, [base, mode, license?.managed, licenseInstanceId])

  async function apply(body: Parameters<typeof updateLicense>[1], onError: (text: string) => void = setMessage): Promise<boolean> {
    if (!base) return false
    setBusy(true)
    setMessage('')
    try {
      try {
        await updateLicense(base, body)
      } catch (error) {
        if (error instanceof ApiError && error.code === 'offline_confirmation_required' && !body.confirm_offline) {
          const ok = await askConfirm(t('settings.license.confirmOfflineFallback'), {
            title: t('settings.license.confirmOfflineTitle'),
            danger: true,
          })
          if (!ok) return false
          await updateLicense(base, { ...body, confirm_offline: true })
        } else {
          throw error
        }
      }
      await reload()
      setMessage(t('settings.license.saved'))
      return true
    } catch (error) {
      // The two trust refusals get their own explicit, actionable message instead of a
      // generic "license error": one means the pasted value was wrong, the other means the
      // authority is not part of the built-in roots (an official package is required).
      if (error instanceof ApiError && error.code === 'authority_fingerprint_mismatch') {
        onError(t('settings.license.registerFingerprintMismatch'))
      } else if (error instanceof ApiError && error.code === 'untrusted_authority') {
        onError(t('settings.license.registerUntrustedAuthority'))
      } else {
        onError(formatUserError(error, t, view === 'active' ? 'settings.license.applyKept' : 'settings.license.applyFailed'))
      }
      return false
    } finally { setBusy(false) }
  }

  function openConnect(mode: ConnectMode) {
    setMessage('')
    setConnectMode(mode)
    setConnectOpen(true)
  }

  async function register(b: { url: string; code: string; fingerprint: string }, onError?: (text: string) => void) {
    const ok = await apply({ action: 'register', url: b.url, code: b.code, expected_authority_fingerprint: b.fingerprint }, onError)
    if (ok) { setConnectOpen(false); setCheckNote(null); setJustConnected(true) }
    return ok
  }

  function inspectConnectionCode() {
    setMessage('')
    setConnFailure('')
    setConnConsent(false)
    const res = parseConnectionCode(connCode)
    if (!res.ok) {
      setParsedConn(null)
      setConnError(res.error)
      return
    }
    setConnError('')
    setParsedConn(res.value)
    // Drop raw pasted string from state immediately once parsed into memory.
    setConnCode('')
  }

  function cancelConnectionCode() {
    setConnCode('')
    setParsedConn(null)
    setConnError('')
    setConnConsent(false)
    setConnFailure('')
    setMessage('')
  }

  async function confirmConnectionCode() {
    if (!parsedConn || !connConsent || busy) return
    const payload = parsedConn
    // Clear single-use credentials from state before sending the request.
    setParsedConn(null)
    setConnCode('')
    setConnConsent(false)
    setConnError('')
    // A refused code is shown under the input, which is left ready for a new one.
    if (!(await register(payload, setConnFailure))) codeInput.current?.focus()
  }

  async function activateCode(b: { url: string; code: string }) {
    const ok = await apply({ action: 'activate', url: b.url, code: b.code })
    if (ok) { setConnectOpen(false); setCheckNote(null) }
    return ok
  }

  async function switchServer(b: { url: string }) {
    const okConfirm = await askConfirm(t('settings.license.ui.switchServerConfirm', { url: b.url }), {
      title: t('settings.license.ui.switchServerConfirmTitle'),
      danger: true,
    })
    if (!okConfirm) return false
    const ok = await apply({ action: 'switch', url: b.url })
    if (ok) { setConnectOpen(false); setCheckNote(null) }
    return ok
  }

  async function importFile(file: File) {
    let parsed: unknown
    try {
      if (file.size > 120 * 1024) throw new Error()
      parsed = JSON.parse(await file.text())
    } catch {
      setMessage(t('settings.license.invalidFile'))
      return
    }
    const serverUrl = license?.server_url ?? ''
    if (serverUrl) {
      const ok = await askConfirm(t('settings.license.confirmOfflineBody', { url: serverUrl }), {
        title: t('settings.license.confirmOfflineTitle'),
        danger: true,
      })
      if (!ok) return
      if (await apply({ action: 'import', file: parsed, confirm_offline: true })) setOfflineOpen(false)
      return
    }
    if (await apply({ action: 'import', file: parsed })) setOfflineOpen(false)
  }

  async function checkNow() {
    if (!base || checking || cooldown) return
    setChecking(true)
    setCheckNote(null)
    try {
      const r = await checkLicenseNow(base)
      setCheckNote({ tone: RESULT_TONE[r.result] ?? 'neutral', text: t('settings.license.ui.result.' + r.result, { defaultValue: r.message ?? r.result }) })
      await reload() // a successful check may have just installed the license
    } catch (error) {
      if (error instanceof ApiError && error.status === 429) {
        const secs = error.retryAfterSeconds ?? 10
        setCheckNote({ tone: 'warn', text: t('settings.license.ui.checkWait', { seconds: secs }) })
        setCooldown(true)
        setTimeout(() => setCooldown(false), secs * 1000)
      } else if (error instanceof ApiError && error.status === 409) {
        setCheckNote({ tone: 'neutral', text: t('settings.license.ui.checkNotConnected') })
        await reload()
      } else {
        setCheckNote({ tone: 'danger', text: formatUserError(error, t, 'settings.license.ui.checkFailed') })
      }
    } finally { setChecking(false) }
  }

  async function ackNotice() {
    if (!base || busy) return
    setBusy(true)
    try {
      await ackLicenseNotice(base)
      await reload()
    } catch (error) {
      setMessage(formatUserError(error, t, 'settings.license.unavailable'))
    } finally {
      setBusy(false)
    }
  }

  if (!base || mode !== 'api') return null
  const canManage = license?.managed ?? Boolean(admin?.instance_admin)
  const canAckNotice = canManage || admin?.role === 'owner' || admin?.role === 'admin'
  const serverUrl = license?.server_url ?? ''
  const lang = i18n.language
  const fmtDate = (iso?: string) => iso ? new Date(iso).toLocaleDateString(lang, { day: 'numeric', month: 'short', year: 'numeric' }) : ''
  const fmtDateTime = (iso?: string) => iso ? new Date(iso).toLocaleString(lang, { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : ''

  if (view === 'loading') {
    return <div className="mx-auto max-w-[1180px] px-4 pt-5 sm:px-6"><Card className="px-5 py-4 text-[13px] text-ink-3">…</Card></div>
  }

  const legacyGrace = isLegacyV2Grace(license)
  const heroKey = view === 'none' && !canManage ? 'noneReadOnly' : view === 'active' && legacyGrace ? 'grace' : view
  const tone = HERO_TONE[view]
  const pillKey = heroKey === 'grace' ? 'grace' : view
  const pillTone: Tone = heroKey === 'grace' ? 'warn' : tone
  const hasLicense = view === 'active' || view === 'revoked' || view === 'expired' || view === 'invalid'
  const seats = license?.seats ?? 0
  const used = license?.devices_used ?? 0
  const pct = seats > 0 ? Math.round((used / seats) * 100) : 0
  const days = daysUntil(license?.expires_at)
  const split = hasLicense ? expirySplit(license?.packages) : null
  const packageName = (p: NonNullable<ApiLicense['packages']>[number]) =>
    `${t(`settings.license.ui.packages.kinds.${p.kind}`, { defaultValue: p.kind })} (${p.kind === 'edition' ? p.edition : t('settings.license.ui.expiry.devices', { count: p.seats })})`
  const lastAt = license?.last_check_in_at ?? license?.last_check_in
  const resultTone = RESULT_TONE[license?.last_result ?? ''] ?? 'neutral'
  const resultText = license?.last_result ? t('settings.license.ui.result.' + license.last_result, { defaultValue: license.last_result }) : ''
  const needsAction = view === 'pending' || view === 'revoked' || view === 'expired'
  const shortId = installId.length > 18 ? `${installId.slice(0, 9)}…${installId.slice(-4)}` : installId
  const link = 'text-[13px] font-semibold text-ink-2 underline-offset-2 hover:text-ink hover:underline disabled:opacity-40'
  const interval = checkInIntervalParts(license?.check_in_interval_seconds)
  const autoNoteText = interval
    ? t(interval.unit === 'minutes' ? 'settings.license.ui.autoNoteIntervalMinutes' : 'settings.license.ui.autoNoteIntervalHours', { count: interval.count })
    : t('settings.license.ui.autoNote')
  const heroDesc = view === 'revoked' && license?.revoked_at
    ? t('settings.license.ui.hero.revoked.descWithDate', { date: fmtDate(license.revoked_at) })
    : heroKey === 'active' && license?.over_capacity
      ? t('settings.license.ui.hero.active.descOverCapacity')
      : t(`settings.license.ui.hero.${heroKey}.desc`)

  return (
    <div className="mx-auto max-w-[1180px] px-4 pt-5 sm:px-6">
      <LicenseReminderBanners license={license} />
      <Card className="overflow-hidden">
        <div className="card-head">
          <IconTile size="sm" tone="warn"><KeyRound className="size-4" /></IconTile>
          <h2 className="title-card">{t('settings.license.ui.title')}</h2>
          {view === 'none' && <Badge>{t('settings.license.ui.pill.none')}</Badge>}
          {serverUrl && <span className="ml-auto break-all text-[13px] text-ink-3">{t('settings.license.ui.server')}: <span className="font-mono text-ink-2">{serverUrl}</span></span>}
        </div>

        <div className={cx('flex flex-wrap items-center gap-3 px-5 py-4', view === 'none' && 'justify-center py-5 text-center')}>
          <div className={cx('flex size-11 shrink-0 items-center justify-center rounded-card', TILE[tone])}>{HERO_ICON[view]}</div>
          <div className={cx('min-w-0 flex-1', view === 'none' && 'basis-full flex-none')}>
            <h3 className="font-display text-[22px] font-semibold leading-tight" data-testid="license-hero-title">{t(`settings.license.ui.hero.${heroKey}.title`)}</h3>
            <p className={cx('mt-0.5 text-[13px] text-ink-2', view === 'none' && 'mx-auto max-w-[460px]')} data-testid={view === 'revoked' && license?.revoked_at ? 'license-revoked-at' : undefined}>{heroDesc}</p>
            {failed && <p role="alert" className="mt-2 text-[13px] text-danger">{failed}</p>}
            {view === 'invalid' && (
              <p role="alert" className="mt-2 text-[13px] text-danger">
                {t('settings.license.invalidReason.' + (license?.error_reason ?? 'verification_failed'), {
                  defaultValue: t('settings.license.invalidReason.verification_failed'),
                })}
              </p>
            )}
          </div>
          {view !== 'none' && view !== 'error' && <Badge tone={pillTone} data-testid="license-pill">{t(`settings.license.ui.pill.${pillKey}`)}</Badge>}
          {view === 'error' && <Badge tone="neutral" data-testid="license-pill">{t('settings.license.ui.pill.error')}</Badge>}
          {(view === 'none' || (pasteOpen && !connected)) && canManage && (
            <div className="grid basis-full justify-items-center gap-3 text-left" data-testid="connection-code-card">
              {!parsedConn ? (
                <form
                  className="grid w-full max-w-[520px] gap-3"
                  onSubmit={(e) => { e.preventDefault(); inspectConnectionCode() }}
                >
                  <p className="text-center text-[13px] text-ink-2">{t('settings.license.ui.connectionCode.prompt')}</p>
                  <label className="grid gap-1.5">
                    <span className="label-mech">{t('settings.license.ui.connectionCode.label')}</span>
                    <textarea
                      ref={codeInput}
                      data-testid="connection-code-input"
                      rows={3}
                      autoComplete="off"
                      spellCheck={false}
                      placeholder={t('settings.license.ui.connectionCode.placeholder')}
                      value={connCode}
                      onChange={(e) => { setConnCode(e.currentTarget.value); setConnError(''); setConnFailure('') }}
                      className="w-full rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[13px] outline-none focus:border-ink"
                    />
                  </label>
                  {(connError || connFailure) && (
                    <p role="alert" data-testid="connection-code-error" className="whitespace-pre-line rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[13px] text-danger">
                      {connError ? t('settings.license.ui.connectionCode.errors.' + connError) : connFailure}
                    </p>
                  )}
                  <div className="flex justify-center">
                    <Button type="submit" variant="primary" disabled={busy} data-testid="connection-code-check">
                      <Link2 className="size-4" />{t('settings.license.ui.connectionCode.checkBtn')}
                    </Button>
                  </div>
                </form>
              ) : (
                <div className="grid w-full max-w-[560px] gap-2.5 rounded-card border border-line bg-sunken/40 p-3.5" data-testid="connection-code-review">
                  <div>
                    <h4 className="text-[15px] font-semibold">{t('settings.license.ui.connectionCode.reviewTitle')}</h4>
                    <p className="text-[13px] text-ink-2">{t('settings.license.ui.connectionCode.reviewHint')}</p>
                  </div>
                  <dl className="grid gap-2 rounded-ctl border border-line bg-surface p-2.5 text-[13px] sm:grid-cols-2">
                    <div>
                      <dt className="label-mech">{t('settings.license.ui.connectionCode.serverLabel')}</dt>
                      <dd className="mt-0.5 break-all font-mono font-medium" data-testid="connection-code-url">{parsedConn.url}</dd>
                    </div>
                    <div>
                      <dt className="label-mech">{t('settings.license.ui.connectionCode.fingerprintLabel')}</dt>
                      <dd className="mt-0.5 font-mono text-ink-2" data-testid="connection-code-fp-short">{shortAuthorityFingerprint(parsedConn.fingerprint)}</dd>
                    </div>
                  </dl>
                  <details className="text-[12px] text-ink-2" data-testid="connection-code-detail">
                    <summary className="cursor-pointer font-semibold hover:text-ink">{t('settings.license.ui.connectionCode.detailSummary')}</summary>
                    <p className="mt-1.5 label-mech">{t('settings.license.ui.connectionCode.fullFingerprintLabel')}</p>
                    <p className="mt-0.5 break-all rounded-ctl border border-line bg-surface px-2.5 py-2 font-mono text-[12px]" data-testid="connection-code-fp-full">
                      {formatAuthorityFingerprint(parsedConn.fingerprint)}
                    </p>
                  </details>
                  <p className="text-[12px] text-ink-3">{t('settings.license.ui.connectionCode.unrecognizedWarning')}</p>
                  <label className="flex items-start gap-2 text-[13px]">
                    <input
                      type="checkbox"
                      className="mt-0.5"
                      data-testid="connection-code-consent"
                      checked={connConsent}
                      onChange={(e) => setConnConsent(e.currentTarget.checked)}
                    />
                    <span>{t('settings.license.ui.connectionCode.consent')}</span>
                  </label>
                  <div className="flex flex-wrap gap-2">
                    <Button variant="primary" disabled={!connConsent || busy} onClick={() => void confirmConnectionCode()} data-testid="connection-code-confirm">
                      <Link2 className="size-4" />{t('settings.license.ui.connectionCode.confirmBtn')}
                    </Button>
                    <Button disabled={busy} onClick={cancelConnectionCode} data-testid="connection-code-cancel">
                      {t('settings.license.ui.connectionCode.cancelBtn')}
                    </Button>
                  </div>
                </div>
              )}
              <details className="w-full max-w-[520px] rounded-ctl border border-line px-4 py-2.5" data-testid="license-other-ways">
                <summary className="cursor-pointer text-[13px] font-semibold text-ink-2 hover:text-ink">{t('settings.license.ui.otherWays')}</summary>
                <div className="mt-3 flex flex-col items-start gap-2 text-[13px]">
                  <button type="button" className="text-info underline" onClick={() => openConnect('register')}>{t('settings.license.ui.connectBtn')}</button>
                  <button type="button" className="text-info underline" onClick={() => openConnect('activate')}>{t('settings.license.ui.activateWithCodeLink')}</button>
                  <button type="button" className="text-info underline" onClick={() => { setMessage(''); setOfflineOpen(true) }}>{t('settings.license.ui.noNetwork')}</button>
                </div>
              </details>
            </div>
          )}
        </div>

        {view === 'active' && used === 0 && (mode !== 'api' || ENROLLMENT_ISSUE_ROLES.has(admin?.role ?? '')) && (
          <div data-testid="license-active-next-step" className="flex flex-wrap items-center gap-3 border-t border-ok/30 bg-ok-soft px-5 py-3 text-[13px]">
            <Check className="size-4 shrink-0 text-ok" />
            <span className="min-w-0 flex-1 font-medium text-ink">{t('settings.license.ui.activeNextHint')}</span>
            <Link to="/enrollment" className="shrink-0">
              <Button size="sm" variant="primary" data-testid="license-add-first-device">{t('settings.license.ui.addFirstDevice')}</Button>
            </Link>
          </div>
        )}
        {justConnected && view === 'pending' && (
          <p role="status" data-testid="license-connected-pending-note" className="border-t border-line bg-safety-soft px-5 py-3 text-[13px] text-safety-ink">
            {t('settings.license.ui.connectedPendingHint')}
          </p>
        )}
        {(hasLicense || view === 'pending') && (
          <div className="grid border-t border-line md:grid-cols-3 md:divide-x md:divide-line">
            <div className="px-5 py-4">
              <MechLabel>{t('settings.license.ui.seatUsage')}</MechLabel>
              <div className="mt-2 flex items-baseline gap-1.5">
                <span className="font-display text-[32px] font-semibold leading-none">{hasLicense ? used : '—'}</span>
                <span className="text-[14px] text-ink-2">{hasLicense && seats > 0 ? `/ ${seats} ` : ''}{t('settings.license.ui.seatUnit')}</span>
              </div>
              <div className="mt-2.5 h-2 overflow-hidden rounded-full bg-sunken" role="progressbar" aria-valuemin={0} aria-valuemax={seats || 100} aria-valuenow={Math.min(used, seats || 100)}>
                <div className={cx('h-full rounded-full', view === 'active' ? (pct > 100 ? 'bg-danger' : 'bg-graphite') : 'bg-ink-3')} style={{ width: `${Math.min(pct, 100)}%` }} />
              </div>
              <p className="mt-1.5 text-[12px] text-ink-3">
                {hasLicense && seats > 0
                  ? used > seats
                    ? t('settings.license.ui.seatsOver', { over: used - seats, pct })
                    : t('settings.license.ui.seatsLeft', { free: seats - used, pct })
                  : t('settings.license.ui.noQuota')}
              </p>
            </div>
            <div className="border-t border-line px-5 py-4 md:border-t-0">
              <MechLabel>{t('settings.license.ui.edition')}</MechLabel>
              <p className="mt-2 font-display text-[32px] font-semibold capitalize leading-none">{hasLicense && license?.edition ? license.edition : '—'}</p>
              {hasLicense && license?.term && <p className="mt-2.5 text-[12px] text-ink-3">{t('settings.license.ui.term', { term: t('settings.license.ui.terms.' + license.term, { defaultValue: license.term }) })}</p>}
            </div>
            <div className="border-t border-line px-5 py-4 md:border-t-0">
              <MechLabel>{t('settings.license.ui.validity')}</MechLabel>
              <p className="mt-2 font-display text-[32px] font-semibold leading-none">{hasLicense && license?.expires_at ? fmtDate(license.expires_at) : '—'}</p>
              {hasLicense && days !== null && (
                <p className="mt-2.5 text-[12px] text-ink-3">
                  {view === 'revoked' ? t('settings.license.ui.notValid') : days >= 0 ? t('settings.license.ui.daysLeft', { count: days }) : t('settings.license.ui.expiredAgo', { count: -days })}
                </p>
              )}
              {split && view === 'active' && (
                <p className="mt-2 text-[12px] text-ink-2" data-testid="license-expiry-note">
                  {t('settings.license.ui.expiry.note', {
                    ending: split.ending.map(packageName).join(', '),
                    later: split.later.map((p) => p.expires_at
                      ? t('settings.license.ui.expiry.until', { name: packageName(p), date: fmtDate(p.expires_at) })
                      : t('settings.license.ui.expiry.forever', { name: packageName(p) })).join(', '),
                  })}
                </p>
              )}
            </div>
          </div>
        )}

        {license?.override_ignored && <p role="alert" className="border-t border-line bg-safety-soft px-5 py-3 text-sm text-safety-ink">{t('settings.license.overrideIgnored')}</p>}
        {license?.legacy_v1 && <p role="alert" className="border-t border-line bg-safety-soft px-5 py-3 text-sm text-safety-ink">{t('settings.license.legacyV1Warning')}</p>}
        {(license?.server_warning || legacyGrace) && <p role="alert" className="border-t border-line px-5 py-3 text-sm">{license?.server_warning ? t('settings.license.warning') : t('settings.license.ui.graceNote')}</p>}
        {license?.conversion_notice && !license.conversion_notice.acknowledged && (
          <div role="alert" data-testid="license-conversion-notice" className="flex flex-wrap items-start gap-3 border-t border-danger/30 bg-danger-soft px-5 py-3.5 text-[13px] text-danger">
            <AlertTriangle className="mt-0.5 size-4 shrink-0" />
            <div className="min-w-0 flex-1 space-y-1">
              <p className="font-semibold">{t('settings.license.ui.conversionNotice.title')}</p>
              <p>
                {license.conversion_notice.grace_forfeited_until
                  ? t('settings.license.ui.conversionNotice.body', {
                      expiredDate: fmtDate(license.conversion_notice.previous_expires_at),
                      graceUntil: fmtDate(license.conversion_notice.grace_forfeited_until),
                    })
                  : t('settings.license.ui.conversionNotice.bodyNoGrace', {
                      expiredDate: fmtDate(license.conversion_notice.previous_expires_at),
                    })}
              </p>
            </div>
            {canAckNotice && (
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void ackNotice()} data-testid="license-notice-ack-btn">
                {t('settings.license.ui.conversionNotice.ackBtn')}
              </Button>
            )}
          </div>
        )}
        {license?.over_capacity && view === 'active' && (
          <div role="alert" data-testid="license-over-capacity-note" className="flex flex-wrap items-center gap-3 border-t border-danger/30 bg-danger-soft px-5 py-3 text-[13px] text-danger">
            <AlertTriangle className="size-4 shrink-0" />
            <span className="min-w-0 flex-1">{t('settings.license.ui.reminders.overCapacity', { used, total: seats })}</span>
            <Link to="/devices" className="shrink-0">
              <Button size="sm" variant="secondary">{t('settings.license.ui.reminders.retireDevicesCta')}</Button>
            </Link>
          </div>
        )}
        {view === 'expired' && !license?.conversion_notice && (
          <div role="alert" data-testid="license-expired-note" className="flex flex-wrap items-center gap-3 border-t border-danger/30 bg-danger-soft px-5 py-3 text-[13px] text-danger">
            <AlertTriangle className="size-4 shrink-0" />
            <span className="min-w-0 flex-1">{t('settings.license.ui.reminders.expiredReadOnly')}</span>
          </div>
        )}
        {typeof license?.checkin_stale_days === 'number' && license.checkin_stale_days > 14 && (
          <p role="status" data-testid="license-stale-checkin" className="border-t border-line bg-safety-soft px-5 py-2.5 text-[13px] text-safety-ink">
            {t('settings.license.ui.reminders.checkinStale', { count: license.checkin_stale_days })}
          </p>
        )}
        {license?.checkin_never && hasLicense && serverUrl && (
          <p data-testid="license-never-checkin" className="border-t border-line bg-sunken/40 px-5 py-2 text-[12px] text-ink-3">
            {t('settings.license.ui.reminders.checkinNever')}
          </p>
        )}
        {license?.packages && license.packages.length > 0 && (
          <div className="border-t border-line px-5 py-4" data-testid="license-packages-section">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <h2 className="title-card">{t('settings.license.ui.packages.title')}</h2>
              <span className="text-[12px] text-ink-3">{t('settings.license.ui.packages.subtitle')}</span>
            </div>
            <div className="mt-2.5 overflow-x-auto">
              <table className="w-full text-left text-[13px]" data-testid="license-packages-table">
                <thead>
                  <tr className="border-b border-line text-[11px] uppercase tracking-wide text-ink-3">
                    <th className="py-2 pr-3 font-medium">{t('settings.license.ui.packages.columns.kind')}</th>
                    <th className="py-2 pr-3 font-medium">{t('settings.license.ui.packages.columns.seats')}</th>
                    <th className="py-2 pr-3 font-medium">{t('settings.license.ui.packages.columns.edition')}</th>
                    <th className="py-2 pr-3 font-medium">{t('settings.license.ui.packages.columns.expires')}</th>
                    <th className="py-2 font-medium">{t('settings.license.ui.packages.columns.status')}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {license.packages.map((p) => {
                    const isMarker = p.kind === 'edition'
                    const expLabel = p.term === 'perpetual'
                      ? (p.maintenance_until ? `${t('settings.license.ui.packages.perpetual')} (${fmtDate(p.maintenance_until)})` : t('settings.license.ui.packages.perpetual'))
                      : fmtDate(p.expires_at)
                    return (
                      <tr key={p.package_id} data-testid={`license-pkg-row-${p.kind}`}>
                        <td className="py-2 pr-3 font-medium">{t(`settings.license.ui.packages.kinds.${p.kind}`, { defaultValue: p.kind })}</td>
                        <td className="py-2 pr-3 font-mono">{isMarker ? t('settings.license.ui.packages.markerOnly') : p.seats}</td>
                        <td className="py-2 pr-3 capitalize">{p.edition}</td>
                        <td className="py-2 pr-3 text-ink-2">
                          {expLabel}
                          {p.counted && typeof p.days_left === 'number' ? ` (${t('settings.license.ui.packages.daysLeft', { count: p.days_left })})` : ''}
                        </td>
                        <td className="py-2">
                          <Badge tone={p.status === 'active' ? 'ok' : 'danger'}>
                            {t(`settings.license.ui.packages.status.${p.status}`, { defaultValue: p.status })}
                          </Badge>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          </div>
        )}
        {view === 'revoked' && (license?.revoked_reason || license?.revoked_at) && (
          <div className="border-t border-line px-5 py-3.5">
            <div role="alert" data-testid="license-revoked-reason" className="flex items-start gap-2.5 rounded-ctl border border-danger/30 bg-danger-soft px-4 py-2.5 text-[13px] text-danger">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <p className="min-w-0 leading-relaxed">
                {license?.revoked_reason ? (
                  <>
                    <strong className="font-semibold">{t('settings.license.ui.revokedReasonLabel')}:</strong>{' '}
                    “{license.revoked_reason}”{' '}
                  </>
                ) : (
                  <>{t('settings.license.ui.revokedReasonEmpty')}{' '}</>
                )}
                {t('settings.license.ui.revokedReasonHint')}
              </p>
            </div>
          </div>
        )}

        {needsAction && canManage && (
          <div className="border-t border-line px-5 py-4">
            <MechLabel>{t('settings.license.ui.todo')}</MechLabel>
            <ol className="mt-3 grid gap-4">
              <li className="flex gap-3">
                <span className="flex size-7 shrink-0 items-center justify-center rounded-full bg-graphite text-[13px] font-bold text-on-graphite">1</span>
                <div className="min-w-0">
                  <p className="text-[14px] font-semibold">{t(view === 'pending' ? 'settings.license.ui.step.tellOperator' : 'settings.license.ui.step.tellOperatorRenew')}</p>
                  <p className="text-[13px] text-ink-3">{t(view === 'pending' ? 'settings.license.ui.step.tellOperatorDesc' : 'settings.license.ui.step.tellOperatorRenewDesc')}</p>
                  {installId && (
                    <div className="mt-2 flex flex-wrap items-center gap-2">
                      <span className="sr-only">{t('settings.license.ui.installId')}</span>
                      <code className="rounded-ctl bg-sunken px-2 py-1 font-mono text-[13px]" title={installId} data-testid="license-install-id">{shortId}</code>
                      <Button size="sm" onClick={() => { void navigator.clipboard?.writeText(installId); setCopied(true); setTimeout(() => setCopied(false), 1500) }}>
                        {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}{copied ? t('settings.license.ui.copied') : t('settings.license.ui.copyId')}
                      </Button>
                    </div>
                  )}
                </div>
              </li>
              <li className="flex gap-3">
                <span className="flex size-7 shrink-0 items-center justify-center rounded-full border border-line-strong text-[13px] font-bold">2</span>
                <div>
                  <p className="text-[14px] font-semibold">{t(connected ? 'settings.license.ui.step.checkNow' : 'settings.license.ui.step.uploadOffline')}</p>
                  <p className="text-[13px] text-ink-3">{t(connected ? 'settings.license.ui.step.checkNowDesc' : 'settings.license.ui.step.uploadOfflineDesc')}</p>
                </div>
              </li>
            </ol>
          </div>
        )}

        {view !== 'none' && canManage && (
          <div className="border-t border-line bg-sunken/40 px-5 py-3 space-y-2.5">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
              {connected && (
                <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5" aria-live="polite">
                  <MechLabel>{t('settings.license.ui.lastChecked')}</MechLabel>
                  <span className="text-[13px] font-semibold" data-testid="license-last-checked">{lastAt ? fmtDateTime(lastAt) : t('settings.license.ui.neverChecked')}</span>
                  {(checkNote || resultText) && (
                    <Badge tone={checkNote?.tone ?? resultTone} className="h-auto min-h-[22px] whitespace-pre-line py-0.5 font-medium" data-testid="license-check-result">{checkNote?.text ?? resultText}</Badge>
                  )}
                </div>
              )}
              <div className="ml-auto flex flex-wrap items-center gap-x-4 gap-y-2">
                {connected ? (
                  <Button variant="primary" onClick={() => void checkNow()} disabled={checking || cooldown} data-testid="license-check-now">
                    <RefreshCw className={cx('size-4', checking && 'animate-spin')} />
                    {checking ? t('settings.license.ui.checking') : view === 'pending' ? t('settings.license.ui.checkAgainBtn') : t('settings.license.ui.checkNowBtn')}
                  </Button>
                ) : (
                  <button type="button" className={link} onClick={() => setPasteOpen(true)}>{t('settings.license.ui.connectBtn')}</button>
                )}
              </div>
            </div>
            <details className="text-[13px]" data-testid="license-other-ways-connected">
              <summary className="cursor-pointer font-semibold text-ink-2 hover:text-ink">{t('settings.license.ui.otherWays')}</summary>
              <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-2">
                <button type="button" className={link} onClick={() => { setMessage(''); setOfflineOpen(true) }}>{t('settings.license.ui.offlineBtn')}</button>
                {(view === 'revoked' || view === 'expired') && (
                  <button type="button" className={link} onClick={() => openConnect('activate')}>{t('settings.license.ui.activateBtn')}</button>
                )}
                {connected && (
                  <button type="button" className={link} onClick={() => openConnect(view === 'revoked' || view === 'expired' ? 'register' : 'switch')}>
                    {t(view === 'revoked' || view === 'expired' ? 'settings.license.ui.reconnectOrChangeServerBtn' : 'settings.license.ui.changeServerBtn')}
                  </button>
                )}
              </div>
            </details>
          </div>
        )}
        {message && !connectOpen && !offlineOpen && <p role="status" className="border-t border-line px-5 py-3 text-[13px]">{message}</p>}
      </Card>
      {view !== 'none' && view !== 'error' && canManage && serverUrl && (
        <p data-testid="license-auto-note" className="mt-3 rounded-card border border-line px-4 py-2.5 text-[12px] text-ink-3">{autoNoteText}</p>
      )}
      {canManage && (
        <>
          <LicenseConnectDialog open={connectOpen} busy={busy} error={connectOpen ? message : ''} installId={installId}
            serverUrl={serverUrl} initialMode={connectMode}
            onClose={() => setConnectOpen(false)} onRegister={register} onActivate={activateCode} onSwitch={switchServer}
            onOffline={() => { setConnectOpen(false); setOfflineOpen(true) }} />
          <LicenseOfflineDialog open={offlineOpen} busy={busy} base={base} serverUrl={serverUrl}
            message={offlineOpen ? message : ''} onClose={() => setOfflineOpen(false)} onFile={(f) => void importFile(f)} />
        </>
      )}
      {confirmDialog}
    </div>
  )
}
