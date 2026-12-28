import { useCallback, useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, ChevronLeft, ChevronRight, Loader2, Play, RefreshCw, Search, Smartphone } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, IconTile, Led, MechLabel } from '../../components/ui'
import { ApiError, dispatchDeviceCommand, fetchCertificates, fetchDevices, shortId, type ApiCertificates, type ApiDevice, type ApiDevicesPage } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useSession } from '../../app/AuthSession'
import { useTaxonomy } from '../../app/Taxonomy'
import { useToast } from '../../app/toast'
import { fmtAgo, fmtNum, platformLabel } from '../../lib/format'
import { newIdempotencyKey } from './LiveCommandsPanel'
import { EmptyState } from '../../components/EmptyState'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'

type State =
  | { k: 'loading' }
  | { k: 'error'; message: string; status?: number }
  | { k: 'ready'; page: ApiDevicesPage; offset: number }

/** Which path answered: the unauthenticated demo API or the session path. */
type Source = 'demo' | 'session' | null

const PAGE = 10

/**
 * Renders the real /v1/devices response. The mode badge and hint come from what the
 * server actually answered, never from a constant: the same panel is used against the
 * demo API and the authenticated one. Fields the backend does not send are shown as
 * unknown, never invented.
 */
export function LiveDevicesPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const { siteName, groupName } = useTaxonomy()
  const [state, setState] = useState<State>({ k: 'loading' })
  const [source, setSource] = useState<Source>(null)
  const [resumingId, setResumingId] = useState<string | null>(null)
  const canCommand = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin' || admin.role === 'helpdesk')
  // The mode string is shown exactly as the server sent it, never re-typed here.
  const [modeLabel, setModeLabel] = useState('')
  const [tokens, setTokens] = useState<string[]>([''])
  const [pageIndex, setPageIndex] = useState(0)
  const [certs, setCerts] = useState<ApiCertificates | null>(null)
  // Search by serial / model / id. Typing is debounced, and a new term starts again at
  // page 1 because page tokens are offsets into one specific result set.
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState('')
  // Devices retired but still waiting for their phone to lift its restrictions (ADR 0067).
  const [releasing, setReleasing] = useState<ApiDevice[]>([])
  useEffect(() => {
    const timer = setTimeout(() => {
      setQuery(search.trim())
      setTokens([''])
      setPageIndex(0)
    }, 300)
    return () => clearTimeout(timer)
  }, [search])

  const load = useCallback(async (token: string) => {
    setState({ k: 'loading' })
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 5000)
    try {
      const page = await fetchDevices(base, {
        pageSize: PAGE, pageToken: token, query, signal: controller.signal,
        // Only a listed origin may carry the session cookie (ADR 0022); the demo API
        // explicitly refuses credentials, so sending them there would fail CORS.
        credentials: mode === 'api' ? 'include' : 'omit',
      })
      setSource(page.mode ? 'demo' : 'session')
      setModeLabel(page.mode ?? '')
      setState({ k: 'ready', page, offset: pageIndex * PAGE })
    } catch (e) {
      if (e instanceof DOMException && e.name === 'AbortError') setState({ k: 'error', message: t('live.timeout') })
      else if (e instanceof TypeError) setState({ k: 'error', message: t('live.unreachable') })
      else if (e instanceof ApiError) setState({ k: 'error', message: formatUserError(e, t, 'live.failed'), status: e.status })
      else setState({ k: 'error', message: formatUserError(e, t, 'live.failed') })
    } finally {
      clearTimeout(timer)
    }
  }, [base, mode, pageIndex, query, t])

  useEffect(() => { void load(tokens[pageIndex] ?? '') }, [load, tokens, pageIndex])
  useEffect(() => {
    const c = new AbortController()
    fetchDevices(base, { releasing: true, pageSize: 50, credentials: mode === 'api' ? 'include' : 'omit', signal: c.signal })
      .then((page) => { if (!c.signal.aborted) setReleasing(page.devices) })
      .catch(() => { /* older servers answer 400 for releasing=true; the section stays hidden */ })
    return () => c.abort()
  }, [base, mode])

  const next = () => {
    if (state.k !== 'ready' || !state.page.next_page_token) return
    setTokens((prev) => { const copy = [...prev]; copy[pageIndex + 1] = state.page.next_page_token; return copy })
    setPageIndex((i) => i + 1)
  }
  useEffect(() => {
    if (!base) return
    const c = new AbortController()
    fetchCertificates(base, { credentials: mode === 'api' ? 'include' : 'omit', signal: c.signal })
      .then((v) => { if (!c.signal.aborted) setCerts(v) })
      .catch(() => { /* the demo API has no certificate route; the strip stays hidden */ })
    return () => c.abort()
  }, [base, mode])

  const prev = () => setPageIndex((i) => Math.max(0, i - 1))

  const resumeKioskQuick = async (deviceId: string) => {
    if (!canCommand || resumingId) return
    setResumingId(deviceId)
    try {
      await dispatchDeviceCommand(base, deviceId, { type: 'resume_kiosk' }, newIdempotencyKey(), { credentials: 'include' })
      toast({ tone: 'ok', title: t('device.resumeKioskQueued') })
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'device.resumeKioskError') })
    } finally {
      setResumingId(null)
    }
  }

  return (
    <Card className="mx-4 mb-4 shrink-0 overflow-hidden sm:mx-6">
      <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3 sm:px-5">
        {source === 'demo' && <Badge tone="warn">{modeLabel}</Badge>}
        <label className="flex h-10 w-full items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink sm:w-[320px]">
          <Search className="size-3.5 text-ink-3" aria-hidden />
          <input value={search} onChange={(e) => setSearch(e.target.value)} maxLength={64} spellCheck={false}
            placeholder={t('live.searchHint')} aria-label={t('live.search')} title={t('live.searchHint')}
            className="w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
        </label>
        <div className="ml-auto flex items-center gap-1.5">
          <Button size="sm" onClick={() => void load(tokens[pageIndex] ?? '')}><RefreshCw className="size-3.5" />{t('live.reload')}</Button>
          <Button size="sm" onClick={prev} disabled={pageIndex === 0} aria-label={t('live.previous')}><ChevronLeft className="size-3.5" /></Button>
          <span className="text-[13px] text-ink-2 tnum">{pageIndex + 1}</span>
          <Button size="sm" onClick={next} disabled={state.k !== 'ready' || !state.page.next_page_token} aria-label={t('live.next')}><ChevronRight className="size-3.5" /></Button>
        </div>
      </div>
      {certs && (certs.server_tls_not_after || certs.device_ca_not_after || typeof certs.live_credentials === 'number') &&
        ((typeof certs.expiring_soon === 'number' && certs.expiring_soon > 0) || (typeof certs.expired === 'number' && certs.expired > 0)) &&
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-4 py-2 text-[12px] text-ink-2 sm:px-5">
          {typeof certs.expiring_soon === 'number' && certs.expiring_soon > 0 && <Badge tone="warn">{t('live.certsExpiring', { count: certs.expiring_soon, days: certs.expiring_soon_days ?? 7 })}</Badge>}
          {typeof certs.expired === 'number' && certs.expired > 0 && <Badge tone="warn">{t('live.certsExpired', { count: certs.expired })}</Badge>}
        </div>}
      {state.k === 'loading' && (
        <div className="space-y-2 p-5" aria-busy="true">
          {[0, 1, 2].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}
        </div>
      )}
      {state.k === 'error' && (
        <div className="flex items-start gap-2 p-5 text-[13px] text-danger" role="alert">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>
            {state.message}
            {state.status === 401 && <span className="mt-1 block text-ink-2">{t('live.authRequired')}</span>}
          </span>
        </div>
      )}
      {state.k === 'ready' && (
        state.page.devices.length === 0 ? (
          search.trim() || pageIndex > 0
            ? <div className="p-8 text-center text-[13px] text-ink-3">{t('live.empty')}</div>
            : <EmptyState kind="devices" to="/enrollment" allowed={admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)} />
        ) : (
          <>
            <ul className="divide-y divide-line sm:hidden">
              {state.page.devices.map((d: ApiDevice) => (
                <li key={d.id} className="space-y-2 px-4 py-3.5">
                  <div className="flex items-start gap-3">
                    <IconTile><Smartphone className="size-5" /></IconTile>
                    <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="min-w-0 flex-1 hover:underline">
                      <span className="block truncate text-[14px] font-semibold text-ink">{d.name}</span>
                      <span className="block text-[13px] text-ink-3">{[siteName(d.site_id), groupName(d.group_id)].filter(Boolean).join(' · ') || platformLabel(d.platform)}</span>
                    </Link>
                    <Badge tone={d.connection_state === 'online' ? 'ok' : 'neutral'} className="shrink-0">
                      <Led tone={d.connection_state === 'online' ? 'online' : 'offline'} live={d.connection_state === 'online'} size={7} />
                      {t('conn.' + d.connection_state, { defaultValue: d.connection_state })}
                    </Badge>
                  </div>
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-ink-3">
                    <span>{platformLabel(d.platform)}</span>
                    <span>{d.last_seen_at ? fmtAgo(Date.parse(d.last_seen_at)) : t('live.unknown')}</span>
                    {d.ip_address && <span className="font-mono">{d.ip_address}</span>}
                    {d.control_available && <Badge tone="ok">{t('device.remoteView.controlAvailable')}</Badge>}
                    {d.platform === 'android' && d.kiosk_paused_until && Date.parse(d.kiosk_paused_until) > Date.now() && (
                      <>
                        <Badge tone="warn">{t('device.kioskPausedBadge')}</Badge>
                        {canCommand && (
                          <Button size="sm" disabled={resumingId === d.id} onClick={() => void resumeKioskQuick(d.id)}>
                            {resumingId === d.id ? <Loader2 className="size-3 animate-spin" /> : <Play className="size-3" />}
                            {resumingId === d.id ? t('device.resumingKioskBtn') : t('device.resumeKioskBtn')}
                          </Button>
                        )}
                      </>
                    )}
                  </div>
                </li>
              ))}
            </ul>
            <div className="hidden overflow-x-auto sm:block">
              <table className="w-full min-w-[640px] text-left text-[14px]">
                <thead>
                  <tr className="h-11 border-b border-line">
                    {(['device', 'platform', 'connection', 'network', 'lastSeen', 'site', 'group'] as const).map((k) => (
                      <th key={k} className="px-5 font-normal whitespace-nowrap first:pl-5"><MechLabel>{t('live.col.' + k)}</MechLabel></th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {state.page.devices.map((d: ApiDevice) => (
                    <tr key={d.id} className="h-16 border-b border-line transition-colors duration-[120ms] last:border-0 hover:bg-sunken/50">
                      <td className="px-5">
                        <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="group inline-flex items-center gap-3 py-2 hover:underline">
                          <IconTile size="sm"><Smartphone className="size-4" /></IconTile>
                          <span>
                            <span className="block text-[14px] font-semibold whitespace-nowrap">{d.name}</span>
                            <span className="block font-mono text-[12px] text-ink-3">{shortId(d.id)}</span>
                          </span>
                          <ChevronRight className="size-3.5 text-ink-3 opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
                        </Link>
                      </td>
                      <td className="px-5 text-ink-2">{platformLabel(d.platform)}</td>
                      <td className="px-5">
                        <span className="flex flex-wrap items-center gap-2">
                          <Badge tone={d.connection_state === 'online' ? 'ok' : 'neutral'}>
                            <Led tone={d.connection_state === 'online' ? 'online' : 'offline'} live={d.connection_state === 'online'} size={7} />
                            {t('conn.' + d.connection_state, { defaultValue: d.connection_state })}
                          </Badge>
                          {d.control_available && <Badge tone="ok">{t('device.remoteView.controlAvailable')}</Badge>}
                          {d.platform === 'android' && d.kiosk_paused_until && Date.parse(d.kiosk_paused_until) > Date.now() && (
                            <>
                              <Badge tone="warn">{t('device.kioskPausedBadge')}</Badge>
                              {canCommand && (
                                <Button
                                  size="sm"
                                  disabled={resumingId === d.id}
                                  onClick={() => void resumeKioskQuick(d.id)}
                                >
                                  {resumingId === d.id ? <Loader2 className="size-3 animate-spin" /> : <Play className="size-3" />}
                                  {resumingId === d.id ? t('device.resumingKioskBtn') : t('device.resumeKioskBtn')}
                                </Button>
                              )}
                            </>
                          )}
                        </span>
                      </td>
                      <td className="px-5 text-[13px] text-ink-2">
                        <span className="block font-mono">{d.ip_address ?? '—'}</span>
                        {d.wifi_ssid && <span className="block text-ink-3">{d.wifi_ssid === '<unknown ssid>' ? t('device.ssidUnknown') : d.wifi_ssid}</span>}
                      </td>
                      <td className="px-5 text-[13px] whitespace-nowrap text-ink-2 tnum">{d.last_seen_at ? fmtAgo(Date.parse(d.last_seen_at)) : t('live.unknown')}</td>
                      <td className="px-5 text-[13px] text-ink-2"><span title={d.site_id}>{siteName(d.site_id)}</span></td>
                      <td className="px-5 text-[13px] text-ink-2"><span title={d.group_id}>{groupName(d.group_id)}</span></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )
      )}
      {state.k === 'ready' && (
        <div className="flex items-center gap-3 border-t border-line px-5 py-2.5 text-[12px] text-ink-3">
          <span className="tnum">{t('live.showing', { n: fmtNum(state.page.devices.length) })}</span>
          {state.page.next_page_token && <span className="ml-auto">{t('live.more')}</span>}
        </div>
      )}
      {releasing.length > 0 && (
        <section data-testid="releasing-devices" className="border-t border-line bg-sunken/40 px-5 py-3">
          <div className="flex items-center gap-2">
            <h2 className="title-card">{t('live.releasing.title')}</h2>
            <Badge tone="warn">{releasing.length}</Badge>
          </div>
          <p className="mt-1 text-[12px] text-ink-3">{t('live.releasing.hint')}</p>
          <ul className="mt-2 divide-y divide-line">
            {releasing.map((d) => (
              <li key={d.id} className="flex flex-wrap items-center gap-2 py-2 text-[13px]">
                <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="font-semibold hover:underline">{d.name}</Link>
                <span className="text-[12px] text-ink-3">{siteName(d.site_id)} · {groupName(d.group_id)}</span>
                <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="ml-auto text-[12px] text-ink-2 hover:underline">{t('live.releasing.open')}</Link>
              </li>
            ))}
          </ul>
        </section>
      )}
    </Card>
  )
}
