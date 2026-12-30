import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { RefreshCw, Settings2 } from 'lucide-react'
import { Button, cx } from '../../components/ui'
import { useSession } from '../../app/AuthSession'
import type { ApiInstanceSettings } from '../../lib/api'
import { useUpdateGuide } from './update/useUpdateGuide'
import { OfferView } from './update/OfferView'
import { CheckView } from './update/CheckView'
import { TimeView, ScheduledView } from './update/TimeView'
import { RunView, WaitingPage } from './update/RunView'
import { ResultView } from './update/ResultView'
import { UploadView } from './update/UploadView'
import { DockerView } from './update/DockerView'
import { HistoryHub } from './update/HistoryHub'
import { UpdateSettings } from './update/UpdateSettings'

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
  loaded?: ApiInstanceSettings
  draft: UpdatesDraftFields
  dirty?: boolean
  onUpdate: (patch: Partial<UpdatesDraftFields>) => void
  onReloadSettings?: () => void
}

/** The four phases of the guided update (contract 0.6.0): Check, Pick a time, Running, Done. */
const PHASE_AT: Record<string, number> = {
  new: -1, upload: -1, verifying: -1, staged: -1, rejected: -1,
  check: 0, time: 1, scheduled: 1, run: 2, waiting: 2, result: 3,
}

function Stepper({ at }: { at: number }) {
  const { t } = useTranslation()
  const labels = ['check', 'time', 'run', 'result'].map((x) => t('instance.updates.g.stepper.' + ({ check: 1, time: 2, run: 3, result: 4 }[x])))
  return (
    <ol aria-label={t('instance.updates.g.stepper.label')} className="grid grid-cols-4 gap-2">
      {labels.map((p, i) => {
        const done = i < at
        const on = i === at
        return (
          <li key={i} aria-current={on ? 'step' : undefined} className="min-w-0">
            <span className="block h-1.5 overflow-hidden rounded-full bg-sunken">
              <span className={cx('block h-full rounded-full', done ? 'bg-graphite' : on ? 'bg-safety' : '')} style={{ width: done || on ? '100%' : 0 }} />
            </span>
            <span className={cx('mt-1.5 flex items-center gap-1 text-[13px] leading-tight', on ? 'font-bold text-ink' : done ? 'font-semibold text-ink-2' : 'font-medium text-ink-3')}>
              {done && <span aria-hidden className="text-[13px]">✓</span>}
              {!done && <span className="hidden sm:inline">{i + 1}.</span>}
              <span>{p}</span>
              {done && <span className="sr-only">{t('instance.updates.g.stepper.done')}</span>}
            </span>
          </li>
        )
      })}
    </ol>
  )
}

/** Where the admin lands after a fresh read: the result is the end of a run, the offer is a start. */
export function UpdatesPanel({ base, draft, onUpdate, onReloadSettings }: Props) {
  const { t } = useTranslation()
  const { admin } = useSession()
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [firstResultAt, setFirstResultAt] = useState<{ id: string; at: string | null } | null>(null)
  const g = useUpdateGuide(base)
  const resultId = g.data?.last_result?.run_id
  useEffect(() => {
    if (g.data?.last_result && firstResultAt?.id !== g.data.last_result.run_id) {
      setFirstResultAt({ id: g.data.last_result.run_id, at: g.data.last_result.finished_at || g.data.server_time || new Date().toISOString() })
    }
  }, [g.data, firstResultAt])

  const data = g.data
  const docker = data?.updater?.mode === 'docker' && !data?.updater?.configured
  const isAdmin = admin?.instance_admin === true

  const goBeranda = useCallback(() => {
    g.dismissResult()
    if (window.location.hash.startsWith('#/settings')) window.location.hash = '#/overview'
  }, [g])

  const startServerCheck = useCallback(() => {
    const o = data?.offer
    if (!o) return
    g.goCheck('server', { version: o.version, release_id: o.release_id, from: 'new' })
  }, [data, g])

  const staged = g.local?.k === 'staged' ? g.local : null

  // The waiting page replaces the whole shell: the server cannot answer, so nothing else can load.
  if (g.viewKey === 'waiting' && g.waiting) {
    return <WaitingPage since={g.waiting.since} installCode={data?.install_code || ''} support={data?.support} onRetry={g.retryNow} />
  }

  const at = PHASE_AT[g.viewKey] ?? -1

  if (g.loading && !data) {
    return <div className="mt-4"><p role="status" className="text-[14px] text-ink-3">{t('instance.updates.g.common.loading')}</p></div>
  }

  if (g.loadError && !data) {
    return (
      <div className="mt-4 space-y-2" role="alert">
        <p className="text-[14px] font-semibold text-ink">{t('instance.updates.g.common.loadFailed')}</p>
        <p className="text-[13px] text-ink-2">{t('instance.updates.g.common.loadFailedHint')}</p>
        <Button type="button" onClick={g.reload}>{t('instance.updates.g.common.retry')}</Button>
      </div>
    )
  }

  if (!data) return null

  return (
    <section aria-label={t('instance.tab.updates')} className="mt-4 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-[13px] text-ink-3">
          {t('instance.updates.currentVersion')}: <span className="font-mono text-[12px] text-ink-2">{data.current_version || '—'}</span>
        </p>
        {isAdmin && (
          <Button type="button" variant="ghost" size="sm" onClick={() => setSettingsOpen((v) => !v)} aria-expanded={settingsOpen}>
            <Settings2 className="size-4" aria-hidden />{t('instance.updates.g.settings.title')}
          </Button>
        )}
      </div>

      {g.notice === 'cancelled' && (
        <p role="status" className="rounded-ctl border border-ok/40 bg-ok-soft px-3 py-2 text-[14px] text-ok">{t('instance.updates.g.scheduled.cancelled')}</p>
      )}
      {docker ? <DockerView data={data} /> : (
        <div className="space-y-4">
          {at >= 0 && <Stepper at={at} />}

          {g.viewKey === 'new' && (data.offer
            ? <OfferView data={data} onUpdate={startServerCheck} onOffline={g.goUpload} />
            : data.license_server_error ? (
              <div className="rounded-card border border-safety/50 bg-safety-soft p-4 sm:p-5" role="status">
                <p className="text-[15px] font-semibold text-safety-ink">{t('instance.updates.g.common.unknownTitle')}</p>
                <p className="mt-0.5 text-[14px] text-ink">{t('instance.updates.g.common.unknownHint')}</p>
                <div className="mt-3 flex flex-wrap gap-2">
                  <Button type="button" onClick={g.reload}><RefreshCw className="size-4" aria-hidden />{t('instance.updates.g.common.retry')}</Button>
                  <Button type="button" variant="ghost" onClick={g.goUpload}>{t('instance.updates.g.new.noInternet')}</Button>
                </div>
              </div>
            ) : (
              <div className="rounded-card border border-line bg-surface p-4 sm:p-5" role="status">
                <p className="text-[15px] font-semibold">{t('instance.updates.g.common.upToDate')}</p>
                <p className="mt-0.5 text-[14px] text-ink-2">{t('instance.updates.g.common.upToDateHint')}</p>
                <div className="mt-3 flex flex-wrap gap-2">
                  <Button type="button" onClick={g.goUpload}>{t('instance.updates.g.new.noInternet')}</Button>
                  <Button type="button" variant="ghost" onClick={g.reload}><RefreshCw className="size-4" aria-hidden />{t('instance.updates.g.common.retry')}</Button>
                </div>
              </div>
            ))}

          {g.viewKey === 'check' && g.local?.k === 'check' && (
            <CheckView
              base={base}
              items={g.checks}
              loading={g.checksLoading}
              error={g.checksError}
              version={g.local.version}
              installCode={data.install_code || ''}
              support={data.support}
              onBack={g.goBackCheck}
              onContinue={() => {
                const l = g.local
                if (l?.k !== 'check') return
                g.goTime({ source: l.source, version: l.version, release_id: l.release_id, bundle_sha256: l.bundle_sha256 })
              }}
              onRecheck={g.recheck}
              onOffline={g.goUpload}
            />
          )}

          {g.viewKey === 'time' && g.local?.k === 'time' && (
            <TimeView
              data={data}
              version={g.local.version}
              releaseId={g.local.release_id}
              bundleSha={g.local.bundle_sha256}
              source={g.local.source}
              changing={g.local.changed}
              onBack={() => (g.local?.k === 'time' && g.local.source === 'file' && g.local.bundle_sha256 ? g.goCheck('file', { version: g.local.version, bundle_sha256: g.local.bundle_sha256, from: 'new' }) : data.offer ? startServerCheck() : g.goOffer())}
              onApprove={g.approve}
            />
          )}

          {g.viewKey === 'scheduled' && (
            <ScheduledView data={data} onHome={goBeranda} onChangeTime={g.changeTime} onCancel={g.cancel} />
          )}

          {g.viewKey === 'run' && g.runInfo && <RunView to={g.runInfo.to} step={g.runInfo.step} onHome={goBeranda} />}

          {g.viewKey === 'result' && data.last_result && (
            <ResultView base={base} data={data} result={data.last_result} finishedAt={resultId === firstResultAt?.id ? firstResultAt?.at : data.last_result.finished_at} onHome={goBeranda} onOffer={g.dismissResult} onUpload={g.goUpload} onRecheck={g.recheckFromResult} />
          )}

          {(g.viewKey === 'upload' || g.viewKey === 'verifying' || g.viewKey === 'staged' || g.viewKey === 'rejected') && g.local && (
            <UploadView
              version={staged?.bundle.version || data.offer?.version || '?'}
              stage={g.local.k === 'verifying' ? { k: 'verifying', file: g.local.file }
                : g.local.k === 'staged' ? { k: 'staged', file: g.local.file, bundle: g.local.bundle }
                  : g.local.k === 'rejected' ? { k: 'rejected', file: g.local.file, code: g.local.code, place: g.local.place }
                    : { k: 'upload' }}
              notice={g.notice}
              onFile={(f) => void g.startUpload(f)}
              onCancel={g.cancelUpload}
              onOther={g.chooseOther}
              onBack={g.goOffer}
              onUpdate={(b, file) => g.goCheck('file', { version: b.version, bundle_sha256: b.sha256, staged: b, file, from: 'staged' })}
              onNewer={() => { g.chooseOther(); setSettingsOpen(true) }}
            />
          )}
        </div>
      )}

      {settingsOpen && isAdmin && <UpdateSettings draft={draft} onUpdate={onUpdate} onSaved={onReloadSettings} />}

      <HistoryHub base={base} data={data} onReload={g.reload} onRedone={(v) => {
        const rel = data.releases?.find((r) => r.version === v)
        if (rel) g.goCheck('server', { version: v, release_id: rel.id, from: 'new' })
      }} />
    </section>
  )
}
