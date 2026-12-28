import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link, useParams } from '@tanstack/react-router'
import { AnimatePresence, motion } from 'motion/react'
import {
  Archive, ArrowLeft, ArrowRightLeft, BellRing, Check, Copy, Eye, Loader2, Lock, MessageSquare, Play, RefreshCw, RotateCcw, Trash2, TriangleAlert, UserRound, X, Zap, Power, Smartphone,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, BatteryGauge, Button, Card, Led, IconTile, MechLabel, Segmented, cx, tabCls, tabListCls } from '../../components/ui'
import { KV, SignalBars } from '../../components/ui2'
import {
  NOW, deviceApps, deviceById, deviceCommands, deviceCustody, groupById, operatorById, policyById, siteById,
  type Command, type Device, type Session,
} from '../../mock/data'
import { fmtAgo, fmtDate, fmtDateTime, fmtDay, fmtTime } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { ApiError, dispatchDeviceCommand, fetchDevice, resolveApiBase, retireDevice, type ApiCommand, type ApiDeviceDetail } from '../../lib/api'
import { formatRuleApplyReason, formatUserError } from '../../lib/errors'
import { policyVersionLabel, releaseView } from '../../lib/releaseState'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { InstalledAppsPanel } from './InstalledAppsPanel'
import { useSession } from '../../app/AuthSession'
import { useTaxonomy } from '../../app/Taxonomy'
import { LiveCommandsPanel, newIdempotencyKey } from './LiveCommandsPanel'
import { LiveLocationPanel } from './LiveLocationPanel'
import { MoveGroupModal } from './MoveGroupModal'
import { ReleaseDeviceModal } from './ReleaseDeviceModal'
import { RemoteViewModal } from './RemoteViewModal'
import { CommandSummary } from './CommandSummary'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

type Tab = 'overview' | 'apps' | 'policy' | 'custody' | 'commands' | 'danger'
const TABS: Tab[] = ['overview', 'apps', 'policy', 'custody', 'commands', 'danger']

type Source = 'sample' | 'live'

export function DeviceDetail() {
  const { t } = useTranslation()
  const { mode } = useSession()
  const { deviceId } = useParams({ from: '/devices/$deviceId' })
  const apiBase = useMemo(resolveApiBase, [])
  const d = deviceById[deviceId]
  const [tab, setTab] = useState<Tab>('overview')
  const [source, setSource] = useState<Source>(apiBase ? 'live' : 'sample')
  useEffect(() => setTab('overview'), [deviceId])

  if (mode === 'api') {
    return <LiveDevice deviceId={deviceId} base={apiBase} source="live" onSource={setSource} />
  }

  // A UUID opened from the live list has no sample row; live mode fetches the server's
  // single-device read model and command history. Sample mode never invents live facts.
  if (!d) {
    if (!apiBase || source === 'sample') return <div className="p-10 text-ink-3">{t('device.notFound')}</div>
    return <LiveDevice deviceId={deviceId} base={apiBase} source={source} onSource={setSource} />
  }
  if (source === 'live') return <LiveDevice deviceId={deviceId} base={apiBase} source={source} onSource={setSource} />
  return (
    <div className="pb-10">
      <Header d={d} source={source} onSource={setSource} />
      <div className="sticky top-0 z-10 bg-paper px-4 py-2 sm:px-6">
        <div role="tablist" className={cx(tabListCls, 'flex w-full')}>
          {TABS.map((k) => (
            <button key={k} role="tab" aria-selected={tab === k} onClick={() => setTab(k)}
              className={cx(tabCls(tab === k), k === 'danger' && 'ml-auto')}>
              <span className={cx(k === 'danger' && 'text-danger')}>{t('device.tabs.' + k)}</span>
            </button>
          ))}
        </div>
      </div>
      <AnimatePresence mode="wait" initial={false}>
        <motion.div key={tab + d.id} initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }} className="px-4 pt-5 sm:px-6">
          {tab === 'overview' && <OverviewTab d={d} />}
          {tab === 'apps' && <AppsTab d={d} />}
          {tab === 'policy' && <PolicyTab d={d} />}
          {tab === 'custody' && <CustodyTab d={d} />}
          {tab === 'commands' && <CommandsTab d={d} />}
          {tab === 'danger' && <DangerTab d={d} />}
        </motion.div>
      </AnimatePresence>
    </div>
  )
}

/* ── Header ─────────────────────────────────────────────────────────── */
function Header({ d, source, onSource }: { d: Device; source: Source; onSource: (v: Source) => void }) {
  const { t } = useTranslation()
  const toast = useToast()
  const g = groupById[d.groupId]
  const statusNote = d.status === 'online' ? t('status.compliant') : d.status === 'offline' ? t('status.offline') + ' · ' + fmtAgo(d.lastSeen) : t('issue.' + d.issues[0])
  const act = (k: string) => toast({ tone: d.status === 'offline' ? 'info' : 'ok', title: t('device.cmdType.' + (k === 'sync' ? 'policy' : k), { arg: policyById[d.policyId].name }) + ' → ' + d.id, body: d.status === 'offline' ? t('devices.willApply') : undefined })
  return (
    <div className="px-4 pt-5 pb-5 sm:px-6" data-spot="device">
      <Link to="/devices" className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 hover:text-ink"><ArrowLeft className="size-3.5" />{t('device.back')}</Link>
      <div className="mt-3 flex flex-wrap items-start gap-5">
        <div className="min-w-0">
          <div className="flex items-center gap-3">
            <AssetTag id={d.id} className="text-[15px]" />
            <span className={cx('inline-flex items-center gap-2 rounded-tile border px-2 py-1 text-[13px] font-semibold',
              d.status === 'online' ? 'border-ok/30 bg-ok-soft text-ok' : d.status === 'warning' ? 'border-safety/50 bg-safety-soft text-safety-ink' : d.status === 'danger' ? 'border-danger/30 bg-danger-soft text-danger' : 'border-line-strong bg-sunken text-ink-2')}>
              <Led tone={d.status} live={d.status === 'online'} size={7} />{statusNote}
            </span>
          </div>
          <h1 className="title-page mt-2.5">{d.model}</h1>
          <p className="mt-1.5 text-[14px] text-ink-3">
            {siteById[d.siteId].name} · {g.name} · <span className="font-mono text-[13px]">Android {d.android}</span> · {t('mode.' + d.mode)}
          </p>
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <Segmented label={t('live.toggle')} value={source} onChange={onSource}
            options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />
          <Button onClick={() => act('lock')}><Lock className="size-4" />{t('device.actions.lock')}</Button>
          <Button onClick={() => act('reboot')}><RotateCcw className="size-4" />{t('device.actions.reboot')}</Button>
          <Button onClick={() => act('locate')}><BellRing className="size-4" />{t('device.actions.locate')}</Button>
          <Button onClick={() => act('message')}><MessageSquare className="size-4" />{t('device.actions.message')}</Button>
          <Button variant="primary" disabled={d.status === 'offline'}><Eye className="size-4" />{t('device.actions.remote')}</Button>
        </div>
      </div>
    </div>
  )
}

/** Live detail uses only fields the server actually stores; model is intentionally omitted. */
function LiveDevice({ deviceId, base, source, onSource }: {
  deviceId: string
  base: string | null
  source: Source
  onSource: (v: Source) => void
}) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const { siteName, groupName } = useTaxonomy()
  const [detail, setDetail] = useState<{ k: 'loading' } | { k: 'error'; message: string; gone?: boolean } | { k: 'ready'; device: ApiDeviceDetail }>({ k: 'loading' })
  const [remoteOpen, setRemoteOpen] = useState(false)
  const remoteLocked = useLocked('remote_view')
  const [moveOpen, setMoveOpen] = useState(false)
  const [releaseOpen, setReleaseOpen] = useState(false)
  const [resumingKiosk, setResumingKiosk] = useState(false)
  const [retiringNow, setRetiringNow] = useState(false)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const [liveCommands, setLiveCommands] = useState<ApiCommand[]>([])
  const [summaryRevision, setSummaryRevision] = useState(0)
  const [commandsRevision, setCommandsRevision] = useState(0)
  const locationFocusRef = useRef<HTMLDivElement | null>(null)
  const canRemote = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin' || admin.role === 'helpdesk')
  const canManage = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin' || admin.role === 'helpdesk')
  const canCommand = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin' || admin.role === 'helpdesk')
  const canRetire = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin')
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'
  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    // A reload refreshes in place: the page stays on screen while the fetch runs, and
    // only a first load (nothing on screen yet) shows the loading state.
    setDetail((prev) => (prev.k === 'ready' ? prev : { k: 'loading' }))
    try {
      const d = await fetchDevice(base, deviceId, { credentials, signal })
      if (!signal?.aborted) setDetail({ k: 'ready', device: d })
    } catch (e) {
      if (!signal?.aborted) setDetail((prev) => (prev.k === 'ready' ? prev : { k: 'error', message: formatUserError(e, t, 'device.liveDetailError'), gone: e instanceof ApiError && e.status === 404 }))
    }
  }, [base, deviceId, credentials])
  useEffect(() => {
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load])
  const d = detail.k === 'ready' ? detail.device : null
  const release = d ? releaseView(d, t) : null
  const kioskPausedUntilMs = d?.platform === 'android' && d.retired_at == null && d.kiosk_paused_until
    ? Date.parse(d.kiosk_paused_until)
    : NaN
  const kioskPaused = Number.isFinite(kioskPausedUntilMs) && kioskPausedUntilMs > Date.now()
  const resumePending = resumingKiosk || liveCommands.some((c) => c.type === 'resume_kiosk' && (c.status === 'queued' || c.status === 'sent'))

  const handleResumeKiosk = async () => {
    if (!base || !d || !canCommand || resumePending) return
    setResumingKiosk(true)
    try {
      await dispatchDeviceCommand(base, d.id, { type: 'resume_kiosk' }, newIdempotencyKey(), { credentials })
      toast({ tone: 'ok', title: t('device.resumeKioskQueued') })
      setSummaryRevision((n) => n + 1)
      setCommandsRevision((n) => n + 1)
      await load()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'device.resumeKioskError') })
    } finally {
      setResumingKiosk(false)
    }
  }

  const handleRetireNowWithoutWipe = async () => {
    if (!base || !d || !canRetire || retiringNow) return
    if (!(await askConfirm(t('device.retireNowConfirm', { name: d.name }), { danger: true, title: t('device.releaseBtn'), confirmLabel: t('device.releaseBtn') }))) return
    setRetiringNow(true)
    try {
      const out = await retireDevice(base, d.id, { credentials })
      toast({
        tone: 'ok',
        title: out.release_state === 'pending' ? t('device.retirePending') : t('device.retireDone', { commands: out.commands_cancelled, shifts: out.shifts_closed }),
      })
      setSummaryRevision((n) => n + 1)
      await load()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'device.retireError') })
    } finally {
      setRetiringNow(false)
    }
  }
  return (
    <div className="pb-10">
      <div className="px-4 pt-5 pb-5 sm:px-6" data-spot={d ? 'device' : undefined}>
        <div className="flex flex-wrap items-center gap-2">
          <Link to="/devices" className="inline-flex items-center gap-1.5 text-[13px] text-ink-3 hover:text-ink"><ArrowLeft className="size-3.5" />{t('device.back')}</Link>
          <div className="ml-auto flex flex-wrap items-center gap-2">
            {d && canRemote && d.retired_at == null && (
              <Button size="sm" variant="primary" disabled={remoteLocked || d.connection_state === 'offline'} onClick={() => setRemoteOpen(true)}>
                <Eye className="size-4" />{t('device.actions.remote')}
              </Button>
            )}
            {d && base && canManage && d.retired_at == null && (
              <Button size="sm" onClick={() => setMoveOpen(true)}>
                <ArrowRightLeft className="size-3.5" />{t('device.moveGroupBtn')}
              </Button>
            )}
            {d && base && (canCommand || canRetire) && d.retired_at == null && (
              <Button size="sm" variant="danger" onClick={() => setReleaseOpen(true)}>
                <Archive className="size-3.5" />{t('device.releaseBtn')}
              </Button>
            )}
            {d && <Button size="sm" onClick={() => { void load(); setSummaryRevision((n) => n + 1) }}>{t('live.reload')}</Button>}
            {mode !== 'api' && (
              <Segmented label={t('live.toggle')} value={source} onChange={onSource}
                options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />
            )}
          </div>
        </div>
        {d && canRemote && d.retired_at == null && <EditionNotice feature="remote_view" className="mt-3" />}
        <Card className="mt-4 flex items-start gap-3 p-4 sm:gap-4 sm:p-5">
          <IconTile tone={d?.connection_state === 'online' ? 'ok' : 'neutral'}><Smartphone className="size-5" /></IconTile>
          <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <MechLabel>{t('device.liveDetailTitle')}</MechLabel>
          {release
            ? <span data-testid="release-state"><Badge tone={d?.release_state === 'pending' ? 'warn' : 'neutral'}>{release}</Badge></span>
            : <>
                {d && <Badge tone={d.connection_state === 'online' ? 'ok' : 'neutral'}>{t('status.' + d.connection_state, { defaultValue: d.connection_state })}</Badge>}
                {d?.control_available && <Badge tone="ok">{t('device.remoteView.controlAvailable')}</Badge>}
              </>}
          {kioskPaused && <Badge tone="warn">{t('device.kioskPausedBadge')}</Badge>}
        </div>
        <h1 className="mt-2 break-all font-mono text-[22px] leading-tight font-semibold">{d?.name ?? deviceId}</h1>
        {d && (
          <p className="mt-1 text-[14px] text-ink-3" data-testid="live-device-placement">
            {[d.site_id ? siteName(d.site_id) : null, groupName(d.group_id)].filter(Boolean).join(' · ')}
          </p>
        )}
          </div>
        </Card>
        {kioskPaused && (
          <div
            role="status"
            data-testid="kiosk-paused-banner"
            className="mt-3 flex flex-wrap items-center gap-3 rounded-card border border-safety/50 bg-safety-soft px-4 py-2.5 text-[13px] text-safety-ink"
          >
            <TriangleAlert className="size-4 shrink-0" aria-hidden />
            <span className="font-medium">
              {t('device.kioskPausedBanner', {
                minutes: Math.max(1, Math.ceil((kioskPausedUntilMs - Date.now()) / 60_000)),
                time: fmtTime(kioskPausedUntilMs),
              })}
            </span>
            {canCommand && base && (
              <Button
                size="sm"
                variant="primary"
                className="ml-auto"
                disabled={resumePending}
                onClick={() => void handleResumeKiosk()}
              >
                {resumePending ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5" />}
                {resumePending ? t('device.resumingKioskBtn') : t('device.resumeKioskBtn')}
              </Button>
            )}
          </div>
        )}
        {detail.k === 'loading' && <p className="mt-2 text-[13px] text-ink-3">{t('device.liveLoading')}</p>}
        {detail.k === 'error' && !detail.gone && <p role="alert" className="mt-2 text-[13px] text-danger">{detail.message}</p>}
        {detail.k === 'error' && detail.gone && (
          <div role="alert" data-spot="device" className="mt-3 rounded-card border border-line bg-sunken px-4 py-3 text-[13px] text-ink-2">
            <p className="font-semibold text-ink">{t('notifications.gone')}</p>
            <Link to="/devices" className="mt-1 inline-block font-semibold text-info hover:underline">{t('notifications.toList')}</Link>
          </div>
        )}
        {d && <Card className="mt-4 grid grid-cols-1 gap-x-6 gap-y-4 p-4 text-[14px] min-[360px]:grid-cols-2 sm:p-5 lg:grid-cols-4 [&>span]:min-w-0 [&>span]:break-words [&>span]:text-[13px] [&>span]:text-ink-3 [&>span>span.font-mono]:mt-0.5 [&>span>span.font-mono]:block [&>span>span.font-mono]:text-[14px] [&>span>span.font-mono]:text-ink">
          <span>{t('device.serial')}: <span className="font-mono">{d.serial_number ?? '—'}</span></span>
          <span>{t('device.platform')}: <span className="font-mono">{d.platform}</span></span>
          {(d.manufacturer || d.model) && <span>{t('device.hardware')}: <span className="font-mono">{[d.manufacturer, d.model].filter(Boolean).join(' ')}</span></span>}
          <span>{t('device.android')}: <span className="font-mono">{d.os_version ? `${d.os_version}${d.sdk_int != null ? ` (SDK ${d.sdk_int})` : ''}` : '—'}</span></span>
          {d.security_patch && <span>{t('device.patch')}: <span className="font-mono">{d.security_patch}</span></span>}
          {d.imei && <span>{t('device.imei')}: <span className="font-mono">{d.imei}</span></span>}
          {d.meid && <span>{t('device.meid')}: <span className="font-mono">{d.meid}</span></span>}
          {d.wifi_mac && <span>{t('device.mac')}: <span className="font-mono">{d.wifi_mac}</span></span>}
          {d.wifi_ssid && <span>{t('device.ssid')}: <span className="font-mono">{d.wifi_ssid === '<unknown ssid>' ? t('device.ssidUnknown') : d.wifi_ssid}</span></span>}
          {d.ip_address && <span>{t('device.ip')}: <span className="font-mono">{d.ip_address}</span></span>}
          {(d.carrier || d.signal_dbm != null) && <span>{t('device.carrier')}: <span className="font-mono">{[d.carrier, d.signal_dbm != null ? `${d.signal_dbm} dBm` : null].filter(Boolean).join(' · ')}</span></span>}
          <span>{t('device.battery')}: <span className="font-mono">{d.battery_percent == null ? '—' : d.battery_percent + '%'}{d.battery_cycle_count != null ? ` · ${t('device.cycles', { n: d.battery_cycle_count })}` : ''}</span></span>
          <span>{t('device.agent')}: <span className="font-mono">{d.agent_version ?? '—'}</span></span>
          <span>{t('device.policySeen')}: <span className="font-mono">{policyVersionLabel(d.policy_version_seen) ?? t('device.noPolicy')}</span></span>
          <span>{t('device.policyApplied')}: <span className="font-mono">{policyVersionLabel(d.applied_policy_version) ?? (policyVersionLabel(d.policy_version_seen) ? t('device.policyNotApplied') : t('device.noPolicy'))}</span>
            {kioskPaused && d.policy_apply_state === 'applied'
              ? <Badge tone="warn">{t('device.kioskPausedBadge')}</Badge>
              : d.policy_apply_state && <Badge tone={d.policy_apply_state === 'applied' ? 'ok' : d.policy_apply_state === 'partial' ? 'warn' : d.policy_apply_state === 'failed' ? 'danger' : 'neutral'}>{t('device.policyApplyState.' + d.policy_apply_state, { defaultValue: d.policy_apply_state })}</Badge>}
          </span>
          <span>{t('device.lastSeen')}: <span className="font-mono">{d.last_seen_at ? fmtAgo(Date.parse(d.last_seen_at)) : '—'}</span></span>
          {d.current_shift ? (
            <span>{t('device.currentHolder')}: <span className="font-mono">{d.current_shift.employee_id}</span>
              {d.current_shift.name && <span> · {d.current_shift.name}</span>}
              <span className="text-ink-3"> · {t('device.since', { time: fmtDateTime(Date.parse(d.current_shift.started_at)) })}</span>
            </span>
          ) : d.holder_present ? (
            // The role lacks custody.read: the server confirms a holder exists but hides
            // the identity (ADR 0047). Show the fact, never a placeholder ID.
            <span>{t('device.currentHolder')}: {t('device.holderHidden')}</span>
          ) : (
            <span>{t('device.noHolder')}</span>
          )}
        </Card>}
        {base && d?.platform === 'android' && <InstalledAppsPanel key={`${d.id}:${d.group_id}:${summaryRevision}`} base={base} device={d} />}
        {d && d.credential_kind === 'mtls-cert' &&
          <div className="mt-4 rounded-card border border-line bg-surface px-4 py-3 text-[13px] text-ink-2" aria-label={t('device.identityTitle')}>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
              <span className="font-medium text-ink">{t('device.identityTitle')}</span>
              <span>{t('device.identityKind')}: <span className="font-mono">mTLS</span></span>
              <span>{t('device.identityExpires')}: <span className="font-mono">{d.credential_not_after ? fmtAgo(Date.parse(d.credential_not_after)) : '—'}</span></span>
              {d.credential_key_level && <span>{t('device.identityKeyLevel')}: <Badge tone={d.credential_key_level === 'software' ? 'warn' : 'ok'}>{t('device.identityLevel.' + d.credential_key_level, { defaultValue: d.credential_key_level })}</Badge></span>}
            </div>
            {d.credential_attestation && d.credential_attestation.security_level &&
              <div className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1">
                <span>{t('device.identityAttested')}: <Badge tone="ok">{t('device.identityLevel.' + d.credential_attestation.security_level, { defaultValue: d.credential_attestation.security_level })}</Badge></span>
                {typeof d.credential_attestation.verified_boot_state === 'number' &&
                  <span>{t('device.identityBoot')}: {d.credential_attestation.verified_boot_state === 0 ? t('device.identityBootVerified') : t('device.identityBootState', { v: d.credential_attestation.verified_boot_state })}</span>}
              </div>}
          </div>}
        {d && d.policy_rule_status && d.policy_rule_status.some((r) => r.state !== 'applied' || r.rule === 'kiosk') &&
          <ul className="mt-3 space-y-1.5" aria-label={t('device.policyRuleIssues')}>
            {d.policy_rule_status.filter((r) => r.state !== 'applied' || r.rule === 'kiosk').map((r, i) => {
              // A PIN pause releases the phone while the agent still reports the rule applied.
              const paused = kioskPaused && r.rule === 'kiosk' && r.state === 'applied'
              const badgeTone = paused || r.state === 'waiting' ? 'warn' : r.state === 'applied' ? 'ok' : 'danger'
              const ledTone = paused || r.state === 'waiting' ? 'warning' : r.state === 'applied' ? 'online' : 'danger'
              const textCls = paused || r.state === 'waiting' ? 'text-safety-ink' : r.state === 'applied' ? 'text-ok' : 'text-danger'
              const label = paused ? t('device.kioskRulePaused') : r.rule === 'kiosk' && r.state === 'waiting'
                ? t('device.kioskRuleWaiting')
                : t('device.policyRuleState.' + r.state, { defaultValue: r.state })
              return (
                <li key={i} className={`flex flex-wrap items-center gap-2 text-[12px] ${textCls}`}>
                  <Led tone={ledTone} size={6} />
                  <span className="font-mono font-semibold">{r.rule}</span>
                  <Badge tone={badgeTone}>{label}</Badge>
                  {r.reason && <span className="text-[11px]" title={r.reason}>{formatRuleApplyReason(r.reason, t)}</span>}
                </li>
              )
            })}
          </ul>}
        {d && base && (
          <div ref={locationFocusRef} tabIndex={-1} className="outline-none" data-spot="location">
            <LiveLocationPanel base={base} deviceId={deviceId} credentials={credentials} />
          </div>
        )}
      </div>
      {base && <CommandSummary base={base} refreshKey={summaryRevision} />}
      {base && d?.retired_at == null && (
        <LiveCommandsPanel
          base={base}
          deviceId={deviceId}
          platform={d?.platform}
          readOnly={mode === 'api' && !canCommand}
          refreshKey={commandsRevision}
          onChanged={() => { void load(); setSummaryRevision((n) => n + 1) }}
          onCommandsLoaded={setLiveCommands}
        />
      )}
      {base && d?.retired_at != null && (
        <div role="status" className="mx-4 mb-4 space-y-2 rounded-card border border-line bg-sunken px-4 py-3 text-[13px] text-ink-2 sm:mx-6">
          <div className="flex items-center gap-2 font-semibold text-ink"><Archive className="size-4" aria-hidden />{t('device.retiredTitle')}</div>
          {d.release_state === 'pending' && <p data-testid="release-pending-note">{t('device.releasePendingNote')}</p>}
          <p>{t('device.retiredBody', { context: d.platform, time: fmtDateTime(Date.parse(d.retired_at)) })}</p>
          <p className="rounded-ctl border border-line bg-surface px-3 py-2 text-[13px] text-ink-2" data-testid="retired-reprovision-hint">
            {t('device.retiredReprovisionHint', { context: d.platform })}
          </p>
        </div>
      )}
      {base && d && d.retired_at == null && d.retire_on_wipe && (
        <div
          role="status"
          data-testid="retire-on-wipe-banner"
          className="mx-4 mb-4 flex flex-wrap items-center gap-3 rounded-card border border-danger/30 bg-danger-soft px-4 py-3 text-[13px] text-danger sm:mx-6"
        >
          <TriangleAlert className="size-4 shrink-0" aria-hidden />
          <span className="min-w-0 flex-1">{t(liveCommands?.some((c) => c.type === 'wipe' && c.status === 'succeeded') ? 'commands.wipeStatus.receivedNote' : 'device.retireOnWipeBanner')}</span>
          {canRetire && (
            <Button size="sm" variant="danger" disabled={retiringNow} onClick={() => void handleRetireNowWithoutWipe()}>
              {retiringNow ? <Loader2 className="size-3.5 animate-spin" /> : <Archive className="size-3.5" />}
              {t('device.retireNowWithoutWipeBtn')}
            </Button>
          )}
        </div>
      )}
      {base && d && d.retired_at == null && canRetire && (
        <Card className="mx-4 mb-4 overflow-hidden sm:mx-6">
          <div className="flex items-center gap-2 border-b border-line bg-sunken px-4 py-2.5 sm:px-5">
            <Archive className="size-4 text-ink-3" aria-hidden />
            <MechLabel>{t('device.releaseModal.title')}</MechLabel>
          </div>
          <div className="space-y-3 p-4 text-[13px] text-ink-2 sm:p-5">
            <p>{t('device.liveRetireBody', { context: d.platform })}</p>
            {d.platform === 'android' && (
              <p role="note" className="rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[13px] text-safety-ink" data-testid="retire-phone-note">
                {t('device.liveRetirePhoneNote')}
              </p>
            )}
            <p className="rounded-ctl border border-line bg-sunken px-3 py-2 text-[13px] text-ink-2" data-testid="retire-reprovision-guidance">
              {t('device.retiredReprovisionHint', { context: d.platform })}
            </p>
            <div>
              <Button variant="danger" onClick={() => setReleaseOpen(true)}>
                <Archive className="size-4" />{t('device.releaseBtn')}
              </Button>
            </div>
          </div>
        </Card>
      )}
      {confirmDialog}
      {!base && <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
      {remoteOpen && base && d && (
        <RemoteViewModal
          base={base}
          deviceId={deviceId}
          deviceLabel={d.serial_number ?? d.name ?? deviceId}
          controlAvailable={d.control_available === true}
          credentials={credentials}
          onClose={() => { setRemoteOpen(false); void load(); setSummaryRevision((n) => n + 1); setCommandsRevision((n) => n + 1) }}
        />
      )}
      {moveOpen && base && d && (
        <MoveGroupModal
          base={base}
          device={d}
          credentials={credentials}
          onClose={() => setMoveOpen(false)}
          onMoved={(updated) => {
            setDetail({ k: 'ready', device: updated })
            setSummaryRevision((n) => n + 1)
          }}
        />
      )}
      {releaseOpen && base && d && (
        <ReleaseDeviceModal
          base={base}
          device={d}
          credentials={credentials}
          canRetire={canRetire}
          canCommand={canCommand}
          onClose={() => setReleaseOpen(false)}
          onRetired={() => { void load(); setSummaryRevision((n) => n + 1); setCommandsRevision((n) => n + 1) }}
          onCommandDispatched={(kind) => {
            void load()
            setSummaryRevision((n) => n + 1)
            setCommandsRevision((n) => n + 1)
            if (kind === 'lock') {
              setTimeout(() => locationFocusRef.current?.focus(), 50)
            }
          }}
        />
      )}
    </div>
  )
}

/* ── Overview ───────────────────────────────────────────────────────── */
function OverviewTab({ d }: { d: Device }) {
  const { t } = useTranslation()
  const holder = d.holderId ? operatorById[d.holderId] : null
  const storagePct = d.storageUsed / d.storageTotal
  const health = { good: 'ok', fair: 'warn', poor: 'danger' } as const
  return (
    <div className="grid gap-4 xl:grid-cols-[1fr_1fr_380px]">
      <div className="space-y-4">
        <Card className="p-5">
          <SectionTitle>{t('device.health')}</SectionTitle>
          <div className="mt-4 grid grid-cols-[repeat(auto-fit,minmax(150px,1fr))] gap-5">
            <div>
              <MechLabel>{t('device.battery')}</MechLabel>
              <div className="mt-1.5 flex flex-wrap items-center gap-2">
                <span className="font-display text-[40px] leading-none font-semibold tnum">{d.battery}<span className="text-[22px] text-ink-3">%</span></span>
                {d.charging && <Badge tone="warn"><Zap className="size-3" />{t('device.charging')}</Badge>}
              </div>
              <div className="mt-2"><BatteryGauge level={d.battery} /></div>
            </div>
            <div>
              <MechLabel>{t('device.storage')}</MechLabel>
              <div className="mt-1.5 font-display text-[40px] leading-none font-semibold whitespace-nowrap tnum">{d.storageUsed}<span className="text-[22px] text-ink-3"> / {d.storageTotal} GB</span></div>
              <div className="mt-3 h-2 overflow-hidden rounded-full bg-sunken">
                <div className={cx('h-full', storagePct > 0.9 ? 'bg-danger' : storagePct > 0.75 ? 'bg-safety' : 'bg-ok')} style={{ width: storagePct * 100 + '%' }} />
              </div>
            </div>
          </div>
          <div className="mt-5 border-t border-line pt-1">
            <KV rows={[
              [t('device.batteryHealth'), <Badge tone={health[d.batteryHealth]}>{t('device.' + d.batteryHealth)}</Badge>],
              [t('device.lastSeen'), <span className="font-mono text-[13px]">{fmtAgo(d.lastSeen)} · {fmtTime(d.lastSeen, true)} WIB</span>],
            ]} />
          </div>
        </Card>
        <Card className="p-5">
          <SectionTitle>{t('device.network')}</SectionTitle>
          <div className="mt-2">
            <KV rows={[
              [t('device.ssid'), <span className="font-mono text-[13px]">{d.ssid}</span>],
              [t('device.signal'), <span className="flex items-center gap-2"><SignalBars rssi={d.rssi} /><span className="font-mono text-[13px] text-ink-2">{d.rssi} dBm</span></span>],
              [t('device.ip'), <span className="font-mono text-[13px]">{d.ip}</span>],
            ]} />
          </div>
        </Card>
      </div>
      <div className="space-y-4">
        <Card className="p-5">
          <SectionTitle>{t('device.identity')}</SectionTitle>
          <div className="mt-2">
            <KV rows={[
              [t('device.model'), d.model],
              [t('device.serial'), <Mono copy>{d.serial}</Mono>],
              [t('device.imei'), d.imei ? <Mono copy>{d.imei}</Mono> : <span className="text-ink-3">—</span>],
              [t('device.android'), <span className="font-mono text-[13px]">{d.android} · API {d.api}</span>],
              [t('device.patch'), <span className={cx('font-mono text-[13px]', d.api <= 28 && 'text-safety-ink')}>{d.patch}</span>],
              [t('device.agent'), <span className="flex items-center gap-2 font-mono text-[13px]">{d.agent}{d.issues.includes('outdated_agent') && <Badge tone="warn">{t('issue.outdated_agent')}</Badge>}</span>],
            ]} />
          </div>
        </Card>
        <Card className="p-5">
          <SectionTitle>{t('device.management')}</SectionTitle>
          <div className="mt-2">
            <KV rows={[
              [t('device.site'), siteById[d.siteId].name],
              [t('device.group'), groupById[d.groupId].name],
              [t('device.mode'), <Badge>{t('mode.' + d.mode)}</Badge>],
              [t('device.policy'), <span className="flex items-center gap-2">{policyById[d.policyId].name} <span className="font-mono text-[12px] text-ink-3">v{policyById[d.policyId].version}</span>{d.policyApplied < policyById[d.policyId].version && <Badge tone="warn">{t('device.cmdStatus.queued')}</Badge>}</span>],
              [t('device.enrolled'), fmtDate(d.enrolledAt)],
            ]} />
          </div>
        </Card>
      </div>
      <div className="space-y-4">
        <Card className="overflow-hidden">
          <div className="border-b border-line bg-sunken px-5 py-3"><MechLabel>{t('device.currentHolder')}</MechLabel></div>
          <div className="p-5">
            {holder ? (
              <div className="flex items-center gap-3.5">
                <span className="flex size-12 items-center justify-center rounded-full bg-graphite font-display text-[18px] font-semibold text-on-graphite">{holder.name.split(' ').map((p) => p[0]).join('')}</span>
                <div className="min-w-0">
                  <div className="truncate text-[17px] font-semibold">{holder.name}</div>
                  <div className="font-mono text-[13px] text-ink-2">{holder.emp} · {holder.dept}</div>
                  {d.holderSince && <div className="mt-0.5 text-[12px] text-ink-3">{t('device.since', { time: d.mode === 'dedicated' ? fmtDate(d.holderSince) : fmtTime(d.holderSince) + ' WIB' })}</div>}
                </div>
              </div>
            ) : (
              <div className="flex items-center gap-3 text-[14px] text-ink-3"><UserRound className="size-5" />{d.mode === 'shared_anonymous' ? t('device.anonHolder') : t('device.noHolder')}</div>
            )}
          </div>
        </Card>
        <Card className="p-5">
          <SectionTitle>{t('device.issues')}</SectionTitle>
          {d.issues.length === 0 && d.status !== 'offline' ? (
            <div className="mt-3 flex items-center gap-2.5 text-[14px] text-ok"><span className="flex size-5 items-center justify-center rounded-full bg-ok text-white"><Check className="size-3" strokeWidth={3.5} /></span>{t('device.noIssues')}</div>
          ) : (
            <ul className="mt-3 space-y-2">
              {d.status === 'offline' && <IssueRow tone="offline" text={t('status.offline') + ' · ' + fmtAgo(d.lastSeen)} />}
              {d.issues.map((i) => <IssueRow key={i} tone={i.startsWith('v_') ? 'danger' : 'warning'} text={t('issue.' + i)} />)}
            </ul>
          )}
        </Card>
      </div>
    </div>
  )
}
function IssueRow({ tone, text }: { tone: 'danger' | 'warning' | 'offline'; text: string }) {
  return <li className="flex items-center gap-2.5 rounded-ctl border border-line bg-sunken px-3 py-2 text-[14px]"><Led tone={tone} size={7} />{text}</li>
}
function SectionTitle({ children }: { children: ReactNode }) {
  return <h2 className="text-[15px] font-semibold">{children}</h2>
}
function Mono({ children, copy }: { children: string; copy?: boolean }) {
  const [ok, setOk] = useState(false)
  return (
    <span className="group inline-flex items-center gap-2 font-mono text-[13px]">
      {children}
      {copy && (
        <button aria-label="Copy" onClick={() => { navigator.clipboard?.writeText(children); setOk(true); setTimeout(() => setOk(false), 1200) }} className="text-ink-3 opacity-0 transition-opacity group-hover:opacity-100 hover:text-ink">
          {ok ? <Check className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
        </button>
      )}
    </span>
  )
}

/* ── Apps ───────────────────────────────────────────────────────────── */
function AppsTab({ d }: { d: Device }) {
  const { t } = useTranslation()
  const list = useMemo(() => deviceApps(d), [d])
  const tone = { managed: 'info', system: 'neutral', unapproved: 'danger' } as const
  return (
    <Card className="overflow-hidden">
      <div className="flex items-center border-b border-line px-5 py-3"><SectionTitle>{t('device.appsCount', { count: list.length })}</SectionTitle></div>
      <table className="w-full text-left text-[14px]">
        <thead className="bg-sunken"><tr className="h-9">
          <th className="px-5 font-normal"><MechLabel>{t('nav.apps')}</MechLabel></th>
          <th className="px-3 font-normal"><MechLabel>{t('device.package')}</MechLabel></th>
          <th className="px-3 font-normal"><MechLabel>{t('device.version')}</MechLabel></th>
          <th className="px-3 font-normal" /><th />
        </tr></thead>
        <tbody>
          {list.map((a) => (
            <tr key={a.id} className={cx('h-12 border-t border-line', a.kind === 'unapproved' && 'bg-danger-soft/50')}>
              <td className="px-5"><span className="flex items-center gap-3">
                <span className={cx('flex size-8 items-center justify-center rounded-[6px] font-display text-[13px] font-semibold', a.kind === 'unapproved' ? 'bg-danger text-white' : 'bg-sunken text-ink-2')}>{a.name.split(' ').map((w) => w[0]).join('').slice(0, 2)}</span>
                <span className="font-medium">{a.name}</span></span></td>
              <td className="px-3 font-mono text-[12px] text-ink-2">{a.pkg}</td>
              <td className="px-3 font-mono text-[12px]">{a.version}</td>
              <td className="px-3"><Badge tone={tone[a.kind]}>{t('device.appKind.' + a.kind)}</Badge></td>
              <td className="px-5 text-right">{a.kind === 'unapproved' && <Button size="sm" variant="danger"><X className="size-3.5" />{t('device.remove')}</Button>}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Card>
  )
}

/* ── Policy ─────────────────────────────────────────────────────────── */
function PolicyTab({ d }: { d: Device }) {
  const { t } = useTranslation()
  const p = policyById[d.policyId]
  return (
    <div className="grid gap-4 lg:grid-cols-[1fr_360px]">
      <Card className="p-5">
        <div className="flex items-start gap-3">
          <div>
            <MechLabel>{t('device.policy')}</MechLabel>
            <div className="mt-1 text-[20px] font-semibold">{p.name}</div>
            <div className={cx('mt-0.5 font-mono text-[12px]', d.policyApplied < p.version ? 'text-safety-ink' : 'text-ink-3')}>{d.policyApplied < p.version ? t('device.policyPending', { v: p.version, applied: d.policyApplied }) : t('device.policyVersion', { v: p.version })}</div>
          </div>
          <Button className="ml-auto">{t('device.editPolicy')}</Button>
        </div>
        <div className="mt-5 rounded-ctl border border-line bg-sunken px-4 py-3 text-[14px] text-ink-2">
          {p.rules.slice(0, 4).map((r) => t('rule.' + r.k, r as Record<string, unknown>)).join(' · ')}
        </div>
        <MechLabel className="mt-5 block">{t('device.policyRules')}</MechLabel>
        <ul className="mt-2 divide-y divide-line">
          {p.rules.map((r) => (
            <li key={r.k} className="flex items-center gap-3 py-2.5 text-[14px]">
              <span className="flex size-5 items-center justify-center rounded-full bg-ok-soft text-ok"><Check className="size-3" strokeWidth={3.5} /></span>
              {t('rule.' + r.k, r as Record<string, unknown>)}
            </li>
          ))}
        </ul>
      </Card>
      <Card className="h-fit p-5">
        <MechLabel>{t('device.mode')}</MechLabel>
        <div className="mt-1.5"><Badge>{t('mode.' + d.mode)}</Badge></div>
        <MechLabel className="mt-5 block">{t('device.group')}</MechLabel>
        <div className="mt-1 text-[14px]">{groupById[d.groupId].name} · {siteById[d.siteId].name}</div>
      </Card>
    </div>
  )
}

/* ── Custody ────────────────────────────────────────────────────────── */
const SHIFT_BG = { 1: 'bg-shift-1', 2: 'bg-shift-2', 3: 'bg-shift-3' } as const
function CustodyTab({ d }: { d: Device }) {
  const { t } = useTranslation()
  const sessions = useMemo(() => deviceCustody(d), [d])
  const from = NOW - 72 * 3600_000
  const span = NOW - from
  const pos = (ts: number) => Math.max(0, Math.min(100, ((ts - from) / span) * 100))
  const dayTicks = [0, 1, 2, 3].map((k) => { const x = new Date(NOW + 7 * 3600_000); const mid = Date.UTC(x.getUTCFullYear(), x.getUTCMonth(), x.getUTCDate()) - 7 * 3600_000 - k * 86400_000; return mid }).filter((ts) => ts > from)
  const dur = (s: Session) => { const ms = (s.end ?? NOW) - s.start; const h = Math.floor(ms / 3600_000); const m = Math.round((ms % 3600_000) / 60_000); return h + 'h ' + String(m).padStart(2, '0') + 'm' }
  return (
    <div className="space-y-4">
      <Card className="p-5">
        <div className="flex items-center gap-4">
          <SectionTitle>{t('device.custodyTitle')}</SectionTitle>
          <div className="ml-auto flex gap-4 text-[12px] text-ink-3">
            {([1, 2, 3] as const).map((n) => <span key={n} className="flex items-center gap-1.5"><span className={cx('h-2.5 w-4 rounded-[2px]', SHIFT_BG[n])} />{t('shell.shift', { n })}</span>)}
          </div>
        </div>
        <div className="relative mt-5 h-14 rounded-ctl border border-line bg-sunken">
          {dayTicks.map((ts) => (
            <div key={ts} className="absolute inset-y-0 border-l border-dashed border-line-strong" style={{ left: pos(ts) + '%' }}>
              <span className="absolute -top-5 left-1 font-mono text-[11px] whitespace-nowrap text-ink-3">{fmtDay(ts)}</span>
            </div>
          ))}
          {sessions.map((s, i) => (
            <div key={i} title={(s.operatorId ? operatorById[s.operatorId].name : '—') + ' · ' + fmtTime(s.start) + '–' + (s.end ? fmtTime(s.end) : '…')}
              className={cx('absolute top-2.5 bottom-2.5 rounded-[3px]', SHIFT_BG[s.shift], !s.end && 'ring-2 ring-safety ring-offset-1 ring-offset-sunken', s.notLoggedOut && 'outline-2 outline-danger outline-dashed')}
              style={{ left: pos(s.start) + '%', width: Math.max(0.4, pos(s.end ?? NOW) - pos(s.start)) + '%' }} />
          ))}
          <div className="absolute inset-y-0 right-0 w-[2px] bg-danger" />
        </div>
      </Card>
      <Card className="overflow-hidden">
        <table className="w-full text-left text-[14px]">
          <thead className="bg-sunken"><tr className="h-9">
            {['operator', 'shiftCol', 'start', 'end', 'duration'].map((k) => <th key={k} className="px-5 font-normal"><MechLabel>{t('device.' + k)}</MechLabel></th>)}
          </tr></thead>
          <tbody>
            {[...sessions].reverse().map((s, i) => {
              const o = s.operatorId ? operatorById[s.operatorId] : null
              return (
                <tr key={i} className="h-11 border-t border-line">
                  <td className="px-5">{o ? <span>{o.name} <span className="font-mono text-[12px] text-ink-3">{o.emp}</span></span> : <span className="text-ink-3">{t('devices.anonymous')}</span>}</td>
                  <td className="px-5"><span className="flex items-center gap-2"><span className={cx('h-2.5 w-2.5 rounded-[2px]', SHIFT_BG[s.shift])} />{t('shell.shift', { n: s.shift })}</span></td>
                  <td className="px-5 font-mono text-[12px]">{fmtDay(s.start)} {fmtTime(s.start)}</td>
                  <td className="px-5 font-mono text-[12px]">{s.end ? fmtTime(s.end) : <Badge tone="ok"><Led tone="online" size={6} />{t('device.inUse')}</Badge>}{s.notLoggedOut && <span className="ml-2"><Badge tone="danger">{t('device.notLoggedOut')}</Badge></span>}</td>
                  <td className="px-5 font-mono text-[12px] text-ink-2">{dur(s)}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </Card>
    </div>
  )
}

/* ── Commands ───────────────────────────────────────────────────────── */
const STEPS = ['queued', 'sent', 'acknowledged', 'succeeded'] as const
function CommandsTab({ d }: { d: Device }) {
  const { t } = useTranslation()
  const toast = useToast()
  const [live, setLive] = useState<Command | null>(null)
  const [step, setStep] = useState(0)
  const history = useMemo(() => deviceCommands(d), [d])
  const send = () => {
    const now = Date.now()
    setLive({ id: 'live', type: 'policy', arg: policyById[d.policyId].name + ' v' + policyById[d.policyId].version, status: 'queued', at: [now], by: 'Rizky Yohanes' })
    setStep(0)
    if (d.status === 'offline') { toast({ tone: 'info', title: t('device.cmdStatus.queued'), body: t('devices.willApply') }); return }
    ;[500, 1400, 2600].forEach((ms, i) => setTimeout(() => { setStep(i + 1); setLive((c) => c && { ...c, at: [...c.at, Date.now()] }) }, ms))
  }
  return (
    <div className="grid gap-4 lg:grid-cols-[1fr_380px]">
      <Card className="overflow-hidden">
        <table className="w-full text-left text-[14px]">
          <thead className="bg-sunken"><tr className="h-9">
            <th className="px-5 font-normal"><MechLabel>{t('device.cmdCol.type')}</MechLabel></th>
            <th className="px-3 font-normal"><MechLabel>{t('device.cmdCol.status')}</MechLabel></th>
            <th className="px-3 font-normal"><MechLabel>{t('device.cmdCol.time')}</MechLabel></th>
            <th className="px-5 font-normal"><MechLabel>{t('device.cmdCol.by')}</MechLabel></th>
          </tr></thead>
          <tbody>
            {history.map((c) => (
              <tr key={c.id} className="h-11 border-t border-line">
                <td className="px-5">{t('device.cmdType.' + c.type, { arg: c.arg })}</td>
                <td className="px-3"><span className="flex items-center gap-2"><Led tone={c.status === 'succeeded' ? 'online' : 'danger'} size={7} />{t('device.cmdStatus.' + c.status)}</span></td>
                <td className="px-3 font-mono text-[12px] text-ink-2">{fmtDateTime(c.at[0])}</td>
                <td className="px-5 text-ink-2">{c.by}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Card>
      <Card className="h-fit p-5">
        <div className="flex items-center justify-between">
          <MechLabel>{live ? t('device.cmdType.policy', { arg: '' }) : t('device.commandTimeline')}</MechLabel>
          <Button size="sm" variant="primary" onClick={send}><RefreshCw className="size-3.5" />{t('device.actions.sync')}</Button>
        </div>
        {live ? (
          <ol className="mt-5">
            {STEPS.map((s, i) => {
              const done = i <= step, current = i === step && step < 3
              return (
                <li key={s} className="relative flex gap-3 pb-4 last:pb-0">
                  {i < 3 && <span className="absolute top-4 left-[7px] h-[calc(100%-8px)] w-[2px] bg-line"><motion.span className="block w-full bg-ok" initial={false} animate={{ height: i < step ? '100%' : '0%' }} transition={{ duration: 0.2, ease: snap }} /></span>}
                  <span className={cx('relative z-10 mt-0.5 flex size-4 items-center justify-center rounded-full border-2', done && !current ? 'border-ok bg-ok text-white' : current ? 'border-safety bg-surface' : 'border-line-strong bg-surface')}>
                    {done && !current && <Check className="size-2.5" strokeWidth={4} />}
                    {current && <span className="size-1.5 rounded-full bg-safety" style={{ animation: 'led-busy 700ms linear infinite' }} />}
                  </span>
                  <div className="flex flex-1 items-baseline justify-between">
                    <span className={cx('text-[14px]', done ? 'font-medium' : 'text-ink-3')}>{t('device.cmdStatus.' + s)}</span>
                    <span className="font-mono text-[12px] text-ink-3">{live.at[i] ? fmtTime(live.at[i], true) : '—'}</span>
                  </div>
                </li>
              )
            })}
          </ol>
        ) : <p className="mt-3 text-[13px] text-ink-3">{t('device.commandFlow')}</p>}
      </Card>
    </div>
  )
}

/* ── Danger zone ────────────────────────────────────────────────────── */
function DangerTab({ d }: { d: Device }) {
  const { t } = useTranslation()
  const [typed, setTyped] = useState('')
  const [pending, setPending] = useState<number | null>(null)
  const [done, setDone] = useState(false)
  useEffect(() => {
    if (pending === null) return
    if (pending <= 0) { setPending(null); setDone(true); return }
    const id = setTimeout(() => setPending(pending - 1), 1000)
    return () => clearTimeout(id)
  }, [pending])
  const holder = d.holderId ? operatorById[d.holderId] : null
  const fade = { initial: { opacity: 0, y: 6 }, animate: { opacity: 1, y: 0 }, exit: { opacity: 0 }, transition: { duration: dur.quick, ease: snap } }
  return (
    <div className="max-w-[920px] space-y-4">
      <div className="overflow-hidden rounded-card border border-line bg-surface">
        <div className="hazard h-2" aria-hidden />
        <div className="grid gap-6 p-6 md:grid-cols-[1fr_360px]">
          <div>
            <div className="flex items-center gap-2 text-danger"><TriangleAlert className="size-5" /><span className="text-[18px] font-semibold">{t('device.wipeTitle')}</span></div>
            <p className="mt-2 text-[14px] text-ink-2">{t('device.wipeBody')}</p>
            {holder && <p className="mt-3 text-[13px] text-ink-2">{t('device.lastHolder')}: {holder.name} · <span className="font-mono">{holder.emp}</span></p>}
          </div>
          <div className="rounded-card border border-line bg-sunken p-4">
            <AnimatePresence mode="wait" initial={false}>
              {done ? (
                <motion.div key="done" {...fade}>
                  <div className="flex items-center gap-2 text-[14px] font-semibold"><Led tone="busy" />{t('device.wipeSent')}</div>
                  <p className="mt-1 text-[13px] text-ink-3">{t('device.wipeWait')}</p>
                </motion.div>
              ) : pending !== null ? (
                <motion.div key="undo" {...fade}>
                  <div className="flex items-center justify-between">
                    <span className="text-[14px] font-semibold">{t('device.wipeIn', { s: pending })}</span>
                    <Button size="sm" variant="primary" onClick={() => setPending(null)}><RotateCcw className="size-3.5" />{t('device.undo')}</Button>
                  </div>
                  <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-line"><motion.div className="h-full bg-danger" initial={{ width: '100%' }} animate={{ width: '0%' }} transition={{ duration: 5, ease: 'linear' }} /></div>
                </motion.div>
              ) : (
                <motion.div key="form" {...fade}>
                  <label htmlFor="wipe" className="text-[13px] text-ink-2">{t('device.wipeConfirm', { id: '' })}<span className="font-mono font-medium text-ink">{d.id}</span></label>
                  <input id="wipe" value={typed} onChange={(e) => setTyped(e.target.value.toUpperCase())} spellCheck={false} autoComplete="off" placeholder={d.id}
                    className="mt-2 h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] outline-none focus:border-danger" />
                  <Button variant="danger" className="mt-3 w-full" disabled={typed !== d.id} onClick={() => setPending(5)}><Trash2 className="size-4" />{t('device.wipeBtn')}</Button>
                </motion.div>
              )}
            </AnimatePresence>
          </div>
        </div>
      </div>
      <Card className="flex items-center gap-4 p-5">
        <div className="flex-1">
          <div className="text-[15px] font-semibold">{t('device.retireTitle')}</div>
          <p className="mt-0.5 text-[13px] text-ink-3">{t('device.retireBody')}</p>
        </div>
        <Button><Power className="size-4" />{t('device.retireBtn')}</Button>
      </Card>
    </div>
  )
}
