import { useCallback, useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Archive, ArrowRightLeft, ChevronLeft, ChevronRight, Loader2, Play, Plus, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel, cx } from '../../components/ui'
import {
  dispatchDeviceCommand, fetchDevice, fetchDevices, shortId,
  type ApiDevice, type ApiDeviceDetail, type ApiDevicesPage,
} from '../../lib/api'
import { policyVersionLabel } from '../../lib/releaseState'
import { formatRuleApplyReason, formatUserError } from '../../lib/errors'
import { fmtAgo, fmtNum, platformLabel } from '../../lib/format'
import { useMediaQuery } from '../../lib/useMediaQuery'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { newIdempotencyKey } from '../devices/LiveCommandsPanel'
import { MoveGroupModal } from '../devices/MoveGroupModal'
import { ReleaseDeviceModal } from '../devices/ReleaseDeviceModal'
import { EmptyState } from '../../components/EmptyState'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'

const PAGE = 25

export function GroupDevicesTab({
  base,
  groupId,
  onDevicesChanged,
}: {
  base: string
  groupId: string
  onDevicesChanged?: () => void
}) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const isMobile = useMediaQuery('(max-width: 639px)')
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'

  const canCommand = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin' || admin.role === 'helpdesk')
  const canMoveGroup = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin' || admin.role === 'helpdesk')
  const canRetire = mode === 'api' && admin != null && (admin.role === 'owner' || admin.role === 'admin')

  const [tokens, setTokens] = useState<string[]>([''])
  const [pageIndex, setPageIndex] = useState(0)
  const [page, setPage] = useState<ApiDevicesPage | null>(null)
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')
  const [resumingId, setResumingId] = useState<string | null>(null)
  const [openingId, setOpeningId] = useState<string | null>(null)
  const [moveDevice, setMoveDevice] = useState<ApiDeviceDetail | null>(null)
  const [releaseDevice, setReleaseDevice] = useState<ApiDeviceDetail | null>(null)

  const load = useCallback(async (token: string, signal?: AbortSignal) => {
    setLoading(true)
    setErr('')
    try {
      const res = await fetchDevices(base, {
        groupId,
        pageSize: PAGE,
        pageToken: token || undefined,
        signal,
        credentials,
      })
      if (!signal?.aborted) setPage(res)
    } catch (e) {
      if (!signal?.aborted) setErr(formatUserError(e, t, 'groupHub.devices.loadError'))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [base, credentials, groupId, t])

  useEffect(() => {
    setTokens([''])
    setPageIndex(0)
  }, [groupId])

  useEffect(() => {
    const c = new AbortController()
    void load(tokens[pageIndex] ?? '', c.signal)
    return () => c.abort()
  }, [load, pageIndex, tokens])

  const loadDetailForModal = async (d: ApiDevice): Promise<ApiDeviceDetail> => {
    try {
      return await fetchDevice(base, d.id, { credentials })
    } catch {
      return d as ApiDeviceDetail
    }
  }

  const openMove = async (d: ApiDevice) => {
    if (!canMoveGroup || openingId) return
    setOpeningId(d.id)
    try {
      setMoveDevice(await loadDetailForModal(d))
    } finally {
      setOpeningId(null)
    }
  }

  const openRelease = async (d: ApiDevice) => {
    if (!(canCommand || canRetire) || openingId) return
    setOpeningId(d.id)
    try {
      setReleaseDevice(await loadDetailForModal(d))
    } finally {
      setOpeningId(null)
    }
  }

  const resumeKiosk = async (deviceId: string) => {
    if (!canCommand || resumingId) return
    setResumingId(deviceId)
    try {
      await dispatchDeviceCommand(base, deviceId, { type: 'resume_kiosk' }, newIdempotencyKey(), { credentials })
      toast({ tone: 'ok', title: t('device.resumeKioskQueued') })
      await load(tokens[pageIndex] ?? '')
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'device.resumeKioskError') })
    } finally {
      setResumingId(null)
    }
  }

  const next = () => {
    if (!page?.next_page_token) return
    setTokens((prev) => { const copy = [...prev]; copy[pageIndex + 1] = page.next_page_token; return copy })
    setPageIndex((i) => i + 1)
  }
  const prev = () => setPageIndex((i) => Math.max(0, i - 1))

  const refresh = () => {
    void load(tokens[pageIndex] ?? '')
    onDevicesChanged?.()
  }

  const devices = page?.devices ?? []

  const renderPolicyBadge = (d: ApiDevice) => {
    const kioskRule = d.policy_rule_status?.find((r) => r.rule === 'kiosk')
    if (d.applied_policy_version) {
      const tone = d.policy_apply_state === 'applied' ? 'ok' : d.policy_apply_state === 'partial' ? 'warn' : d.policy_apply_state === 'failed' ? 'danger' : 'neutral'
      return (
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge tone={tone}>{t('groupHub.devices.policyApplied', { v: d.applied_policy_version })}</Badge>
            {/* A paused kiosk is not "all applied"; the row's paused badge says what is going on. */}
            {d.policy_apply_state && !(d.policy_apply_state === 'applied' && d.kiosk_paused_until != null && Date.parse(d.kiosk_paused_until) > Date.now()) && (
              <span className="text-[13px] text-ink-2">
                {t(`device.policyApplyState.${d.policy_apply_state}`, { defaultValue: d.policy_apply_state })}
              </span>
            )}
          </div>
          {kioskRule && kioskRule.state !== 'applied' && kioskRule.reason && (
            <div className="text-[13px] text-ink-3" title={kioskRule.reason}>
              {formatRuleApplyReason(kioskRule.reason, t)}
            </div>
          )}
        </div>
      )
    }
    if (policyVersionLabel(d.policy_version_seen)) {
      return <Badge tone="warn">{t('groupHub.devices.policyWaiting', { v: d.policy_version_seen })}</Badge>
    }
    return <span className="text-[13px] text-ink-3">{t('groupHub.devices.policyNone')}</span>
  }

  const renderActions = (d: ApiDevice) => {
    const kioskPaused = d.platform === 'android' && d.kiosk_paused_until != null && Date.parse(d.kiosk_paused_until) > Date.now()
    return (
      <div className="flex flex-wrap items-center gap-1.5">
        {kioskPaused && canCommand && (
          <Button size="sm" disabled={resumingId === d.id} onClick={() => void resumeKiosk(d.id)}>
            {resumingId === d.id ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5" />}
            {resumingId === d.id ? t('device.resumingKioskBtn') : t('device.resumeKioskBtn')}
          </Button>
        )}
        {canMoveGroup && (
          <Button size="sm" disabled={openingId === d.id} onClick={() => void openMove(d)}>
            <ArrowRightLeft className="size-3.5" />{t('device.moveGroupBtn')}
          </Button>
        )}
        {(canCommand || canRetire) && (
          <Button size="sm" variant="danger" disabled={openingId === d.id} onClick={() => void openRelease(d)}>
            <Archive className="size-3.5" />{t('device.releaseBtn')}
          </Button>
        )}
      </div>
    )
  }

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3 sm:px-5">
        <h2 className="title-card">{t('groupHub.devices.title')}</h2>
        {page && <Badge tone="neutral">{fmtNum(devices.length)}</Badge>}
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          {admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role) && <Link to="/enrollment">
            <Button size="sm" variant="primary"><Plus className="size-3.5" />{t('groupHub.devices.enrollCta')}</Button>
          </Link>}
          <Button size="sm" disabled={loading} onClick={refresh}>
            <RefreshCw className="size-3.5" />{t('live.reload')}
          </Button>
          <Button size="sm" onClick={prev} disabled={pageIndex === 0} aria-label={t('live.previous')}>
            <ChevronLeft className="size-3.5" />
          </Button>
          <span className="text-[12px] text-ink-2 tnum">{pageIndex + 1}</span>
          <Button size="sm" onClick={next} disabled={!page?.next_page_token} aria-label={t('live.next')}>
            <ChevronRight className="size-3.5" />
          </Button>
        </div>
      </div>

      {err && (
        <div role="alert" className="flex items-start gap-2 border-b border-line bg-danger-soft/40 px-4 py-3 text-[13px] text-danger sm:px-5">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>{err}</span>
        </div>
      )}

      {loading && !page && (
        <div className="space-y-2 p-5" aria-busy="true">
          {[0, 1, 2].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}
        </div>
      )}

      {!loading && page && devices.length === 0 && (
        <EmptyState kind="groupDevices" to="/enrollment" allowed={admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)} />
      )}

      {page && devices.length > 0 && (
        isMobile ? (
          <div className="divide-y divide-line">
            {devices.map((d) => {
              const kioskPaused = d.platform === 'android' && d.kiosk_paused_until != null && Date.parse(d.kiosk_paused_until) > Date.now()
              return (
                <div key={d.id} className="space-y-2.5 p-4 text-[13px]">
                  <div className="flex items-start justify-between gap-2">
                    <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="min-w-0 font-medium hover:underline">
                      <span className={cx('block truncate text-[14px] text-ink', !d.name && 'font-mono')}>{d.name || d.serial_number || shortId(d.id)}</span>
                      <span className="block text-[12px] text-ink-3"><span className="font-mono">{shortId(d.id)}</span> · {platformLabel(d.platform)}</span>
                    </Link>
                    <span className="inline-flex shrink-0 items-center gap-1.5 text-[13px]">
                      <Led tone={d.connection_state === 'online' ? 'online' : 'offline'} live={d.connection_state === 'online'} size={7} />
                      {t('conn.' + d.connection_state, { defaultValue: d.connection_state })}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {kioskPaused && <Badge tone="warn">{t('device.kioskPausedBadge')}</Badge>}
                    {renderPolicyBadge(d)}
                  </div>
                  {renderActions(d)}
                </div>
              )
            })}
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[760px] text-left text-[13px]">
              <thead className="bg-surface">
                <tr className="h-9 border-b border-line">
                  <th className="px-5 font-normal"><MechLabel>{t('groupHub.devices.colDevice')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('groupHub.devices.colConnection')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('groupHub.devices.colPolicy')}</MechLabel></th>
                  <th className="px-4 font-normal"><MechLabel>{t('live.col.lastSeen')}</MechLabel></th>
                  <th className="px-5 text-right font-normal"><MechLabel>{t('groupHub.devices.colActions')}</MechLabel></th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {devices.map((d) => {
                  const kioskPaused = d.platform === 'android' && d.kiosk_paused_until != null && Date.parse(d.kiosk_paused_until) > Date.now()
                  return (
                    <tr key={d.id} className="hover:bg-sunken/40">
                      <td className="px-5 py-3">
                        <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="group inline-flex items-center gap-1.5 hover:underline">
                          <span>
                            <span className={cx('block text-[13px] font-medium', !d.name && 'font-mono')}>{d.name || d.serial_number || shortId(d.id)}</span>
                            <span className="block text-[12px] text-ink-3"><span className="font-mono">{shortId(d.id)}</span> · {platformLabel(d.platform)}</span>
                          </span>
                          <ChevronRight className="size-3.5 text-ink-3 opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
                        </Link>
                      </td>
                      <td className="px-4 py-3">
                        <div className="flex flex-wrap items-center gap-2">
                          <Led tone={d.connection_state === 'online' ? 'online' : 'offline'} live={d.connection_state === 'online'} size={7} />
                          <span>{t('conn.' + d.connection_state, { defaultValue: d.connection_state })}</span>
                          {d.control_available && <Badge tone="ok">{t('device.remoteView.controlAvailable')}</Badge>}
                          {kioskPaused && <Badge tone="warn">{t('device.kioskPausedBadge')}</Badge>}
                        </div>
                      </td>
                      <td className="px-4 py-3">{renderPolicyBadge(d)}</td>
                      <td className="px-4 py-3 tnum text-[13px] text-ink-2">
                        {d.last_seen_at ? fmtAgo(Date.parse(d.last_seen_at)) : t('live.unknown')}
                      </td>
                      <td className="px-5 py-3">
                        <div className="flex justify-end">{renderActions(d)}</div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )
      )}

      {moveDevice && (
        <MoveGroupModal
          base={base}
          device={moveDevice}
          credentials={credentials}
          onClose={() => setMoveDevice(null)}
          onMoved={() => {
            setMoveDevice(null)
            refresh()
          }}
        />
      )}

      {releaseDevice && (
        <ReleaseDeviceModal
          base={base}
          device={releaseDevice}
          credentials={credentials}
          canRetire={canRetire}
          canCommand={canCommand}
          onClose={() => setReleaseDevice(null)}
          onRetired={() => {
            setReleaseDevice(null)
            refresh()
          }}
          onCommandDispatched={() => {
            setReleaseDevice(null)
            refresh()
          }}
        />
      )}
    </Card>
  )
}
