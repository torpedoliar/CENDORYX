import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowUpCircle, RefreshCw, Upload } from 'lucide-react'
import { Badge, Button } from '../../components/ui'
import { FormRow, inputCls } from '../../components/Modal'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import {
  applyInstanceUpdate, fetchInstanceUpdates, rollbackInstanceUpdate, uploadInstanceUpdateBundle,
  type ApiInstanceSettings, type ApiInstanceUpdatesResponse,
} from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { formatUpdateErrorReason, formatUserError } from '../../lib/errors'
import { updateAdvice } from '../../lib/updateAdvice'

export type UpdatesDraftFields = {
  updates_window_enabled: boolean
  updates_window_time: string
  updates_channel: string
  agent_update_channel: string
  agent_update_rollout_percent: number
  central_auto_approve_sync_license: boolean
  central_auto_approve_backup: boolean
  central_auto_approve_upgrade: boolean
  central_maintenance_window_enabled: boolean
  central_maintenance_window_start: string
  central_maintenance_window_end: string
  central_maintenance_window_timezone: string
}

type Props = {
  base: string
  loaded: ApiInstanceSettings
  draft: UpdatesDraftFields
  dirty: boolean
  onUpdate: (patch: Partial<UpdatesDraftFields>) => void
}

function fmtIso(iso?: string): string {
  if (!iso) return '—'
  const ts = Date.parse(iso)
  return Number.isNaN(ts) ? iso : fmtDateTime(ts)
}

function statusTone(status: string): 'ok' | 'danger' | 'warn' | 'info' {
  if (status === 'succeeded') return 'ok'
  if (status === 'failed') return 'danger'
  if (status === 'rolled_back') return 'warn'
  return 'info'
}

export function UpdatesPanel({ base, draft, dirty, onUpdate }: Props) {
  const { t } = useTranslation()
  const [data, setData] = useState<ApiInstanceUpdatesResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [bundleFile, setBundleFile] = useState<File | null>(null)
  const [msg, setMsg] = useState('')
  const [err, setErr] = useState('')
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  const reload = useCallback(async (signal?: AbortSignal) => {
    try {
      const res = await fetchInstanceUpdates(base, { signal, credentials: 'include' })
      if (!signal?.aborted) {
        setData(res)
        setLoading(false)
      }
    } catch (e) {
      if (!signal?.aborted) {
        setErr(formatUserError(e, t, 'instance.updates.loadError'))
        setLoading(false)
      }
    }
  }, [base, t])

  useEffect(() => {
    const c = new AbortController()
    void reload(c.signal)
    return () => c.abort()
  }, [reload])

  const waitForRestart = useCallback(async (targetVersion: string) => {
    const deadline = Date.now() + 90_000
    while (Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 2000))
      try {
        const res = await fetchInstanceUpdates(base, { credentials: 'include' })
        setData(res)
        const latest = res.history?.[0]
        if (!latest || latest.status !== 'running') {
          if (latest?.status === 'rolled_back') {
            setErr(t('instance.updates.rolledBackNotice', {
              to: targetVersion || latest.to_version || '?',
              reason: formatUpdateErrorReason(latest.rollback_reason || latest.error_message, t),
            }))
            setMsg('')
          } else if (latest?.status === 'failed') {
            setErr(latest.error_message ? formatUpdateErrorReason(latest.error_message, t) : t('instance.updates.applyError'))
            setMsg('')
          } else {
            setMsg(t('instance.updates.completedNotice', { version: res.current_version }))
          }
          return
        }
      } catch {
        // Server restarting in the middle of update; keep polling /v1/instance/updates
      }
    }
    setMsg(t('instance.updates.restartingNotice'))
  }, [base, t])

  const triggerRelease = async (releaseId: string, version: string) => {
    if (dirty || busy) return
    setBusy(true); setMsg(''); setErr('')
    try {
      await applyInstanceUpdate(base, releaseId, 'include')
      setMsg(t('instance.updates.startedNotice', { version }))
      await waitForRestart(version)
    } catch (e) {
      setErr(formatUserError(e, t, 'instance.updates.applyError'))
      await reload()
    } finally {
      setBusy(false)
    }
  }

  const triggerUpload = async () => {
    if (!bundleFile || busy) return
    setBusy(true); setMsg(''); setErr('')
    try {
      const res = await uploadInstanceUpdateBundle(base, bundleFile, 'include')
      setBundleFile(null)
      setMsg(t('instance.updates.startedNotice', { version: res.run?.to_version || bundleFile.name }))
      await waitForRestart(res.run?.to_version || '')
    } catch (e) {
      setErr(formatUserError(e, t, 'instance.updates.uploadError'))
      await reload()
    } finally {
      setBusy(false)
    }
  }

  const triggerRollback = async (version: string) => {
    const cleanVer = version.replace(/^v/, '')
    if (busy || !(await askConfirm(t('instance.updates.rollbackConfirm', { version: cleanVer }), { danger: true, title: t('instance.updates.rollbackTo', { version: cleanVer.replace(/^v/, '') }), confirmLabel: t('instance.updates.rollbackTo', { version: cleanVer.replace(/^v/, '') }) }))) return
    setBusy(true); setMsg(''); setErr('')
    try {
      await rollbackInstanceUpdate(base, 'include')
      setMsg(t('instance.updates.rollbackStartedNotice', { version: cleanVer }))
      await waitForRestart(cleanVer)
    } catch (e) {
      setErr(formatUserError(e, t, 'instance.updates.rollbackError'))
      await reload()
    } finally {
      setBusy(false)
    }
  }

  const upd = data?.updater
  // Docker ships no updater on purpose; the server is updated with a script instead.
  const docker = upd?.mode === 'docker' && !upd.configured

  return (
    <div className="mt-4 space-y-6">
      {confirmDialog}
      {/* Status banner */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-ctl border border-line bg-surface-2 px-4 py-3">
        <div className="space-y-1 text-[13px]">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-semibold">{t('instance.updates.currentVersion')}:</span>
            <code className="rounded bg-surface px-1.5 py-0.5 font-mono text-[12px]">{data?.current_version || '—'}</code>
            {upd ? (
              <Badge tone={upd.reachable ? 'ok' : (upd.configured ? 'danger' : docker ? 'neutral' : 'warn')}>
                {docker ? t('instance.updates.dockerBadge') : upd.reachable ? t('instance.updates.updaterOnline', { mode: upd.mode || 'native' })
                  : (upd.configured ? t('instance.updates.updaterDown') : t('instance.updates.updaterUnconfigured'))}
              </Badge>
            ) : null}
            {data?.license_term && (
              <Badge tone="info">
                {t('settings.license.ui.terms.' + data.license_term, { defaultValue: data.license_term })}{data.maintenance_until ? ` · maint ${fmtIso(data.maintenance_until)}` : ''}
              </Badge>
            )}
          </div>
          {docker && <p className="text-[12px] text-ink-2">{t('instance.updates.dockerHint')}</p>}
          {upd?.configured && !upd.reachable && upd.error && (
            <p className="text-[12px] text-ink-3">{formatUpdateErrorReason(upd.error, t)}</p>
          )}
          {data?.license_server_error && (
            <p className="text-[12px] text-safety-ink">{t('instance.updates.licenseServerError')}</p>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {upd?.reachable && upd.rollback_available && upd.rollback_to_version ? (
            <Button
              type="button"
              variant="danger"
              disabled={busy || loading}
              onClick={() => void triggerRollback(upd.rollback_to_version!)}
            >
              <RefreshCw className="size-4" />{t('instance.updates.rollbackTo', { version: upd.rollback_to_version.replace(/^v/, '') })}
            </Button>
          ) : null}
          <Button type="button" disabled={busy || loading} onClick={() => void reload()}>
            <RefreshCw className="size-4" />{t('health.refresh')}
          </Button>
        </div>
      </div>

      {msg && <p role="status" className="rounded-ctl border border-ok/40 bg-ok/10 px-3 py-2 text-[13px] text-ok-ink">{msg}</p>}
      {err && <p role="alert" className="rounded-ctl border border-danger/40 bg-danger/10 px-3 py-2 text-[13px] text-danger">{err}</p>}

      <div className="grid gap-6 lg:grid-cols-2">
        {/* Maintenance window & agent self-update rollout */}
        <fieldset className="min-w-0 space-y-3 rounded-ctl border border-line p-4">
          <legend className="px-1 font-semibold">{t('instance.updates.scheduleTitle')}</legend>
          <label className="flex items-center gap-2 text-[13px] font-medium">
            <input
              type="checkbox"
              checked={draft.updates_window_enabled}
              onChange={(e) => onUpdate({ updates_window_enabled: e.target.checked })}
            />
            {t('instance.field.updates_window_enabled')}
          </label>
          <div className="grid gap-3 sm:grid-cols-2">
            <FormRow label={t('instance.field.updates_window_time')} hint={t('instance.fieldHint.updates_window_time')}>
              <input
                className={inputCls}
                value={draft.updates_window_time}
                placeholder="03:00"
                aria-label={t('instance.field.updates_window_time')}
                onChange={(e) => onUpdate({ updates_window_time: e.target.value })}
              />
            </FormRow>
            <FormRow label={t('instance.field.updates_channel')} hint={t('instance.fieldHint.updates_channel')}>
              <select
                className={inputCls}
                value={draft.updates_channel}
                aria-label={t('instance.field.updates_channel')}
                onChange={(e) => onUpdate({ updates_channel: e.target.value })}
              >
                <option value="stable">{t('releases.live.channelStable')}</option>
                <option value="pilot">{t('releases.live.channelPilot')}</option>
              </select>
            </FormRow>
          </div>

          <div className="border-t border-line pt-3">
            <h2 className="title-card">{t('instance.updates.centralPolicyTitle')}</h2>
            <p className="mt-1 text-[12px] text-ink-3">{t('instance.updates.centralPolicyHint')}</p>
            <label className="mt-2 flex items-center gap-2 text-[13px] font-medium">
              <input
                type="checkbox"
                checked={draft.central_maintenance_window_enabled}
                onChange={(e) => onUpdate({ central_maintenance_window_enabled: e.target.checked })}
              />
              {t('instance.field.central_maintenance_window_enabled')}
            </label>
            <div className="mt-2 grid gap-3 sm:grid-cols-3">
              <FormRow label={t('instance.field.central_maintenance_window_start')} hint={t('instance.fieldHint.central_maintenance_window_start')}>
                <input
                  className={inputCls}
                  value={draft.central_maintenance_window_start}
                  placeholder="01:00"
                  aria-label={t('instance.field.central_maintenance_window_start')}
                  onChange={(e) => onUpdate({ central_maintenance_window_start: e.target.value })}
                />
              </FormRow>
              <FormRow label={t('instance.field.central_maintenance_window_end')} hint={t('instance.fieldHint.central_maintenance_window_end')}>
                <input
                  className={inputCls}
                  value={draft.central_maintenance_window_end}
                  placeholder="04:00"
                  aria-label={t('instance.field.central_maintenance_window_end')}
                  onChange={(e) => onUpdate({ central_maintenance_window_end: e.target.value })}
                />
              </FormRow>
              <FormRow label={t('instance.field.central_maintenance_window_timezone')} hint={t('instance.fieldHint.central_maintenance_window_timezone')}>
                <input
                  className={inputCls}
                  value={draft.central_maintenance_window_timezone}
                  placeholder="Asia/Jakarta"
                  aria-label={t('instance.field.central_maintenance_window_timezone')}
                  onChange={(e) => onUpdate({ central_maintenance_window_timezone: e.target.value })}
                />
              </FormRow>
            </div>
            <div className="mt-2 grid gap-2">
              <label className="flex items-center gap-2 text-[13px]">
                <input
                  type="checkbox"
                  checked={draft.central_auto_approve_sync_license}
                  onChange={(e) => onUpdate({ central_auto_approve_sync_license: e.target.checked })}
                />
                {t('instance.field.central_auto_approve_sync_license')}
              </label>
              <label className="flex items-center gap-2 text-[13px]">
                <input
                  type="checkbox"
                  checked={draft.central_auto_approve_backup}
                  onChange={(e) => onUpdate({ central_auto_approve_backup: e.target.checked })}
                />
                {t('instance.field.central_auto_approve_backup')}
              </label>
              <label className="flex items-center gap-2 text-[13px]">
                <input
                  type="checkbox"
                  checked={draft.central_auto_approve_upgrade}
                  onChange={(e) => onUpdate({ central_auto_approve_upgrade: e.target.checked })}
                />
                {t('instance.field.central_auto_approve_upgrade')}
              </label>
            </div>
          </div>

          <div className="border-t border-line pt-3">
            <h2 className="title-card">{t('instance.updates.agentRolloutTitle')}</h2>
            <div className="mt-2 grid gap-3 sm:grid-cols-2">
              <FormRow label={t('instance.field.agent_update_channel')} hint={t('instance.fieldHint.agent_update_channel')}>
                <select
                  className={inputCls}
                  value={draft.agent_update_channel}
                  aria-label={t('instance.field.agent_update_channel')}
                  onChange={(e) => onUpdate({ agent_update_channel: e.target.value })}
                >
                  <option value="stable">{t('releases.live.channelStable')}</option>
                  <option value="pilot">{t('releases.live.channelPilot')}</option>
                </select>
              </FormRow>
              <FormRow label={t('instance.field.agent_update_rollout_percent')} hint={t('instance.fieldHint.agent_update_rollout_percent')}>
                <div className="flex items-center gap-2">
                  <input
                    className="w-full"
                    type="range"
                    min={0}
                    max={100}
                    value={draft.agent_update_rollout_percent}
                    aria-label={t('instance.field.agent_update_rollout_percent')}
                    onChange={(e) => onUpdate({ agent_update_rollout_percent: Number(e.target.value) })}
                  />
                  <input
                    className={`${inputCls} w-20 text-right`}
                    type="number"
                    min={0}
                    max={100}
                    value={draft.agent_update_rollout_percent}
                    onChange={(e) => onUpdate({ agent_update_rollout_percent: Math.max(0, Math.min(100, Number(e.target.value) || 0)) })}
                  />
                </div>
              </FormRow>
            </div>
          </div>
        </fieldset>

        {/* Offline bundle upload */}
        {!docker && <fieldset className="min-w-0 space-y-3 rounded-ctl border border-line p-4">
          <legend className="px-1 font-semibold">{t('instance.updates.offlineTitle')}</legend>
          <p className="text-[12px] text-ink-3">{t('instance.updates.offlineNote')}</p>
          <input
            type="file"
            accept=".zip,.tar.gz,.tgz"
            aria-label={t('instance.updates.bundleInput')}
            className="block w-full text-[13px] file:mr-3 file:rounded-ctl file:border file:border-line file:bg-surface-2 file:px-3 file:py-1.5 file:text-[12px] file:font-medium"
            onChange={(e) => setBundleFile(e.target.files?.[0] ?? null)}
          />
          <div className="flex items-center gap-3">
            <Button
              type="button"
              variant="primary"
              disabled={!bundleFile || busy || !upd?.reachable}
              onClick={() => void triggerUpload()}
            >
              <Upload className="size-4" />{busy ? t('instance.updates.applying') : t('instance.updates.uploadAndApply')}
            </Button>
          </div>
        </fieldset>}
      </div>

      {/* Available releases from License Server */}
      <div>
        <h2 className="title-card">{t('instance.updates.availableTitle')}</h2>
        {loading ? (
          <p className="mt-2 text-[13px] text-ink-3">{t('instance.loading')}</p>
        ) : !data?.releases?.length ? (
          <p className="mt-2 text-[13px] text-ink-3">{t('instance.updates.emptyReleases')}</p>
        ) : (
          <div className="mt-2 overflow-x-auto rounded-ctl border border-line">
            <table className="w-full text-left text-[13px]">
              <thead className="border-b border-line bg-surface-2 text-[11px] uppercase tracking-wider text-ink-3">
                <tr>
                  <th className="px-3 py-2">{t('instance.updates.col.version')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.channel')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.releasedAt')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.notes')}</th>
                  <th className="px-3 py-2 text-right">{t('instance.updates.col.action')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {data.releases.map((rel) => (
                  <tr key={rel.id}>
                    <td className="px-3 py-2 font-mono text-[12px] font-semibold">
                      {rel.version}
                      {rel.android_version_name && (
                        <div className="text-[11px] font-normal text-ink-3">
                          agent {rel.android_version_name} ({rel.android_version_code})
                        </div>
                      )}
                    </td>
                    <td className="px-3 py-2">
                      <Badge tone={rel.channel === 'stable' ? 'ok' : 'warn'}>{t(rel.channel === 'stable' ? 'releases.live.channelStable' : 'releases.live.channelPilot')}</Badge>
                    </td>
                    <td className="px-3 py-2 whitespace-nowrap text-ink-2">{fmtIso(rel.released_at)}</td>
                    <td className="px-3 py-2 text-ink-2">
                      <div>{rel.release_notes || '—'}</div>
                      {!rel.eligible && rel.ineligible_reason && (
                        <div className="mt-0.5 text-[11px] text-danger">{formatUpdateErrorReason(rel.ineligible_reason, t)}</div>
                      )}
                    </td>
                    <td className="px-3 py-2 text-right whitespace-nowrap">
                      <Button
                        type="button"
                        variant="primary"
                        disabled={!rel.eligible || dirty || busy || !upd?.reachable}
                        onClick={() => void triggerRelease(rel.id, rel.version)}
                      >
                        <ArrowUpCircle className="size-4" />{t('instance.updates.updateNow')}
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* History */}
      <div>
        <h2 className="title-card">{t('instance.updates.historyTitle')}</h2>
        {!data?.history?.length ? (
          <p className="mt-2 text-[13px] text-ink-3">{t('instance.updates.emptyHistory')}</p>
        ) : (
          <div className="mt-2 overflow-x-auto rounded-ctl border border-line">
            <table className="w-full text-left text-[13px]">
              <thead className="border-b border-line bg-surface-2 text-[11px] uppercase tracking-wider text-ink-3">
                <tr>
                  <th className="px-3 py-2">{t('instance.updates.col.time')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.versions')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.trigger')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.status')}</th>
                  <th className="px-3 py-2">{t('instance.updates.col.detail')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {data.history.map((run, i) => {
                  const advice = updateAdvice(data.history, i)
                  const todo = advice === 'manual_recovery_required' || advice === 'manual_check_required'
                  const reason = run.rollback_reason || run.error_message
                  const noticeKey = {
                    manual_recovery_required: 'manualRecoveryNotice',
                    manual_check_required: 'manualCheckNotice',
                    restored: 'restoredNotice',
                    rollback_cancelled: 'rollbackCancelledNotice',
                    superseded: run.backup_path ? 'supersededBackupNotice' : 'supersededNotice',
                    '': '',
                  }[advice]
                  return (
                  <tr key={run.id}>
                    <td className="px-3 py-2 whitespace-nowrap text-ink-2">{fmtIso(run.started_at)}</td>
                    <td className="px-3 py-2 font-mono text-[12px]">
                      {run.from_version || '?'} → {run.to_version || '?'}
                    </td>
                    <td className="px-3 py-2 text-ink-2">{run.trigger}</td>
                    <td className="px-3 py-2">
                      <Badge tone={advice === 'manual_recovery_required' ? 'danger' : todo ? 'warn' : statusTone(run.status)}>
                        {todo ? t('instance.centralTasks.statusLabel.' + advice) : run.status}
                      </Badge>
                    </td>
                    <td className="px-3 py-2 text-[12px] text-ink-2">
                      {advice ? (
                        <>
                          {reason && advice !== 'manual_recovery_required' && (
                            <span className="block">{formatUpdateErrorReason(reason, t)}</span>
                          )}
                          <span className="block">
                            {t('instance.updates.' + noticeKey, { backup: run.backup_path || '—', version: run.from_version || '?' })}
                          </span>
                        </>
                      ) : reason ? (
                        formatUpdateErrorReason(reason, t)
                      ) : (
                        run.backup_path || '—'
                      )}
                    </td>
                  </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}
